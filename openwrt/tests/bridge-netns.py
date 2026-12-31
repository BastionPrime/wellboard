"""Linux 6.x, Python 3.12+, br_netfilter loaded: python3 -IB bridge-netns.py."""
import contextlib
import json
import os
from pathlib import Path
import select
import socket
import struct
import subprocess as sp
import tempfile


OPENWRT = Path(__file__).resolve().parents[1]
NETWORK = OPENWRT / 'files/usr/share/wellboard/network'
FW_INPUT = OPENWRT / 'files/usr/share/nftables.d/chain-pre/input/95-wellboard.nft'
NETNS = Path('/proc/self/ns/net')
BRIDGE = Path('/proc/sys/net/bridge')
FLAGS = [BRIDGE / ('bridge-nf-call-' + suffix) for suffix in ('iptables', 'ip6tables')]
HOST = NETNS.stat().st_ino
FAMILIES = (socket.AF_INET, socket.AF_INET6)
TCP, UDP = socket.SOCK_STREAM, socket.SOCK_DGRAM


def run(*args, text=None):
    if NETNS.stat().st_ino == HOST:
        raise RuntimeError('refusing to run in the parent network')
    return sp.check_output(args, input=text, text=True, timeout=15)


def ip(*args):
    return run('ip', *args)


def nft(text):
    run('nft', '-f', '-', text=text)


def counters():
    rules = json.loads(run('nft', '-j', 'list', 'table', 'inet', 'proof'))['nftables']
    rules += json.loads(run('nft', '-j', 'list', 'chain', 'inet', 'fw4', 'forward'))['nftables']
    return {entry['rule']['comment']: expr['counter']['packets']
            for entry in rules if 'rule' in entry for expr in entry['rule']['expr']
            if 'counter' in expr}


def bridge(name):
    ip('link', 'add', name, 'type', 'bridge', 'stp_state', '0')
    ip('link', 'set', name, 'up')


def peer(stack, master, port, name, v4, v6, gateway=False):
    ip('link', 'add', port, 'type', 'veth', 'peer', 'name', name)
    ip('link', 'set', port, 'master', master, 'up')
    with sp.Popen(['unshare', '-n', 'sh', '-ec', 'echo ready; read done'],
                  stdin=sp.PIPE, stdout=sp.PIPE, text=True) as holder:
        assert holder.stdout.readline() == 'ready\n'
        ns = stack.enter_context(open(f'/proc/{holder.pid}/ns/net', 'rb'))
        assert os.fstat(ns.fileno()).st_ino not in (HOST, NETNS.stat().st_ino)
        ip('link', 'set', name, 'netns', str(holder.pid))
        assert holder.communicate('done\n', timeout=5) == ('', None) and holder.returncode == 0
    with inside(ns):
        ip('link', 'set', 'lo', 'up')
        ip('link', 'set', name, 'up')
        ip('addr', 'add', v4 + '/24', 'dev', name)
        ip('-6', 'addr', 'add', v6 + '/64', 'dev', name, 'nodad')
        if gateway:
            ip('route', 'add', 'default', 'via', '192.0.2.1', 'dev', name)
            ip('-6', 'route', 'add', 'default', 'via', '2001:db8:1::1', 'dev', name)
    return ns


@contextlib.contextmanager
def inside(ns):
    with NETNS.open('rb') as previous:
        os.setns(ns.fileno(), os.CLONE_NEWNET)
        try:
            yield
        finally:
            os.setns(previous.fileno(), os.CLONE_NEWNET)


def foreign_bridge(stack, tag):
    name = 'br-' + tag
    bridge(name)
    return [peer(stack, name, tag + i, 'side' + i, '198.51.100.1' + i, '2001:db8:3::' + i)
            for i in ('2', '3')]


def client_socket(ns, family, kind):
    with inside(ns):
        s = socket.socket(family, kind)
    s.settimeout(.6)
    return s


def check_foreign(peers):
    for tag, (source, target) in peers.items():
        for af, dest, version in zip(FAMILIES, ('198.51.100.13', '2001:db8:3::3'), ('4', '6')):
            key = tag + version
            start = counters()[key]
            with client_socket(target, af, UDP) as rx, client_socket(source, af, UDP) as tx:
                rx.bind((dest, 9999))
                tx.sendto(b'deny', (dest, 9999))
                assert not select.select([rx], [], [], .15)[0], key
                assert counters()[key] == start + 1, key


