"""Run only from netns.sh. Inject LAN frames without a second namespace."""
import errno
import socket
import struct
import sys
import time
import json
import subprocess


def tx():
    return json.loads(subprocess.check_output(['ip','-j','-s','link','show','wan2']))[0]['stats64']['tx']['packets']


def checksum(buf):
    total = sum(struct.unpack('!%dH' % (len(buf) // 2), buf))
    while total >> 16:
        total = (total & 65535) + (total >> 16)
    return total ^ 65535


def inject(mac, ipv6=False):
    frame = socket.socket(socket.AF_PACKET, socket.SOCK_RAW)
    frame.bind(('client', 0))
    dst = json.loads(subprocess.check_output(['ip','-j','link','show','br-lan']))[0]['address']
    eth = bytes.fromhex((dst + mac).replace(':', ''))
    udp = struct.pack('!HHHH', 30000, 443, 12, 0) + b'test'
    if ipv6:
        src = socket.inet_pton(10, '2001:db8:1::2')
        dest = socket.inet_pton(10, '2001:db8:2::1')
        pseudo = src + dest + struct.pack('!II', len(udp), 17)
        ip = struct.pack('!IHBB', 6 << 28, len(udp), 17, 64) + src + dest
        eth += b'\x86\xdd'
    else:
        src = socket.inet_aton('192.0.2.2')
        dest = socket.inet_aton('203.0.113.1')
        pseudo = src + dest + struct.pack('!HH', 17, len(udp))
        ip = struct.pack('!HHHHHH', 0x4500, 32, 1, 0, 0x4011, 0) + src + dest
        ip = ip[:10] + struct.pack('!H', checksum(ip)) + ip[12:]
        eth += b'\x08\x00'
    udp = udp[:6] + struct.pack('!H', checksum(pseudo + udp)) + udp[8:]
    frame.send(eth + ip + udp)
    frame.close()
    time.sleep(.05)


protected = '02:00:00:00:00:02'
if sys.argv[1:] == ['mtu']:
    for af, level, option, dst, size in (
        (2, 0, 10, '203.0.113.1', 1492 - 28),
        (10, 41, 23, '2001:db8:2::1', 1492 - 48),
    ):
        with socket.socket(af, socket.SOCK_DGRAM) as sock:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_MARK, 0x60000)
            sock.setsockopt(level, option, 2)  # Linux IP[V6]_PMTUDISC_DO
            sock.connect((dst, 443))
            assert sock.send(bytes(size)) == size
            try:
                sock.send(bytes(size + 1))
            except OSError as exc:
                assert exc.errno == errno.EMSGSIZE
            else:
                raise AssertionError('oversized UDP datagram escaped')
    sys.exit(0)

if sys.argv[1:] in (['lan-blocked'], ['lan-direct']):
    def forwarded():
        data = subprocess.check_output(['ip', '-j', '-s', 'link', 'show', 'wan1'])
        return json.loads(data)[0]['stats64']['tx']['packets']

    count = forwarded()
    inject(protected)
    assert forwarded() == count + int(sys.argv[1] == 'lan-direct'), sys.argv[1]
    sys.exit(0)

if sys.argv[1:] == ['guard']:
    count = tx()
    inject(protected)
    assert tx() == count
    inject('02:00:00:00:00:01')
    assert tx() == count + 1
    sys.exit(0)

if len(sys.argv) == 4:
    mark, addr, outcome = sys.argv[1:]
    with socket.socket(10 if ':' in addr else 2, socket.SOCK_DGRAM) as sock:
        sock.setsockopt(socket.SOL_SOCKET, socket.SO_MARK, int(mark, 0))
        try:
            sock.sendto(b'path', (addr, 443))
        except PermissionError:
            assert outcome == 'drop'
        else:
            assert outcome == 'pass'
    sys.exit(0)

with socket.socket(2, socket.SOCK_DGRAM) as sock:
    sock.setsockopt(socket.SOL_SOCKET, socket.SO_MARK, 0x60000)
    try:
        sock.sendto(b'pin', ('203.0.113.1', 1234))
    except PermissionError:
        assert len(sys.argv) == 2
        sys.exit(0)
    assert len(sys.argv) == 1, 'PIN escaped'

for family in (2, 10):
    with socket.socket(family, socket.SOCK_DGRAM) as listener:
        listener.setsockopt(0 if family == 2 else 41, 19 if family == 2 else 75, 1)
        listener.settimeout(1)
        listener.bind(('0.0.0.0' if family == 2 else '::', 7893))
        inject(protected, family == 10)
        assert listener.recv(64) == b'test'
with socket.socket(2, socket.SOCK_STREAM) as listener:
    listener.setsockopt(0, 19, 1)
    listener.bind(('0.0.0.0', 7893))
    listener.listen()
    subprocess.run(['ip','neigh','replace','192.0.2.2','lladdr',protected,'dev','br-lan'],check=True)
    with socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3)) as frame:
        frame.bind(('client', 0))
        frame.settimeout(1)
        dst = json.loads(subprocess.check_output(['ip','-j','link','show','br-lan']))[0]['address']
        eth = bytes.fromhex((dst + protected).replace(':','')) + b'\x08\x00'
        pair = socket.inet_aton('192.0.2.2') + socket.inet_aton('203.0.113.1')
        ip = struct.pack('!HHHHHH',0x4500,40,2,0,0x4006,0) + pair
        ip = ip[:10] + struct.pack('!H',checksum(ip)) + pair
        syn = struct.pack('!HHIIHHHH',30001,443,1,0,0x5002,4096,0,0)
        crc = checksum(pair + struct.pack('!HH',6,20) + syn)
        frame.send(eth + ip + syn[:16] + struct.pack('!HH',crc,0))
        while True:
            reply = frame.recv(256)
            if reply[26:34] == pair[4:] + pair[:4] and reply[23] == 6:
                assert reply[47] & 0x12 == 0x12
                break

count = tx()
inject(protected)
assert tx() == count, 'leak after listener closed'
inject('02:00:00:00:00:01')
assert tx() == count + 1, 'BYPASS not forwarded'

subprocess.run(['ip','rule','del','pref','100'],check=True)
subprocess.run(['ip','rule','del','pref','101'],check=True)
with socket.socket(2, socket.SOCK_DGRAM) as listener:
    listener.setsockopt(0, 19, 1)
    listener.bind(('0.0.0.0', 7893))
    count = tx()
    inject(protected)
    assert tx() == count, 'lost RPDB escaped through main'
