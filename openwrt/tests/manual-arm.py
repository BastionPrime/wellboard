"""Run the packaged BPI client in disposable ARM OpenWrt, not on the host."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess as sp
import tempfile
import uuid

import pexpect

if not __debug__:
    raise SystemExit('Run without -O')
parser = argparse.ArgumentParser()
for param in ('runtime', 'rootfs', 'packages', 'modules', 'dist', 'work'):
    parser.add_argument(param, type=Path)
mode = parser.add_mutually_exclusive_group()
mode.add_argument('--source-procd', action='store_true', help='Test current manager and init over the frozen r130 APKs')
mode.add_argument('--apk-only', metavar='TRUSTED_SHA256SUMS_SHA256',
                  help='Test installed 1.0.5-r131 ARM APKs; SHA256SUMS must also pin installed.sha')
parser.add_argument('--kill-installer',action='store_true',help='Kill the controller after both procd processes appear')
parser.add_argument('--kill-after-commit',action='store_true')
parser.add_argument('--kill-after-ack',action='store_true')
parser.add_argument('--lan-veth', type=Path, help='Run LAN routing tests with the matching armsr/armv8 veth module')
parser.add_argument('--rpc-smoke', action='store_true', help='Exercise the OpenWrt setup RPC over uhttpd in a dedicated guest')
a = parser.parse_args()
if a.rpc_smoke and (not (a.source_procd or a.apk_only is not None) or a.lan_veth or a.kill_installer or a.kill_after_commit or a.kill_after_ack):
    parser.error('RPC smoke requires --source-procd or --apk-only and its own guest')
if a.apk_only is not None and not re.fullmatch(r'[0-9a-f]{64}', a.apk_only):
    parser.error('--apk-only requires a trusted lowercase SHA-256 digest')
if a.lan_veth and (a.kill_installer or a.kill_after_commit or a.kill_after_ack):
    parser.error('LAN checks require the live trial')
assert sum((a.kill_installer,a.kill_after_commit,a.kill_after_ack))<=1
for path in (a.runtime, a.rootfs, a.packages, a.modules, a.dist, a.work):
    assert path.resolve(strict=True) == path


def digest(path):
    assert path.resolve() == path and path.is_file()
    return hashlib.sha256(path.read_bytes()).hexdigest()


# SHA256SUMS authenticates the three release APKs and the guest's payload checks.
# Reject any unlisted file: the guest installs all top-level APKs in its kit.
APK131 = {f'{name}-1.0.5-r131-aarch64_cortex-a53.apk'
          for name in ('wellboard', 'wellboard-core', 'luci-app-wellboard')}
INSTALLED131 = {
    '/usr/libexec/wellboard/profile', '/usr/bin/wellboard-core',
    '/etc/init.d/wellboard', '/etc/init.d/wellboard-core',
    '/usr/libexec/rpcd/wellboard', '/usr/libexec/rpcd/wellboard.setup',
    '/usr/share/wellboard/network', '/usr/share/wellboard/runtime.sh',
    '/usr/share/rpcd/acl.d/wellboard.json', '/usr/share/rpcd/acl.d/luci-app-wellboard.json',
    '/www/luci-static/resources/view/wellboard/redirect.js',
}


def checksums(raw, required, optional=()):
    entries = {}
    for line in raw.decode('ascii').removesuffix('\n').split('\n'):
        match = re.fullmatch(r'([0-9a-f]{64})  ([A-Za-z0-9/._-]+)', line)
        assert match, 'invalid checksum entry'
        sha, name = match.groups()
        assert name in required or name in optional, f'unexpected checksum entry: {name}'
        assert name not in entries, f'duplicate checksum entry: {name}'
        entries[name] = sha
    assert required <= entries.keys(), 'missing checksum entries'
    return entries


def apk131_manifest(dist, trusted):
    sums = dist/'SHA256SUMS'
    assert sums.resolve(strict=True) == sums and sums.is_file()
    raw = sums.read_bytes()
    assert hashlib.sha256(raw).hexdigest() == trusted, 'untrusted SHA256SUMS'
    entries = checksums(raw, APK131 | {'installed.sha'}, {
        'THIRD-PARTY-NOTICES.txt', 'install-wellboard-1.0.5-r131-aarch64_cortex-a53.sh',
    })
    assert {p.name for p in dist.iterdir()} == entries.keys() | {'SHA256SUMS'}, 'unlisted dist files'
    for name, expected in entries.items():
        assert digest(dist/name) == expected, f'bad checksum: {name}'
    installed = (dist/'installed.sha').read_bytes()
    assert hashlib.sha256(installed).hexdigest() == entries['installed.sha']
    checksums(installed, INSTALLED131)
    return raw, entries


assert digest(a.runtime/'qemu') == 'b488eab6024f00b2485256042f7d817732b8fc280f8d0a01b8728cb604699ad5'
assert digest(a.runtime/'kernel') == '2b9ce48df5536e993ee691339057828488e4a31be9c2bb5d3f6120f1135fcbb0'
assert digest(a.rootfs) == '02548ce31e882f117169a40422cde73463d9f768e84429ff84786b4d67ae8dc9'
assert all(not x.is_symlink() for x in a.runtime.iterdir())
if a.apk_only:
    release_sums, release_entries = apk131_manifest(a.dist, a.apk_only)
else:
    assert digest(a.dist/'SHA256SUMS') == 'b6029ba7927a8276aefba0a0e1c614afe9818024a0d861a6800b423c64b783e1'
    sp.run(['sha256sum','-c','SHA256SUMS'],cwd=a.dist,check=True)
guest_name = 'wb-arm-' + uuid.uuid4().hex[:12]
with tempfile.TemporaryDirectory(dir=a.work, prefix='arm131-' if a.apk_only else 'arm130-') as tmp:
    folder = Path(tmp)
    root = folder/'root.img'
    kit = folder/'kit'
    deps = kit/'deps'
    deps.mkdir(parents=True)
    shutil.copyfile(a.rootfs,root)
    with root.open('r+b') as out:
        out.truncate(384<<20)
    result = sp.run(['e2fsck','-fp',root])
    if result.returncode != 1:
        result.check_returncode()
    sp.run(['e2fsck','-fn',root],check=True)
    sp.run(['resize2fs',root],check=True)
    root.chmod(0o644)
    if a.apk_only:
        (kit/'SHA256SUMS').write_bytes(release_sums)
        for name, expected in release_entries.items():
            path = a.dist/name
            assert path.resolve() == path and path.is_file()
            shutil.copyfile(path, kit/name)
            assert digest(kit/name) == expected, f'changed during copy: {name}'
    else:
        for path in a.dist.iterdir():
            assert path.resolve() == path and path.is_file()
            shutil.copyfile(path,kit/path.name)
    for path in [*a.packages.glob('*/*.apk'), *a.modules.glob('*.apk')]:
        assert path.resolve()==path and not (deps/path.name).exists()
        shutil.copyfile(path,deps/path.name)
    assert len(list(deps.iterdir())) == 13
    assert digest(deps/'flock-2.41.5-r1.apk') == '09baeb293e12f7bbae97a431a5ebf0da623dbc62e1920f19cb5476a20414c474'
    if a.lan_veth:
        assert a.lan_veth.name == 'kmod-veth-6.12.112-r1.apk'
        assert digest(a.lan_veth) == '233282eb152179bf18efc9f5383dca35d8fe838a2c04aa1ec29509306269e9d4'
        shutil.copyfile(a.lan_veth,deps/a.lan_veth.name)
        lan = Path(__file__).resolve().with_name('manual-arm-lan.sh.in')
        assert lan.resolve() == lan and lan.is_file()
        shutil.copyfile(lan,kit/'check-lan.sh')
    # Legacy fixture sentinel also required by the Go, RPC and LAN harnesses.
    (kit/'wb-arm130').touch()
    if a.apk_only:
        (kit/'apk-only').touch()
    if a.kill_installer or a.kill_after_commit or a.kill_after_ack:
        (kit/'kill-installer').touch()
    if a.kill_after_commit or a.kill_after_ack:
        (kit/'kill-after-commit').touch()
    if a.kill_after_ack:
        (kit/'kill-after-ack').touch()
    if not a.apk_only:
        (kit/'installed.sha').write_text('c52f808c02a9c3c65c481390741136c1cd9da36b59b4aa139b78e27deb9eaa83  /usr/share/wellboard/network\n59bdaf303b927d1202781c73dd0bd9317a57f561506f3b3b5b5a22244a1c31c2  /usr/libexec/wellboard/profile\nf98a2f056fb3d5872c89ee6199407332465e43368174817cd6aeccc6e0267c3f  /usr/bin/wellboard-core\n')
    shutil.copyfile(Path(__file__).with_name('manual-arm.sh.in'),kit/'check.sh')
    repo = Path(__file__).resolve().parents[2]
    for sub in ['gocache', 'gopath']:
        cache = repo / '.build' / sub
        assert cache.resolve() == cache and cache.is_dir()
    overlay = folder/'overlay.json'
    replacements = {
        "/app/internal/migration/arm_guest.go": "/app/openwrt/tests/manual-arm-trial.go.in",
        "/app/internal/profilecmd/arm_guest_test.go": "/app/openwrt/tests/manual-arm-trial-test.go.in",
    }
    if not a.apk_only:
        stop = (repo/'internal/profilecmd/manual_trial_procd.go').read_text()
        call = 'cmd := trialCommand(ctx, "/etc/init.d/wellboard", "vpn_off")'
        assert stop.count(call) == 1
        (folder/'trial_procd.go').write_text(stop.replace(call, 'cmd := trialCommand(ctx, guestStopPath(), "vpn_off")'))
        replacements['/app/internal/profilecmd/manual_trial_procd.go'] = '/work/trial_procd.go'
    overlay.write_text(json.dumps({"Replace": replacements}))
    build = ['docker','run','--rm','--pull=never','--network','none','--cpus=3','--memory=3g',
            '-v',f'{repo}:/app:ro','-v',f'{repo}/.build/gocache:/cache',
            '-v',f'{repo}/.build/gopath:/gopath:ro','-v',f'{folder}:/work','-w','/app',
            '-e','GOCACHE=/cache','-e','GOPATH=/gopath','-e','CGO_ENABLED=0',
            '-e','GOARCH=arm64','-e','GOOS=linux','golang:1.23-alpine',
    ]
    sp.run(build + [
            'go','test','-c','-vet=off','-mod=readonly','-trimpath','-ldflags','-s -w',
            '-overlay=/work/overlay.json','-o','/work/kit/trial','./internal/profilecmd'],check=True)
    if a.source_procd:
        sp.run(build+['go','build','-mod=readonly','-trimpath','-ldflags','-s -w -X main.version=1.0.5',
                      '-o','/work/kit/source-manager','./cmd/wellboard-v0'],check=True)
        shutil.copyfile(repo/'openwrt/files/etc/init.d/wellboard',kit/'source-init')
        setup = repo/'openwrt/files/usr/libexec/rpcd/wellboard.setup'
        assert setup.resolve()==setup and setup.is_file()
        shutil.copyfile(setup, kit/'source-setup')
        runtime = repo/'openwrt/files/usr/share/wellboard/runtime.sh'
        assert runtime.resolve()==runtime and runtime.is_file()
        shutil.copyfile(runtime,kit/'source-runtime')
    if a.rpc_smoke:
        rpc = Path(__file__).resolve().with_name('manual-arm-rpc.sh.in')
        assert rpc.resolve()==rpc and rpc.is_file()
        shutil.copyfile(rpc,kit/'check-rpc.sh')
    image = folder/'kit.img'
    sp.run(['mke2fs','-q','-t','ext4','-L','WB130','-d',kit,image,'128M'],check=True)
    image.chmod(0o644)
    args = ['run','--name',guest_name,'--rm','-i','--pull=never','--network','none','--read-only',
            '--cap-drop=ALL','--security-opt=no-new-privileges','--user','65534:65534','--cpus=2',
            '--memory=2g','--pids-limit','96','--tmpfs','/tmp:rw,noexec,nosuid,size=32m',
            '--tmpfs','/var/tmp:rw,noexec,nosuid,nodev,size=384m,mode=0700,uid=65534,gid=65534',
            '-v',f'{a.runtime}:/vm:ro','-v',f'{root}:/root.img:ro','-v',f'{image}:/data.img:ro',
            '-e','LD_LIBRARY_PATH=/vm','ubuntu:24.04','/vm/qemu','-name',guest_name,
            '-machine','virt,accel=tcg,gic-version=3','-cpu','cortex-a53','-smp','2','-m','1024',
            '-nic','none','-nodefaults','-display','none','-sandbox',
            'on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny',
            '-serial','stdio','-monitor','none','-no-reboot','-kernel','/vm/kernel','-append',
            'console=ttyAMA0 root=/dev/vdb rootfstype=ext4 rw rootwait panic=2',
            '-drive','file=/root.img,format=raw,if=none,id=os,snapshot=on','-device','virtio-blk-device,drive=os',
            '-drive','file=/data.img,format=raw,if=none,id=kit,readonly=on','-device','virtio-blk-device,drive=kit']
    guest = pexpect.spawn('docker',args,encoding='utf-8',codec_errors='ignore',timeout=90)
    try:
        guest.expect('Please press Enter')
        guest.sendline('')
        guest.expect(r'root@(?:OpenWrt|\(none\)):[^#]*#')
        guest.sendline('for i in $(seq 1 30);do ubus call system board >/dev/null 2>&1 && break; sleep 1;done; echo SYSCHECK:$?')
        guest.expect(r'SYSCHECK:0')
        guest.sendline('sleep 8; mount -t ext4 -o ro,noload,nodev,nosuid,noexec /dev/vda /mnt && sh /mnt/check.sh; echo RESULT130:$?')
        guest.expect(r'RESULT130:(\d+)',timeout=700 if a.rpc_smoke else (520 if a.lan_veth else 410))
        status = guest.match.group(1)
        output = guest.before.replace('\r','')
        print(output[-5200:] if a.lan_veth or a.rpc_smoke else output[-3400:])
        guest.sendline('cd /; sync; poweroff')
        guest.expect(pexpect.EOF,timeout=25)
        if a.rpc_smoke:
            for marker in ('ACL_DENIED','START_ACCEPTED','INFLIGHT_NOT_OFF','START_DONE','STOP_ACCEPTED','HISTORY_OK','OFF_VERIFIED','SMOKE_OK'):
                assert 'ARM_RPC_' + marker in output, marker
        if a.apk_only:
            assert 'ARM_APK_ONLY_UNCHANGED' in output and 'ARM_SOURCE_PROCD' not in output
        if a.lan_veth:
            assert 'ARM_LAN_TRANSPARENT_OK' in output and 'ARM_LAN_RESULT=0' in output
        if a.kill_after_commit:
            assert 'ARM_COMMITTED_BEFORE_KILL' in output
        if a.kill_after_ack:
            assert 'ARM_ACK_BEFORE_KILL' in output
        if a.kill_installer or a.kill_after_commit or a.kill_after_ack:
            assert 'ARM_INSTALLER_KILLED' in output and 'ARM_PARENT_LOSS_OFF' in output
        assert status=='0' and 'ARM_INSTALLED_NETWORK_OK' in output and 'ARM_FLOCK_OK' in output and 'ARM_IMPORTED_CORE_OK' in output and 'ARM_TRIAL_RETURN_OK' in output and 'ARM_PROCD_STOPPED' in output
    except (pexpect.TIMEOUT,pexpect.EOF):
        print(guest.before[-1400:])
        raise
    finally:
        if guest_name in sp.check_output(['docker','ps','--format','{{.Names}}'],text=True).splitlines():
            sp.run(['docker','stop','-t','4',guest_name],timeout=15,check=True)
        guest.close(force=True)
