import sys, hashlib, subprocess as sp, shutil, tempfile, os, pexpect, zlib
from pathlib import Path as P
import argparse
if not __debug__:
    raise SystemExit('Run without -O: assertions enforce test invariants')
parser = argparse.ArgumentParser(description='Opt-in offline guest rollback test. Pass the pinned Nikki packages.adb via stdin. Run at repo root with KVM, Docker, curl, mke2fs and populated Go caches.')
for arg in ('work', 'release', 'legacy', 'flock', 'qemu_prefix'):
    parser.add_argument(arg, type=P)
parser.add_argument('--expect-network-rejection', action='store_true')
options = parser.parse_args()
r = P.cwd()
fixtures = r / 'openwrt/tests'
assert P(__file__).resolve().parent == fixtures
w = options.work
a = options.release
src = a / 'src'
dist = a / 'dist'
legacy = options.legacy
q = options.qemu_prefix
index = sys.stdin.buffer.read(1591)
assert len(index) == 1590 and hashlib.sha256(index).hexdigest() == 'b1aaa114e5c15eb55632cc5892040ec4ae13bf131ea39e06ae96af566b03cd58'
assert w.is_dir() and (not w.is_relative_to(r)) and all((x.resolve() == x and (not (x / 'AGENTS.md').exists()) for x in [r, w, a, src, dist, legacy, q, r / 'internal', r / 'internal/migration', r / 'internal/profilecmd', r / 'openwrt', r / 'openwrt/tests', r / 'scripts']))
status = lambda: sp.check_output(['git', 'status', '--short', '--untracked-files=all'])
orig = status()
sha = lambda p: hashlib.sha256(p.read_bytes()).hexdigest()
assert sha(dist / 'SHA256SUMS') == '2e94a15a330f529860b3d2c4da55daef658a888b24400d294964643031342e3f'
sp.run(['sha256sum', '-c', 'SHA256SUMS'], cwd=dist, check=True, stdout=sp.DEVNULL)
flock = options.flock
assert sha(flock) == '09baeb293e12f7bbae97a431a5ebf0da623dbc62e1920f19cb5476a20414c474'
with tempfile.TemporaryDirectory(dir=w, prefix='wb-swap-') as tmp:
    d = P(tmp)
    b = d / 'src'
    b.mkdir()
    f = d / 'files'
    f.mkdir()
    kit = f / 'kit'
    kit.mkdir()
    for n in ('go.mod', 'go.sum', 'VERSION', 'core', 'cmd', 'internal', 'contracts', 'openwrt', 'scripts', 'templates', 'packaging', 'web/dist'):
        inp = (src if n == 'web/dist' else r) / n
        assert inp.resolve() == inp
        dst = b / n
        dst.parent.mkdir(parents=True, exist_ok=True)
        if inp.is_dir():
            shutil.copytree(inp, dst, symlinks=True, ignore=shutil.ignore_patterns('__pycache__', '.git', '*.key', '.env*'))
        else:
            shutil.copyfile(inp, dst)
    (b / '.build').mkdir()
    for n in ['gocache', 'gopath']:
        p = r / '.build' / n
        assert p.resolve() == p and p.is_dir()
        (b / '.build' / n).symlink_to(p, target_is_directory=True)
    (b / 'internal/profilecmd/combined_guest_test.go').write_text((fixtures / 'manual-swap-test.go.in').read_text())
    setup = b / 'internal/profilecmd/setup.go'
    source = setup.read_text()
    marker = 'cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "WB_RUN=" + scratch'
    assert source.count(marker) == 1
    setup.write_text(source.replace(marker, 'cmd.Stderr = os.Stderr; ' + marker))
    builder = b / 'scripts/build-recovery.py'
    srcBuild = builder.read_text()
    assert srcBuild.count("'./internal/migration'], check=True)") == 1
    builder.write_text(srcBuild.replace("'./internal/migration'], check=True)", "'./internal/profilecmd'], check=True)"))
    out = d / 'native'
    sp.run(['python3', '-B', 'scripts/build-recovery.py', '1.0.5-r129', str(dist), str(out), '--manual-flock', str(flock)] + ['--test'], cwd=b, check=True, timeout=140)
    shutil.copyfile(d / 'native/probe', f / 'combined')
    (f / 'combined').chmod(448)
    shutil.copyfile(d / 'native/profile', f / 'profile')
    (f / 'profile').chmod(448)
    for file in legacy.glob('*.apk'):
        if 'mihomo-meta' not in file.name:
            assert file.resolve() == file
            shutil.copyfile(file, kit / file.name)
    (kit / 'packages.adb').write_bytes(index)
    assert sha(kit / 'packages.adb') == 'b1aaa114e5c15eb55632cc5892040ec4ae13bf131ea39e06ae96af566b03cd58'
    assert (kit / 'packages.adb').stat().st_size == 1590
    cmds = [x for x in (r / 'openwrt/tests/manual-indexed-cycle.sh').read_text().splitlines() if x.startswith('/sbin/apk mkpkg ')]
    assert len(cmds) == 2
    (f / 'wb-guest').touch()
    for sub in ('cmd', 'cmd/wellboard', 'core'):
        assert (r / sub).resolve() == r / sub and (not (r / sub / 'AGENTS.md').exists())
    (d / 'load.go').write_text((fixtures / 'manual-swap-load.go.in').read_text())
    cmd = f'docker run --rm --cpus=3 --memory=3g --network none -v {r}:/app:ro -v {r}/.build/gocache:/cache -v {r}/.build/gopath:/gopath:ro -v {d}:/work -w /app -e GOCACHE=/cache -e GOPATH=/gopath -e GOFLAGS=-mod=readonly -e CGO_ENABLED=0 golang:1.23-alpine'
    for name, target, base in [('mihomo', '.', '/app/core'), ('wellboard', './cmd/wellboard', '/app'), ('load', '/work/load.go', '/app')]:
        sp.run(cmd.split() + ['go', '-C', base, 'build', '-trimpath', '-ldflags', '-s -w', '-o', '/work/files/' + name, target], check=True, timeout=140)
    name = 'wellboard'
    command = '/usr/bin/wellboard serve'
    (f / (name + '.init')).write_text('#!/bin/sh /etc/rc.common\nUSE_PROCD=1\nstart_service() {\n procd_open_instance ' + name + '\n procd_set_param command ' + command + '\n procd_set_param stderr 1\n procd_close_instance\n}\n')
    (f / (name + '.init')).chmod(493)
    (f / 'client.yaml').write_text('mixed-port: 17890\nallow-lan: false\nmode: rule\nlog-level: warning\nproxies:\n  - {name: test-exit, type: ss, server: 127.0.0.1, port: 19092, cipher: aes-128-gcm, password: lab-only-251}\nrules:\n  - DOMAIN,example.org,test-exit\n  - MATCH,test-exit\n')
    (f / 'exit.yaml').write_text('mode: rule\nlog-level: warning\nlisteners:\n  - {name: test-in, type: shadowsocks, listen: 127.0.0.1, port: 19092, cipher: aes-128-gcm, password: lab-only-251, udp: false}\nrules:\n  - MATCH,DIRECT\n')
    path = f / 'wellboard.init'
    text = path.read_text()
    assert 'start_service() {' in text
    path.write_text(text.replace('start_service() {', 'start_service() {\n if [ -f /tmp/fail-once ]; then rm /tmp/fail-once; pidof mihomo >/tmp/first-core-pid; exit 42; fi'))
    import shlex, tarfile, io
    kit.chmod(448)
    new = f / 'new'
    new.mkdir(mode=448)
    for file in list(dist.glob('*.apk')) + [flock]:
        assert file.resolve() == file
        shutil.copyfile(file, new / file.name)

    def buildtar(name, items):
        with tarfile.open(f / name, 'w', format=tarfile.USTAR_FORMAT) as tar:
            for path in items:
                info = tarfile.TarInfo(path)
                src = None
                if path.endswith('/'):
                    info.type = tarfile.DIRTYPE
                    info.mode = 493
                elif path.startswith('etc/rc.d/'):
                    info.type = tarfile.SYMTYPE
                    info.linkname = '../init.d/wellboard'
                    info.mode = 511
                else:
                    body = (f / 'wellboard').read_bytes() if path == 'usr/bin/wellboard' else (f / 'wellboard.init').read_bytes() if path == 'etc/init.d/wellboard' else b'# synthetic file only'
                    src = io.BytesIO(body)
                    info.size = len(body)
                    info.mode = 493 if path.startswith(('etc/init.d/', 'usr/bin/')) else 420
                tar.addfile(info, src)
    files = ['usr/bin/wellboard', 'usr/bin/wellboard-core', 'etc/init.d/wellboard', 'etc/init.d/wellboard-core', 'usr/share/luci/menu.d/luci-app-wellboard.json', 'usr/share/rpcd/acl.d/luci-app-wellboard.json', 'usr/share/wellboard/templates/', 'www/luci-static/resources/view/wellboard/', 'www/wellboard/']
    files += [f'www/wellboard/assets{i}/' for i in range(6)] + [f'usr/share/wellboard/templates/f{i}.yaml' for i in range(18)] + [f'www/luci-static/resources/view/wellboard/f{i}.js' for i in range(18)] + [f'www/wellboard/assets{i % 6}/f{i}.html' for i in range(19)] + ['etc/rc.d/K10wellboard', 'etc/rc.d/S99wellboard']
    assert len(files) == 72
    buildtar('program.tar', files)
    buildtar('controller.tar', ['usr/share/ucode/luci/controller/admin/wellboard.uc'])
    for line in cmds:
        sp.run(['docker', 'run', '--rm', '--network', 'none', '--cap-drop=ALL', '--security-opt=no-new-privileges', '-v', f'{f}:/out', '-w', '/out', 'node@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54'] + shlex.split(line), check=True)
    img = d / 'image.gz'
    sp.run(['curl', '-fsSL', '--max-time', '35', '--proto', '=https', '--max-filesize', '45000000', '-o', img, 'https://downloads.openwrt.org/releases/25.12.6/targets/x86/64/openwrt-25.12.6-x86-64-generic-squashfs-combined.img.gz'], check=True)
    assert sha(img) == '56cf27d6f76aa582eea4c5ea18bc5f76065df48e87bf3d84e1dec82ab7f7ead4'
    deps = f / 'network-deps'
    deps.mkdir()
    base = 'packages/x86_64/base/'
    modules = 'targets/x86/64/kmods/6.12.112-1-b4125196ecec75391093e1e2edeba490/'
    pins = {
        base+'ip-full-6.18.0-r2': 'ccb056ae416635ceeedec2bf1d137c1b9a181069f818e0f1404547e8e16ad22d',
        base+'libmnl0-1.0.5-r1': '971eb9cffd0f85f0b2efb285cc1e2aeaef53c57d4f91fc0c8465e347592d5411',
        base+'zlib-1.3.2-r2': '8de515045cd48fae552a2e8df3e00559c7045b26ab64e011c84f5112032adb1a',
        base+'libbpf1-1.6.2-r1': '60511f7f251599c0c27246aaa3c2cc46f267d52dd76070195eb9f707124f1699',
        base+'libelf1-0.192-r1': '13ebbd3ca27d35090a4fca79f2d7fc60ed462a72468fb5145e130b3b79207c35',
        'packages/x86_64/packages/jq-1.8.1-r2': '4678c4fe47b93b936476c171ba38cb209d3278b24389f6fe36ec991ba09ef39d',
        modules+'kmod-nf-socket-6.12.112-r1': 'cf0f8f5ac7333c81432bfe6bb729856145dda6b496872509fe34924f902e73ab',
        modules+'kmod-nf-tproxy-6.12.112-r1': '251b9eea53ec8904c3f677ced09ca40b48dcd174c94856dae88ab8872047e34f',
        modules+'kmod-nft-socket-6.12.112-r1': 'c9bf83479c441ad179f30cc4a2aad52253181d273b94f9d7650c8944487fd24a',
        modules+'kmod-nft-tproxy-6.12.112-r1': '07d64921147becf2992e4c33705c663893b260146df6995be1c31b6121805d30',
    }
    pins[base+'flock-2.41.5-r1'] = '2beb095dd74e47e6545af914d4a19d3f575fa1dd597882aa31624055050d82f3'
    network = f / 'network-source'
    network.mkdir()
    for name in ['network', 'names.jq', 'rules.jq', 'plan.jq']:
        inp = r / 'openwrt/files/usr/share/wellboard' / name
        assert inp.resolve() == inp
        shutil.copy(inp, network / name)
    for path, digest in pins.items():
        target = deps / (P(path).name + '.apk')
        sp.run(['curl', '-fsSL', '--max-time', '12', '--proto', '=https', '--max-filesize', '1048576', '-o', target,
                'https://downloads.openwrt.org/releases/25.12.6/'+path+'.apk'], check=True)
        assert sha(target) == digest
    (deps / 'flock-2.41.5-r1.apk').rename(f / 'native-flock.apk')
    if options.expect_network_rejection:
        (f / 'reject-network').touch()
    (f / 'setup.sh').write_text((fixtures / 'manual-swap.sh.in').read_text())
    sp.run(['mke2fs', '-q', '-t', 'ext4', '-F', '-d', str(f), str(d / 'tools.img'), '380M'], check=True)
    raw = bytearray(zlib.decompress(img.read_bytes(), 31))
    import struct
    parts = [(raw[450 + 16 * i], *struct.unpack_from('<II', raw, 454 + 16 * i)) for i in range(4)]
    print('MBR', parts, len(raw))
    assert raw[510:512] == b'U\xaa' and parts[1][0] == 131 and (parts[2:] == [(0, 0, 0)] * 2)
    start = parts[1][1]
    assert start >= sum(parts[0][1:]) and raw[512 * start:512 * start + 4] == b'hsqs'
    struct.pack_into('<I', raw, 474, (512 << 11) - start)
    with (d / 'clean.img').open('xb') as disk:
        disk.write(raw)
        disk.truncate(512 << 20)
    env = dict(os.environ, LD_LIBRARY_PATH=str(q / 'lib/x86_64-linux-gnu'), QEMU_MODULE_DIR=str(q / 'lib/x86_64-linux-gnu/qemu'), TMPDIR=str(d))
    args = ['-name', 'wb-swap', '-smbios', 'type=1,product=wb-swap', '-L', str(q / 'share/seabios'), '-L', str(q / 'share/qemu'), '-machine', 'pc,accel=kvm', '-cpu', 'host', '-smp', '2', '-m', '1280', '-drive', 'file=clean.img,format=raw,if=virtio', '-drive', 'file=tools.img,format=raw,if=virtio,readonly=on', '-nic', 'none', '-display', 'none', '-vga', 'none', '-serial', 'stdio', '-monitor', 'none', '-no-reboot']
    p = pexpect.spawn(str(q / 'bin/qemu-system-x86_64'), args, cwd=str(d), env=env, encoding='utf-8', codec_errors='ignore', timeout=50)
    try:
        p.expect(['Please press Enter', 'root@[^#]+#'])
        p.sendline('')
        p.expect('root@[^#]+#')
        p.sendline('sleep 9; mount -t ext4 -o ro,noload /dev/vdb /mnt && sh /mnt/setup.sh; echo FINISHED:$?')
        p.expect('FINISHED:(\\d+)', timeout=235)
        print(p.before[-5000:])
        rc = p.match.group(1)
        tags = ['SOURCE_NETWORK_OK', 'VERIFIED_RW_TEST_DB', 'BAD_ROUTES_NO_STOP', 'NO_WATCHER_UNCHANGED', 'WATCH_RECOVERED same core PID', 'PASS_PACKAGE_ROLLBACK']
        if options.expect_network_rejection:
            tags += ['INSTALLED_NETWORK_REFUSED', 'flock: unrecognized option: w']
        else:
            tags += ['INSTALLED_NETWORK_CHECK_OK', 'CANDIDATE_WITH_SAME_WATCH']
        passed = all(tag in p.before for tag in tags)
        p.sendline('poweroff -f')
        p.expect(pexpect.EOF, timeout=15)
        assert rc == '0' and passed, rc
    finally:
        p.close(force=True)
print('scratch removed', not P(tmp).exists(), 'git paths', len(status().splitlines()), 'unchanged', orig == status())