def listener(stack, kind):
    s = stack.enter_context(socket.socket(socket.AF_INET6, kind))
    s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
    s.setsockopt(socket.SOL_IP, socket.IP_TRANSPARENT, 1)
    s.setsockopt(socket.IPPROTO_IPV6, 75, 1)  # IPV6_TRANSPARENT
    s.bind(('::', 7893))
    s.settimeout(.7)
    if kind == TCP:
        s.listen(32)
    else:
        s.setsockopt(socket.SOL_IP, 20, 1)  # IP_RECVORIGDSTADDR
        s.setsockopt(socket.IPPROTO_IPV6, 74, 1)  # IPV6_RECVORIGDSTADDR
    return s


def exchange(client, listeners, af, kind, dst, port, allowed):
    with client_socket(client, af, kind) as s:
        try:
            s.connect((dst, port))
            s.sendall(b'request')
        except TimeoutError:
            assert not allowed and kind == TCP
            return
        if not allowed:
            assert kind == UDP, 'unexpected TCP connection'
            assert not select.select([s, *listeners.values()], [], [], .2)[0], 'unexpected delivery'
            return
        if kind == TCP:
            conn, _ = listeners[TCP].accept()
            with conn:
                conn.settimeout(.6)
                original = conn.getsockname()
                assert (original[0].removeprefix('::ffff:'), original[1]) == (dst, port)
                assert conn.recv(7, socket.MSG_WAITALL) == b'request'
                conn.sendall(b'reply')
        else:
            data, anc, _, src = listeners[UDP].recvmsg(16, 256)
            assert data == b'request'
            ipv4 = af == socket.AF_INET
            opt = (socket.SOL_IP, 20) if ipv4 else (socket.IPPROTO_IPV6, 74)
            raw, = [b for level, key, b in anc if (level, key) == opt]
            assert struct.unpack('!H', raw[2:4])[0] == port
            assert socket.inet_ntop(af, raw[4:8] if ipv4 else raw[8:24]) == dst
            with socket.socket(af, UDP) as sender:
                sender.setsockopt(socket.SOL_IP, socket.IP_TRANSPARENT, 1)
                sender.bind((dst, port))
                sender.sendto(b'reply', (src[0].removeprefix('::ffff:'), src[1]))
        assert s.recv(5, socket.MSG_WAITALL) == b'reply'


def install_proof():
    nft('''table inet proof {
 chain incoming { type filter hook prerouting priority -150; policy accept;
  iifname "br-lan" meta l4proto { tcp, udp } th dport { 443, 444, 7893 } counter comment "in"
  iifname "br-lan" udp dport { 9996, 9997 } counter comment "peer_in"
  iifname "br-lan" meta l4proto { tcp, udp } th dport 444 meta mark set 0x10000
  iifname "br-lan" meta l4proto { tcp, udp } th dport 443 meta mark set 0x300
 }
 chain marked { type filter hook prerouting priority -103; policy accept;
  iifname "br-lan" meta mark 0x10300 counter comment "marked"
 }
 chain delivered { type filter hook input priority 5; policy accept;
  iifname "br-lan" meta mark 0x10300 socket transparent 1 counter comment "delivered"
 }
 chain transit { type filter hook forward priority -20; policy accept;
  iifname "br-lan" meta l4proto { tcp, udp } counter comment "forwarded"
  iifname "br-old" meta nfproto ipv4 udp dport 9999 counter drop comment "old4"
  iifname "br-old" meta nfproto ipv6 udp dport 9999 counter drop comment "old6"
  iifname "br-late" meta nfproto ipv4 udp dport 9999 counter drop comment "late4"
  iifname "br-late" meta nfproto ipv6 udp dport 9999 counter drop comment "late6"
 }
}
table inet fw4 {
 chain forward { type filter hook forward priority 0; policy accept;
  iifname "br-lan" udp dport 9996 counter drop comment "policy_deny"
  iifname "br-lan" udp dport 9997 counter comment "peer_allowed"
 }
 chain input { type filter hook input priority 0; policy drop;
  iifname "br-lan" accept
 }
}
''')


