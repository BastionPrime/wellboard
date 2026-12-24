"""Opt-in KVM test with real DNS/HTTPS, Python pexpect and two disposable OpenWrt guests.

CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go test -c -o /tmp/probe ./internal/profilecmd
python3 openwrt/tests/lan-connectivity.py /tmp/probe openwrt-25.12.6-x86-64-generic-squashfs-combined.img.gz
"""
import argparse
import contextlib
import hashlib
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import zlib

import pexpect


IMAGE_SHA256 = '56cf27d6f76aa582eea4c5ea18bc5f76065df48e87bf3d84e1dec82ab7f7ead4'
PROBE = "WB_TEST_LAN_PROBE=1 /mnt/probe -test.run '^TestManualLANProbe$' -test.v -test.timeout=25s"
CLIENT_SETUP = (
    'test ! -e /sys/class/net/eth1 && uci set dhcp.lan.ignore=1 && '
    'uci set network.lan.ipaddr=192.168.1.22 && uci set network.lan.netmask=255.255.255.0 && '
    'uci set network.lan.gateway=192.168.1.1 && uci set network.lan.dns=192.168.1.1 && '
    'uci commit dhcp && uci commit network && /etc/init.d/network restart && /etc/init.d/dnsmasq restart'
)


def run(guest, command):
    guest.sendline('( ' + command + ' ); echo WBSTATUS:$?')
    guest.expect(r'WBSTATUS:(\d+)', timeout=40)
    output = guest.before.replace('\r', '')
    if guest.match.group(1) != '0':
        raise RuntimeError(output[-1200:])
    return output


@contextlib.contextmanager
def boot(args, work, name):
    router = name == 'router'
    shutil.copyfile(work / 'base.img', work / (name + '.img'))
    machine = ['-name', 'wb-lan-' + name, '-machine', 'pc,accel=kvm', '-cpu', 'host',
               '-smp', '2', '-m', '640', '-display', 'none', '-vga', 'none',
               '-serial', 'stdio', '-monitor', 'none', '-no-reboot',
               '-drive', f'file={name}.img,format=raw,if=virtio',
               '-drive', 'file=tools.img,format=raw,if=virtio,readonly=on',
               '-netdev', 'stream,id=lan,addr.type=unix,addr.path=link.sock,server=' + ('off' if router else 'on'),
               '-device', 'virtio-net-pci,romfile=,netdev=lan,mac=52:54:00:24:30:' + ('01' if router else '02')]
    if router:
        machine += ['-netdev', 'user,id=wan,ipv6=off', '-device',
                    'virtio-net-pci,romfile=,netdev=wan,mac=52:54:00:24:30:03']
    for path in args.firmware:
        machine += ['-L', str(path.resolve())]
    guest = pexpect.spawn(args.qemu, machine, cwd=str(work), encoding='utf-8', codec_errors='replace', timeout=50)
    try:
        guest.expect(['Please press Enter', 'root@[^#]+#'])
        guest.sendline('')
        guest.expect('root@[^#]+#')
        run(guest, 'sleep 8; mount -t ext4 -o ro,noload /dev/vdb /mnt && test -x /mnt/probe '
                   '&& [ "$(uname -r)" = 6.12.112 ]')
        yield guest
    finally:
        try:
            if guest.isalive():
                guest.sendline('poweroff -f')
                guest.expect(pexpect.EOF, timeout=8)
        except (pexpect.TIMEOUT, pexpect.EOF):
            pass
        finally:
            guest.close(force=True)


def probe(guest, phase, role, expected):
    try:
        output = run(guest, PROBE)
    except RuntimeError as err:
        status = run(guest, 'date -u; ip -4 route; pidof dnsmasq; '
                     'logread | grep -E "dnsmasq.*(nameserver|started|exiting)|udhcpc.*lease" | tail -10; '
                     'nslookup -type=A www.gstatic.com 127.0.0.1 >/dev/null; echo lookup=$?')
        raise RuntimeError(f'{phase} {role}: {err}\n{status[-950:]}') from None
    matches = re.findall(r'^WB_LAN dns=([23]) https=(true|false)$', output, re.MULTILINE)
    if len(matches) != 1 or '--- PASS: TestManualLANProbe ' not in output:
        raise RuntimeError(f'{role}: missing or ambiguous probe result: {output[-400:]}')
    dns, https = matches[0]
    print(f'{phase} {role}: DNS={dns}/3 HTTPS={https}', flush=True)
    if (https == 'true') != expected:
        raise RuntimeError(f'{phase}: unexpected {role} connectivity')


def rejected_packets(router):
    output = run(router, 'nft list table inet wb_lan_test')
    hits = re.findall(r'counter packets (\d+) bytes \d+', output)
    if len(hits) != 1:
        raise RuntimeError('missing or ambiguous packet counter')
    return int(hits[0])


def exercise(router, client):
    run(router, "ip -4 route | grep -q '^default via 10.0.2.2 dev eth1 '")
    run(client, "ip -4 route | grep -q '^default via 192.168.1.1 dev br-lan' && ping -c 1 -W 2 192.168.1.1")
    for phase in ('baseline', 'blocked', 'restored'):
        if phase == 'blocked':
            run(router, "nft 'add table inet wb_lan_test' && "
                        "nft 'add chain inet wb_lan_test forward { type filter hook forward priority -10; policy accept; }' && "
                        "nft 'add rule inet wb_lan_test forward ip saddr 192.168.1.22 tcp dport 443 counter reject with tcp reset'")
        if phase == 'restored':
            run(router, 'nft delete table inet wb_lan_test')
        probe(router, phase, 'router', True)
        if phase == 'blocked':
            before = rejected_packets(router)
            if before != 0:
                raise RuntimeError('unexpected traffic before LAN probe')
            probe(client, phase, 'client', False)
            delta = rejected_packets(router) - before
            if delta < 3:
                raise RuntimeError('insufficient rejected client attempts')
            print('rejected packets during LAN probe:', delta, flush=True)
        else:
            probe(client, phase, 'client', True)



def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('probe', type=Path)
    parser.add_argument('image', type=Path)
    parser.add_argument('--qemu', default='qemu-system-x86_64')
    parser.add_argument('--firmware', action='append', type=Path, default=[])
    args = parser.parse_args()
    if not os.access('/dev/kvm', os.R_OK | os.W_OK) or not shutil.which(args.qemu):
        parser.error('requires KVM and QEMU x86_64 with stream and user networking')
    if not args.image.is_file() or args.image.stat().st_size > 45000000:
        parser.error('expected a compressed OpenWrt disk image')
    data = args.image.read_bytes()
    if hashlib.sha256(data).hexdigest() != IMAGE_SHA256:
        parser.error('unexpected OpenWrt image SHA256')
    with tempfile.TemporaryDirectory(prefix='wb-lan-') as tmp:
        work = Path(tmp)
        (work / 'base.img').write_bytes(zlib.decompress(data, 31))
        tools = work / 'files'
        tools.mkdir()
        shutil.copyfile(args.probe, tools / 'probe')
        (tools / 'probe').chmod(0o755)
        subprocess.run(['mke2fs', '-q', '-t', 'ext4', '-F', '-d', str(tools), str(work / 'tools.img'), '96M'], check=True)
        with boot(args, work, 'client') as client:
            run(client, CLIENT_SETUP)
            with boot(args, work, 'router') as router:
                exercise(router, client)
    print('PASS: LAN connectivity isolated from router connectivity')


if __name__ == '__main__':
    main()