def prepare(work):
    os.environ.update(WB_RUN=str(work / 'state'), WB_SITE=str(work / 'site'),
                      PATH=str(work) + ':/usr/sbin:/usr/bin:/sbin:/bin', LC_ALL='C')
    for name, script in [('uci', 'case "$3" in mwan3.globals.mmx_mask) echo 0x3f00;; esac'),
                         ('ubus', '''case "$2" in
   network.interface.wan) echo '{"up":true,"l3_device":"wan1"}';;
   network.interface.wanb) echo '{"up":true,"l3_device":"wan2"}';;
   *) [ "$4" = service ] && [ "$5" = list ] && echo '{}' || exit 1;;
 esac''')]:
        (work / name).write_text('#!/bin/sh\n' + script + '\n')
        (work / name).chmod(0o700)
    fixture = OPENWRT / 'tests'
    site = json.loads((fixture / 'plan.json').read_text())
    site.pop('mode')
    site.update(mesh=[], bypass={}, dns=0, wan1={'network': 'wan', 'table': 1},
                wan2={'network': 'wanb', 'table': 3})
    plan = json.loads((fixture / 'plan-v0.json').read_text())
    plan.update(standalone=True, bypass_rule_ids=[], wan_binding_ids=[])
    (work / 'site').write_text(json.dumps(site))
    (work / 'network.json').write_text(json.dumps(plan))
    ip('link', 'set', 'lo', 'up')
    bridge('br-lan')
    ip('addr', 'add', '192.0.2.1/24', 'dev', 'br-lan')
    ip('-6', 'addr', 'add', '2001:db8:1::1/64', 'dev', 'br-lan', 'nodad')
    for dev, slot in [('wan1', '1'), ('wan2', '3')]:
        ip('link', 'add', dev, 'type', 'dummy')
        ip('link', 'set', dev, 'up')
        ip('addr', 'add', '198.51.100.' + slot + '/32', 'dev', dev)
        ip('route', 'add', 'default', 'dev', dev, 'table', slot)
    for family in ('-4', '-6'):
        ip(family, 'route', 'add', 'default', 'dev', 'wan1')
    Path('/proc/sys/net/ipv4/ip_forward').write_text('1\n')
    Path('/proc/sys/net/ipv6/conf/all/forwarding').write_text('1\n')
    install_proof()


def local_exchange(client, neighbour, phase):
    before = counters()
    for af, prefix in zip(FAMILIES, ('192.0.2.', '2001:db8:1::')):
        for local in (True, False):
            target = prefix + ('1' if local else '23')
            port = 53 if local else 9998
            for kind in (TCP, UDP):
                service = socket.socket(af, kind) if local else client_socket(neighbour, af, kind)
                with service, client_socket(client, af, kind) as requester:
                    service.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
                    service.settimeout(.75)
                    service.bind((target, port))
                    if kind == TCP:
                        service.listen(2)
                    requester.connect((target, port))
                    requester.sendall(b'lan')
                    if kind == UDP:
                        data, addr = service.recvfrom(8)
                        assert data == b'lan'
                        service.sendto(b'reply', addr)
                    else:
                        accepted, _ = service.accept()
                        with accepted:
                            accepted.settimeout(.75)
                            assert accepted.recv(3, socket.MSG_WAITALL) == b'lan'
                            accepted.sendall(b'reply')
                    assert requester.recv(5, socket.MSG_WAITALL) == b'reply'
    after = counters()
    assert after['delivered'] == before['delivered'] and after['marked'] == before['marked']
    print(phase, 'gateway + peers 8/8', flush=True)


def check_boundaries(work, client, neighbour):
    def probe(src, dst, verdict):
        af = socket.AF_INET6 if ':' in dst else socket.AF_INET
        port = 9996 if verdict == 'fw4' else 9997
        before = counters()
        with client_socket(neighbour, af, UDP) as rx, client_socket(client, af, UDP) as tx:
            rx.bind((dst, port))
            tx.bind((src, 0))
            tx.sendto(b'boundary', (dst, port))
            received = bool(select.select([rx], [], [], .3)[0])
            if received:
                assert rx.recvfrom(16) == (b'boundary', tx.getsockname())
        delta = {k: v - before[k] for k, v in counters().items()}
        assert delta['peer_in'] == 1, (src, dst, delta)
        assert delta['peer_allowed'] == int(verdict == 'allow'), (src, dst, delta)
        assert delta['policy_deny'] == int(verdict == 'fw4'), (src, dst, delta)
        assert received == (verdict == 'allow'), (src, dst, verdict)

    cases = [('-4', '192.0.2.', '198.18.11.', '/24', '/32'),
             ('-6', '2001:db8:1::', '2001:db8:11::', '/64', '/128')]
    for af, prefix, extra, mask, host in cases:
        opts = ['nodad'] if af == '-6' else []
        ip(af, 'addr', 'add', extra + '1' + mask, 'dev', 'br-lan', *opts)
        with inside(neighbour):
            ip(af, 'addr', 'add', extra + '23' + mask, 'dev', 'neighbour', *opts)
        with inside(client):
            ip(af, 'route', 'add', extra + '23' + host, 'dev', 'wbclient')
    run(NETWORK, 'reconcile')
    for af, prefix, extra, mask, host in cases:
        src, dst = prefix + '22', prefix + '23'
        probe(src, dst, 'allow')
        probe(src, dst, 'fw4')
        probe(src, extra + '23', 'deny')
        with inside(client):
            ip(af, 'route', 'add', dst + host, 'via', prefix + '1', 'dev', 'wbclient')
        probe(src, dst, 'deny')
        with inside(client):
            ip(af, 'route', 'del', dst + host)
        probe(src, dst, 'allow')
    print('peer, fw4, other prefix, routed via gateway, restored: 10/10', flush=True)

    with inside(client):
        mac = json.loads(ip('-j', 'link', 'show', 'dev', 'wbclient'))[0]['address']
        ip('addr', 'add', '192.0.2.24/24', 'dev', 'wbclient')
    old, new, dst = '192.0.2.22', '192.0.2.24', '192.0.2.23'
    probe(new, dst, 'allow')
    plan = json.loads((work / 'network.json').read_text())
    plan['device_guards'] = [{'mac': mac, 'ipv4': old}]
    (work / 'bound').write_text(json.dumps(plan))
    run(NETWORK, 'restore', work / 'bound')
    probe(old, dst, 'allow')
    probe(new, dst, 'deny')
    probe('2001:db8:1::22', '2001:db8:1::23', 'deny')

    # Only the Core/UCI control plane is simulated. Rebinding and packets use the live rules.
    (work / 'uci').write_text('''#!/bin/sh
case "$*" in
    *' changes wellboard') :;;
    *' get wellboard.main.enabled'|*' get wellboard.core.enabled') echo 1;;
    *' show wellboard.core') echo wellboard.core=core;;
    *' get mwan3.globals.mmx_mask') echo 0x3f00;;
    *) exit 1;;
esac
''')
    (work / 'curl').write_text('''#!/bin/sh
case "$*" in
    *'--unix-socket /var/run/wellboard/core.sock http://localhost/v0/config')
        cat "${0%/*}/core" && printf '\\n200';;
    *) exit 1;;
esac
''')
    (work / 'curl').chmod(0o700)
    plan['revision'] = 2
    plan['device_guards'][0]['ipv4'] = new
    request = work / 'rebind'
    request.write_text(json.dumps(dict(network=plan, previous='1' * 64, sha256='2' * 64)))
    request.chmod(0o600)
    for rev, op in [(1, 'rebind-prepare'), (2, 'rebind-activate')]:
        (work / 'core').write_text(json.dumps(dict(revision=rev, sha256=str(rev) * 64, in_flight=[])))
        run(NETWORK, op, request)
        probe(old, dst, 'deny')
        probe(new, dst, 'allow' if rev == 2 else 'deny')
    assert json.loads(run(NETWORK, 'status'))['revision'] == 2
    print('device guard + staged and committed DHCP address change: 8/8', flush=True)


def exercise(work, stack):
    prepare(work)
    client = peer(stack, 'br-lan', 'wbprobe', 'wbclient', '192.0.2.22', '2001:db8:1::22', True)
    neighbour = peer(stack, 'br-lan', 'wbother', 'neighbour', '192.0.2.23', '2001:db8:1::23')
    other = {'old': foreign_bridge(stack, 'old')}
    listeners = {st: listener(stack, st) for st in (TCP, UDP)}
    serial = iter(range(12, 240))

    def matrix(label, allow, port=443, local=False):
        before = counters()
        for af in FAMILIES:
            for kind in (TCP, UDP):
                addr = ('192.0.2.1' if af == socket.AF_INET else '2001:db8:1::1') if local else (
                    ('203.0.113.' if af == socket.AF_INET else '2001:db8:9::') + str(next(serial)))
                exchange(client, listeners, af, kind, addr, port, allow)
        diff = {k: v - before[k] for k, v in counters().items()}
        assert diff['in'] >= 4 and diff['forwarded'] == 0, diff
        if allow:
            assert diff['marked'] == diff['delivered'] == diff['in'], diff
        else:
            assert diff['delivered'] == 0, diff
        print(label, 'passed' if allow else 'blocked', '4/4', 'forwarded=0', flush=True)

    def ready():
        status = json.loads(run(NETWORK, 'status'))
        assert status['guards_ready'] and not status['drift'] and status['wan_up'] == ['wan', 'wanb'], status

    def flags(global_value, local_value):
        for flag in FLAGS:
            flag.write_text(str(global_value) + '\n')
        ip('link', 'set', 'dev', 'br-lan', 'type', 'bridge', 'nf_call_iptables', str(local_value),
           'nf_call_ip6tables', str(local_value))

    plan = work / 'network.json'
    flags(1, 0)
    local_exchange(client, neighbour, 'baseline')
    run(NETWORK, 'check', plan)
    run(NETWORK, 'boot-guard', plan)
    matrix('early guard', False)
    with inside(client):
        ip('-6', 'neigh', 'flush', 'dev', 'wbclient')
        assert not json.loads(ip('-6', '-j', 'neigh', 'show', 'to', '2001:db8:1::23', 'dev', 'wbclient'))
    local_exchange(client, neighbour, 'early guard')
    run(NETWORK, 'prepare', plan)
    run(NETWORK, 'activate')
    ready()
    matrix('active before fw4 reload', True)
    other['late'] = foreign_bridge(stack, 'late')
    check_foreign(other)
    nft('flush chain inet fw4 input\ntable inet fw4 {\n chain input {\n' + FW_INPUT.read_text() +
        '\n  iifname "br-lan" accept\n }\n}\n')
    for tag in other:
        ip('link', 'set', 'dev', 'br-' + tag, 'type', 'bridge', 'nf_call_iptables', '1', 'nf_call_ip6tables', '1')
    for global_value, local_value in ((1, 0), (0, 0), (0, 1), (1, 1)):
        flags(global_value, local_value)
        run(NETWORK, 'reconcile')
        ready()
        matrix(f'global={global_value} local={local_value}', True)
        local_exchange(client, neighbour, 'active')
        check_foreign(other)
    matrix('conflicting mark', False, 444)
    matrix('marked local address', False, 444, True)
    matrix('direct listener access', False, 7893, True)
    nft('flush chain inet wellboard bridge_reentry\n')
    assert json.loads(run(NETWORK, 'status'))['drift']
    matrix('missing reentry', False)
    run(NETWORK, 'reconcile')
    ready()
    matrix('repaired', True)
    run(NETWORK, 'hold')
    matrix('held', False)
    run(NETWORK, 'resume')
    ready()
    matrix('resumed', True)
    check_boundaries(work, client, neighbour)
    for s in listeners.values():
        s.close()
    listeners.clear()
    run(NETWORK, 'restore', plan)
    ready()
    matrix('no listener', False)
    run(NETWORK, 'remove')
    run(NETWORK, 'verify-off')
    check_foreign(other)
    assert all(f.read_text() == '1\n' for f in FLAGS)
    assert 'table inet wellboard' not in run('nft', 'list', 'tables')
    print('existing/late bridge filters and removal: passed')


def main():
    if not __debug__ or not hasattr(os, 'unshare') or not hasattr(os, 'setns'):
        raise SystemExit('requires Python >= 3.12 with assertions enabled')
    if not all(p.is_file() for p in FLAGS):
        raise SystemExit('requires a Linux test host with br_netfilter loaded')
    host_files = [f.stat().st_ino for f in FLAGS]
    os.unshare(os.CLONE_NEWNET)
    if NETNS.stat().st_ino == HOST or any(p.stat().st_ino == i for p, i in zip(FLAGS, host_files)):
        raise SystemExit('network namespace or bridge parameters not isolated')
    assert [x['ifname'] for x in json.loads(ip('-j', 'link'))] == ['lo'] and not run('nft', 'list', 'tables')
    with tempfile.TemporaryDirectory(prefix='wb-bridge-') as tmp, contextlib.ExitStack() as stack:
        exercise(Path(tmp), stack)


if __name__ == '__main__':
    main()
