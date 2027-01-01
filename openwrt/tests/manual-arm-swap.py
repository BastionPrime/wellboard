"""Test frozen r131 APKs in a disposable ARM guest, offline by default."""
import argparse
from contextlib import contextmanager, nullcontext
import hashlib
import importlib.util
import io
import ipaddress
import json
from pathlib import Path
import re
import shlex
import shutil
import signal
import subprocess as sp
import sys
import tarfile
from types import SimpleNamespace
import tempfile
import uuid

import pexpect

VERSION = '1.0.5-r131'
SOURCE_SHA = '4ecf7b2598562d0939a00fea7a79f83cfe53f2bb18ea80db9411a89ce3de9a16'
DIST_SHA = '61cab39a7e88411332d6afbce3816097ba9c8b653e27f5e4ad43da61a3ae04f0'
TESTKIT_SHA = '74fb3eb31bf8d68641dae376c6d722b29b08d616568e9dacab302f2f62ecb9e5'
RECOVERY_SHA = '35afd15e5083c2b4bb5d6c475f83627d3ed642a01f657780fce19be1c8f0f2c9'
INDEX_SHA = 'b1aaa114e5c15eb55632cc5892040ec4ae13bf131ea39e06ae96af566b03cd58'
ROOT_SHA = '02548ce31e882f117169a40422cde73463d9f768e84429ff84786b4d67ae8dc9'
QEMU_SHA = 'b488eab6024f00b2485256042f7d817732b8fc280f8d0a01b8728cb604699ad5'
KERNEL_SHA = '2b9ce48df5536e993ee691339057828488e4a31be9c2bb5d3f6120f1135fcbb0'
VETH_SHA = '233282eb152179bf18efc9f5383dca35d8fe838a2c04aa1ec29509306269e9d4'
GO_IMAGE = 'golang:1.23-alpine'
QEMU_IMAGE = 'ubuntu:24.04'
APK_NAMES = tuple(f'{n}-{VERSION}-aarch64_cortex-a53.apk'
                  for n in ('wellboard', 'wellboard-core', 'luci-app-wellboard'))
NIKKI = {
    'luci-app-nikki-1.26.2-r1.apk': 'e5950a129822ced1c5687241437f23d4e593712f43f79c5df6076b946333f425',
    'luci-i18n-nikki-ru-26.283.34061~31339d5.apk': 'b8c940b9f34285e3a39691f8b0bf726c74b2bac0418a882f3cf19a6d88c32d80',
    'mihomo-alpha-2026.08.16.apk': '5022c7ccde2eed356de0cc6e3fbdc549d73032f853ca9566592f23851445e617',
    'nikki-2026.10.10-r1.apk': 'c32213a8864d2a3a7a2043ff49934f055a3dc6396f8661e9aa5c54ed5e9ac3bc',
}
DEPS = {
    'flock-2.41.5-r1.apk': '09baeb293e12f7bbae97a431a5ebf0da623dbc62e1920f19cb5476a20414c474',
    'ip-full-6.18.0-r2.apk': 'd9dd68c39d294d59050f8bafad581e4acc40eb38412c1fac6e067b7c2b4dba86',
    'libbpf1-1.6.2-r1.apk': '6de4b4bafb24b6842444928e6fd0829ecfd353de4bdf985330a3ecb742045d2d',
    'libelf1-0.192-r1.apk': '202166d12baadb287274ceed03b882bd6ca2007258d75667b5930eb56ac5d1cd',
    'curl-8.23.0-r1.apk': '201653dddd853138ccfce3fdb705e9772f5cdb6e92e8fb9ce0fdbc9fa5676326',
    'jq-1.8.1-r2.apk': '1d506c2057065bae23c225483f78de5eb0ec3fd3aaf5aa42ad52b4c6bdd36f81',
    'libcurl4-8.23.0-r1.apk': '01ee905a0927837dcd40c3bdabfbaaaa4c31e70402b555f20147c3bfb0f1bd41',
    'libnghttp2-14-1.70.0-r1.apk': '2624bbbf4bf5903c1f45a50f6a506e653e06db1d388b2f4f17230826359f79fc',
    'kmod-inet-diag-6.12.112-r1.apk': '84475644146ff155eff2c861825029f93eee9b7164921f6039f52fe7910ba225',
    'kmod-nf-socket-6.12.112-r1.apk': '5404406f218028da96b2b2f55cdd7900cb191ac3148f5ee6fd043b0353dfbc09',
    'kmod-nf-tproxy-6.12.112-r1.apk': '96f4c32f99176865b7b8047e26c189f72b3fd2c765723e8c7c6d753911652ded',
    'kmod-nft-socket-6.12.112-r1.apk': '82cce25c3a008cf5e7c5fdef1a9bc406e2259cc92ba8dfba9910576e574339a0',
    'kmod-nft-tproxy-6.12.112-r1.apk': '4e44f171dc764cdb18e875bbcb5a615a5350179e4b0e9a85065caabe51dd3ef5',
}
FLOCK = 'flock-2.41.5-r1.apk'
BPI_ROOT_SHA = '96924cd44fd467507d7de007a4333bf60ef5f5bc7383538b64a5101fdbb8dd18'
BPI_KMOD_ABI = '6.12.112-1-f0a7348f9cb959e1bf4d0447669b031e'
BPI_KMOD = {
    'kmod-inet-diag-6.12.112-r1.apk': '4e2fa5c20f02c7ec0ded96017f117b39e56aa8a064b5d608941643ab79692e3b',
    'kmod-nf-socket-6.12.112-r1.apk': 'a16c2a2591da964bae787def274290743d3a6a924cd2c464fcd793799f33d270',
    'kmod-nf-tproxy-6.12.112-r1.apk': 'ad46c2522cc2d4e818fc3bdfc9d358b6a5f3b5735930c0b97aaa3e57dbbd3a27',
    'kmod-nft-socket-6.12.112-r1.apk': '6015f0117f559a416d3b96443f81eec0e4c553d224b981e158a9ecba5452f914',
    'kmod-nft-tproxy-6.12.112-r1.apk': 'd2cdb3f1d2766ca042563cd57d54d318dcec7971ed1cc9e173ee136b66bd0555',
}
CLEAN_INDEX = {
    'armsr': 'a9a137f0e30c823ec9a142aedafc2d34029bc6739e33ce4778d644ba32473da3',
    'filogic': '54503e75532158632692349b7072c8d381ef892253c5cc9778a5d5f88f969ce5',
    'target': '16ec279947a2b2edfa04af69bc89b871620f6f31a3cb4fb3db1157f50aa40bb2',
    'base': '7465f128ebd6a6dcb3cfef8157ea96e8233ae7e831a51be28dca964b83b37bd2',
    'packages': 'cfbc1d12de9aec2fa89e380276ee301463e573594dab500fbe2481ec25937cf2',
}
CLEAN_EVENTS = ['ARM_CLEAN_KERNEL_OK', 'ARM_CLEAN_ROOT_OK', 'ARM_CLEAN_DEPS_OK',
                'ARM_CLEAN_CHECK_OK', 'ARM_CLEAN_INSTALL_OK', 'ARM_CLEAN_OFF_OK',
                'ARM_CLEAN_LUCI_OK', 'ARM_CLEAN_REMOVE_OK', 'ARM_CLEAN_PASS']
FIXTURES = {'manual-arm-lan.sh.in': 'check-lan.sh', 'manual-arm-swap.sh.in': 'setup.sh',
            'manual-arm-swap-recovered.sh.in': 'check-recovered.sh'}
GO_FIXTURES = {'manual-arm-swap-test.go.in': 'arm_swap_guest_test.go',
               'manual-arm-swap-probes.go.in': 'arm_swap_probes_test.go'}


WATCH_PROCESS_BASE = ('internal/migration/manual_starting.go', 'internal/profilecmd/main.go',
                      'internal/profilecmd/manual_lan.go', 'internal/profilecmd/manual_stop.go',
                      'internal/profilecmd/manual_watch.go', 'internal/migration/manual_transition.go',
                      'internal/profilecmd/manual_stop_test.go')
WATCH_PROCESS_EXTRA = tuple(f'internal/migration/manual_{name}.go' for name in (
    'active', 'backup', 'bind', 'restored', 'stopping', 'keep', 'keep_boot', 'keep_return', 'journal_check',
    'preflight', 'return', 'return_data', 'keep_resume', 'trial', 'trial_hwid')) + tuple(
    f'internal/profilecmd/manual_{name}.go' for name in (
        'keep', 'keep_start', 'keep_rpc', 'keep_return', 'keep_resume', 'trial_paths', 'peer', 'connectivity', 'confirm',
        'trial_stop', 'trial_cli', 'trial_start', 'trial_probe', 'recovery', 'switch_diagnostic'))
WATCH_PROCESS_SOURCES = WATCH_PROCESS_BASE + WATCH_PROCESS_EXTRA
KEEP_BOOT_EVENTS = ['ARM_KEEP_REBOOTED', 'ARM_KEEP_SERVICES_OK', 'ARM_KEEP_ROUTER_OK',
                    'ARM_KEEP_LAN_OK', 'ARM_KEEP_BOOT_PASS']
RETURN_INSTALLED_EVENTS = ['ARM_RETURN_FIXTURES_OK', 'ARM_RETURN_CONSENT_REFUSED', 'ARM_RETURN_VERIFIED',
                           'ARM_RETURN_RESTORED', 'ARM_RETURN_CLOSED', 'ARM_RETURN_PASS']

PRIOR_EVENTS = ['ARM_TRIAL_VERIFIED', 'ARM_PRIOR_CLOSED', 'ARM_PRIOR_RETIRED', 'ARM_NEXT_PREPARED']
VPN_EXIT_EVENTS = ['ARM_VPN_EXIT_READY', 'ARM_VPN_EXIT_DENIED', 'ARM_VPN_EXIT_RESTORED']


def expected_events(kill_active, internet_preflight, internet, installer_preflight=False, clean=False,
                    confirm=False, watch_process=False, trial_cli=False, *, fail_active_lan=False, keep_cli=False,
                    return_installed=False, fail_vpn_exit=False, delay_return_lan=False):
    if trial_cli:
        events = ['ARM_SWAP_LEGACY_READY', 'ARM_TRIAL_PREPARED', 'ARM_TRIAL_CONSENT_REFUSED',
                  'ARM_TRIAL_BLOCKED', 'ARM_TRIAL_UNTOUCHED']
        if keep_cli:
            return events + ['ARM_TRIAL_VERIFIED', 'ARM_KEEP_INSTALLED', 'ARM_KEEP_BOOT_READY',
                             'ARM_SWAP_PASS'] + KEEP_BOOT_EVENTS + (RETURN_INSTALLED_EVENTS if return_installed else [])
        if fail_active_lan:
            events.append('ARM_TRIAL_LAN_DENIED')
            if delay_return_lan:
                events.append('ARM_TRIAL_RETURN_DELAY')
            return events + ['ARM_TRIAL_LAN_RETURN', 'ARM_TRIAL_LAN_RESULT',
                             'ARM_SWAP_RECOVERED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
        if kill_active:
            return events + ['ARM_TRIAL_ACTIVE', 'ARM_TRIAL_KILLED', 'ARM_TRIAL_CHECKING',
                             'ARM_SWAP_RECOVERED', 'ARM_CONFIRM_ID_REFUSED', 'ARM_CONFIRM_BLOCKED',
                             'ARM_CONFIRM_VERIFIED', 'ARM_CONFIRM_REPEAT_REFUSED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
        return events + ['ARM_TRIAL_VERIFIED', 'ARM_SWAP_RECOVERED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
    if clean:
        return CLEAN_EVENTS
    if installer_preflight:
        return ['ARM_RECOVERED_ROUTER_OK', 'ARM_RECOVERED_LAN_OK', 'ARM_SWAP_LEGACY_READY',
                'ARM_INSTALLER_LIVE_REFUSED', 'ARM_INSTALLER_INVENTORY_OK', 'ARM_INSTALLER_BAD_KIT_REFUSED',
                'ARM_INSTALLER_LOCK_REFUSED', 'ARM_INSTALLER_PREFLIGHT_OK',
                'ARM_RECOVERED_ROUTER_OK', 'ARM_RECOVERED_LAN_OK', 'ARM_INSTALLER_STATE_OK']
    if internet_preflight:
        return [f'ARM_WAN_{phase}_{role}_OK' for phase in ('BASELINE', 'BLOCKED', 'RESTORED')
                for role in ('ROUTER', 'LAN')] + ['ARM_WAN_PREFLIGHT_PASS']
    before = 'ARM_WAN_LEGACY' if internet else 'ARM_RECOVERED'
    events = [f'{before}_ROUTER_OK', f'{before}_LAN_OK', 'ARM_SWAP_LEGACY_READY']
    if watch_process:
        events.append('ARM_WATCH_INVALID_PEER_REFUSED')
    events += ['ARM_SWAP_START', 'ARM_SWAP_CANDIDATE', 'ARM_SWAP_ACTIVE']
    if fail_vpn_exit:
        events += VPN_EXIT_EVENTS
    events += ['ARM_WAN_ACTIVE_ROUTER_OK', 'ARM_WAN_ACTIVE_LAN_OK'] if internet else ['ARM_LAN_TRANSPARENT_OK']
    events += ['ARM_SWAP_TRAFFIC', 'ARM_SWAP_KILLED_ACTIVE' if kill_active else 'ARM_SWAP_RETURN_PENDING']
    if watch_process:
        events.append('ARM_WATCH_AWAITING_PROBES')
    events.append('ARM_SWAP_RECOVERED')
    if fail_vpn_exit:
        events.append('ARM_TRIAL_RUNTIME_IDLE')
    if confirm and not fail_vpn_exit:
        return events + ['ARM_CONFIRM_ID_REFUSED', 'ARM_CONFIRM_BLOCKED', 'ARM_CONFIRM_VERIFIED',
                         'ARM_CONFIRM_REPEAT_REFUSED', 'ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']
    for role in ('ROUTER', 'LAN'):
        if internet:
            events.append(f'ARM_WAN_RECOVERED_{role}_OK')
        events.append(f'ARM_RECOVERED_{role}_OK')
    return events + ['ARM_SWAP_CLOSED', 'ARM_SWAP_PASS']


def require(ok, message):
    if not ok:
        raise ValueError(message)


def regular(path):
    require(path.resolve(strict=True) == path and path.is_file(), f'not a canonical file: {path}')
    return path


def digest(path):
    with regular(path).open('rb') as f:
        return hashlib.file_digest(f, 'sha256').hexdigest()


def verify(path, expected):
    require(digest(path) == expected, f'bad SHA256: {path}')
    return path


def manifest(path, expected):
    raw = regular(path).read_bytes()
    require(hashlib.sha256(raw).hexdigest() == expected, f'bad SHA256: {path}')
    entries = {}
    for line in raw.decode('ascii').splitlines():
        match = re.fullmatch(r'([a-f0-9]{64})  ([A-Za-z0-9_.+@/-]+)', line)
        require(match, f'invalid checksum line in {path.name}')
        sha, name = match.groups()
        require(all(p not in ('', '.', '..', '.build') for p in name.split('/'))
                and name not in entries, f'invalid or duplicate path: {name}')
        entries[name] = sha
    require(entries, f'empty checksum list: {path}')
    return entries


def copy_pinned(src, dst, sha, *, new=False):
    dst.parent.mkdir(parents=True, exist_ok=True)
    if new:
        with regular(src).open('rb') as inp, dst.open('xb') as out:
            shutil.copyfileobj(inp, out)
    else:
        shutil.copyfile(regular(src), dst)
    dst.chmod(0o755 if src.stat().st_mode & 0o111 else 0o644)
    verify(dst, sha)


def read_index(stdin):
    index = stdin.read(1591)
    require(len(index) == 1590 and hashlib.sha256(index).hexdigest() == INDEX_SHA,
            'pass the pinned Nikki packages.adb via stdin (1590 bytes)')
    return index


def release_inputs(work):
    release = work/'pub131'
    source = manifest(release/'source.sha256', SOURCE_SHA)
    dist = manifest(release/'dist/SHA256SUMS', DIST_SHA)
    kit = manifest(release/'testkit/SHA256SUMS', TESTKIT_SHA)
    require(set(dist) == set(APK_NAMES) | {'THIRD-PARTY-NOTICES.txt',
            f'install-wellboard-{VERSION}-aarch64_cortex-a53.sh'}, 'unexpected release inventory')
    require(set(kit) == set(APK_NAMES) | {'installed.sha'}, 'unexpected testkit inventory')
    require(all(dist[n] == kit[n] for n in APK_NAMES), 'testkit APKs differ from release')
    return release, source, dist, kit


def legacy_archives(kit, binary):
    init = b'''#!/bin/sh /etc/rc.common
USE_PROCD=1
start_service() {
 procd_open_instance wellboard
 procd_set_param command /usr/bin/wellboard serve
 procd_set_param stderr 1
 procd_close_instance
}
'''
    files = ['usr/bin/wellboard', 'usr/bin/wellboard-core', 'etc/init.d/wellboard',
             'etc/init.d/wellboard-core', 'usr/share/luci/menu.d/luci-app-wellboard.json',
             'usr/share/rpcd/acl.d/luci-app-wellboard.json', 'usr/share/wellboard/templates/',
             'www/luci-static/resources/view/wellboard/', 'www/wellboard/']
    files += [f'www/wellboard/assets{i}/' for i in range(6)]
    files += [f'usr/share/wellboard/templates/f{i}.yaml' for i in range(18)]
    files += [f'www/luci-static/resources/view/wellboard/f{i}.js' for i in range(18)]
    files += [f'www/wellboard/assets{i % 6}/f{i}.html' for i in range(19)]
    files += ['etc/rc.d/K10wellboard', 'etc/rc.d/S99wellboard']
    require(len(files) == 72, 'unexpected legacy program inventory')
    for name, members in [('program.tar', files), ('controller.tar',
                            ['usr/share/ucode/luci/controller/admin/wellboard.uc'])]:
        with tarfile.open(kit/name, 'w', format=tarfile.USTAR_FORMAT) as tar:
            for path in members:
                info = tarfile.TarInfo(path)
                body = None
                if path.endswith('/'):
                    info.type, info.mode = tarfile.DIRTYPE, 0o755
                elif path.startswith('etc/rc.d/'):
                    info.type, info.mode = tarfile.SYMTYPE, 0o777
                    info.linkname = '../init.d/wellboard'
                else:
                    data = binary.read_bytes() if path == 'usr/bin/wellboard' else (
                        init if path == 'etc/init.d/wellboard' else b'# synthetic file only')
                    body, info.size = io.BytesIO(data), len(data)
                    info.mode = 0o755 if path.startswith(('etc/init.d/', 'usr/bin/')) else 0o644
                tar.addfile(info, body)


def extract_cli(image, kit):
    apk = regular(kit/'release'/APK_NAMES[0])
    expected = [line.split()[0] for line in (kit/'installed.sha').read_text().splitlines()
                if line.endswith('  /usr/libexec/wellboard/profile')]
    require(len(expected) == 1, 'expected one installed CLI digest')
    cmd = ['docker', 'run', '--rm', '--pull=never', '--network', 'none', '--read-only',
           '--cap-drop=ALL', '--user=65534:65534', '--security-opt=no-new-privileges',
           '--tmpfs', '/tmp:rw,noexec,nosuid,nodev,size=64m', '-v', f'{apk}:/in.apk:ro',
           '-w', '/tmp', image, 'sh', '-ec',
           'apk --no-network --allow-untrusted extract /in.apk >/dev/null; '
           'test "$(readlink usr/bin/wellboard)" = ../libexec/wellboard/profile; '
           'cat usr/libexec/wellboard/profile']
    with (kit/'wellboard').open('xb') as f:
        sp.run(cmd, check=True, stdout=f, timeout=60)
    verify(kit/'wellboard', expected[0]).chmod(0o700)


def stage_confirmation(helper, sha, dest, dist, *, keep_cli=False, return_installed=False):
    require(0 < regular(helper).stat().st_size <= 64 << 20, 'invalid confirmation helper size')
    copy_pinned(helper, dest, sha)
    raw = dest.read_bytes()
    require(raw[:6] == b'\x7fELF\x02\x01' and raw[18:20] == b'\xb7\x00'
            and b'migrate-manual-confirm-return' in raw and b'test-manual-recover' not in raw
            and all(dist[name].encode('ascii') in raw for name in APK_NAMES)
            and DEPS[FLOCK].encode('ascii') in raw, 'expected a release-bound ARM64 confirmation helper')
    require(not keep_cli or b'--confirm-permanent-switch=' in raw, 'permanent install CLI missing')
    require(not return_installed or (keep_cli and b'migrate-manual-return-installed' in raw),
            'installed return CLI missing or not in keep mode')
    dest.chmod(0o700)


def watch_process_digest(root):
    hashes = {name: digest(root/name) for name in WATCH_PROCESS_SOURCES}
    content = ''.join(f'{sha}  {name}\n' for name, sha in hashes.items())
    return hashlib.sha256(content.encode('ascii')).hexdigest(), hashes


def stage_watch_process(root, source, expected):
    actual, hashes = watch_process_digest(root)
    require(actual == expected, 'wrong watcher process source digest')
    for name, sha in hashes.items():
        dest = source/name
        require(dest.parent.is_dir() and dest.parent.resolve(strict=True) == dest.parent,
                f'not a canonical source directory: {dest.parent}')
        new = name in WATCH_PROCESS_EXTRA and not dest.exists() and not dest.is_symlink()
        if not new:
            regular(dest)
        copy_pinned(root/name, dest, sha, new=new)


def build(root, scratch, source, staged_dist, kit, installer_preflight=False):
    spec = importlib.util.spec_from_file_location('r131_recovery_builder', source/'scripts/build-recovery.py')
    require(spec and spec.loader, 'recovery builder missing')
    builder = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(builder)
    sp.run(['docker', 'image', 'inspect', builder.IMAGE, GO_IMAGE, QEMU_IMAGE],
           check=True, stdout=sp.DEVNULL)
    builder.tempfile = SimpleNamespace(TemporaryDirectory=lambda: tempfile.TemporaryDirectory(dir=scratch))

    def offline_output(cmd):
        require(cmd[:2] == ['docker', 'run'] and '--network' in cmd
                and cmd[cmd.index('--network')+1] == 'none', 'unexpected pin builder command')
        return sp.check_output(cmd[:2] + ['--pull=never'] + cmd[2:], timeout=180)

    builder.subprocess = SimpleNamespace(run=sp.run, check_output=offline_output, DEVNULL=sp.DEVNULL)
    pin_source, apk_hashes = builder.pins(staged_dist, VERSION)
    require(set(apk_hashes.values()) == {digest(kit/'new'/name) for name in APK_NAMES},
            'candidate inputs changed during pin generation')
    combined = not installer_preflight and not (kit/'trial-cli').is_file()
    if installer_preflight:
        extract_cli(builder.IMAGE, kit)
    if combined:
        (scratch/'pins.go').write_text(pin_source)
        (scratch/'flock.go').write_text(builder.manual_pins(kit/'new'/FLOCK))
        overlay = {'/app/internal/migration/candidate_pins104.go': '/work/pins.go',
                   '/app/internal/migration/manual_pins.go': '/work/flock.go'}
        fixtures = GO_FIXTURES.copy()
        if (kit/'watch-process').is_file():
            fixtures['manual-arm-watch-process.go.in'] = 'arm_watch_process_test.go'
        for fixture, target in fixtures.items():
            shutil.copyfile(regular(root/'openwrt/tests'/fixture), scratch/target)
            require(not (source/'internal/profilecmd'/target).exists(), f'overlay would replace {target}')
            overlay[f'/app/internal/profilecmd/{target}'] = f'/work/{target}'
        (scratch/'overlay.json').write_text(json.dumps({'Replace': overlay}))
    gopath, gocache = (root/'.build'/name for name in ('gopath', 'gocache'))
    for cache in (gopath, gocache):
        require(cache.is_dir() and cache.resolve() == cache, f'cache missing: {cache}')
    cmd = ['docker', 'run', '--rm', '--pull=never', '--network', 'none', '--cpus=3', '--memory=3g',
           '-v', f'{source}:/app:ro', '-v', f'{gopath}:/gopath:ro', '-v', f'{gocache}:/cache',
           '-v', f'{scratch}:/work', '-w', '/app', '-e', 'GOPATH=/gopath', '-e', 'GOCACHE=/cache',
           '-e', 'GOTOOLCHAIN=local', '-e', 'GOPROXY=off', '-e', 'GOSUMDB=off',
           '-e', 'CGO_ENABLED=0', '-e', 'GOARCH=arm64', '-e', 'GOOS=linux', GO_IMAGE]
    flags = ['-mod=readonly', '-trimpath', '-ldflags', '-s -w']
    if combined:
        sp.run(cmd + ['go', 'test', '-c', '-vet=off', *flags, '-overlay=/work/overlay.json',
                      '-o', '/work/guest/combined', './internal/profilecmd'], check=True, timeout=600)
    sp.run(cmd + ['go', 'build', *flags, '-o', '/work/legacy-wellboard', './cmd/wellboard'],
           check=True, timeout=600)
    legacy_archives(kit, scratch/'legacy-wellboard')
    commands = [shlex.split(line) for line in (source/'openwrt/tests/manual-indexed-cycle.sh').read_text().splitlines()
                if line.startswith('/sbin/apk mkpkg ')]
    require(len(commands) == 2 and {cmd[-1] for cmd in commands} == {'platform.apk', 'dummy.apk'},
            'unexpected fixture APK commands')
    for args in commands:
        sp.run(['docker', 'run', '--rm', '--pull=never', '--network', 'none', '--cap-drop=ALL',
                '--security-opt=no-new-privileges', '-v', f'{kit}:/out', '-w', '/out', builder.IMAGE,
                *args], check=True, timeout=60)


class StageLog:
    def __init__(self, trial_kill=False, *, fail_active_lan=False, keep_cli=False, return_installed=False,
                 fail_vpn_exit=False, delay_return_lan=False):
        self.delay_return_lan = delay_return_lan
        self.pending = ''
        self.events = []
        self.trial_kill = trial_kill
        self.fail_active_lan = fail_active_lan
        self.fail_vpn_exit = fail_vpn_exit
        self.keep_cli = keep_cli
        self.return_installed = return_installed
        self.trial_pids = None
        self.result_at = None
        self.boot_result_at = None
        self.return_result_at = None
        self.prior = False

    def write(self, text):
        raw = self.pending + text
        strict = self.trial_kill or self.fail_active_lan or self.keep_cli or self.fail_vpn_exit
        lines = (raw if strict else raw.replace('\r', '')).split('\n')
        tail = lines.pop()
        self.pending = tail[-4096:]
        if strict and len(tail) > 4096:
            self.pending = tail[:4096] + '\x00'
        for raw_line in lines:
            evidence = raw_line.rstrip('\r')
            line = evidence.replace('\r', '')
            marker = re.match(r'^\s*(?:[^\s]+\.go:\d+: )?(ARM_[A-Z0-9_]+)\b', line)
            if strict and re.fullmatch(r'ARM_SWAP_RESULT:[0-9]+', evidence):
                require(self.result_at is None, 'duplicate guest result')
                self.result_at = len(self.events)
            if self.keep_cli and marker and marker[1] in ('ARM_SWAP_RESULT', 'ARM_BOOT_RESULT'):
                require(evidence == f'{marker[1]}:0', f'invalid guest result: {marker[1]}')
                if marker[1] == 'ARM_BOOT_RESULT':
                    require(self.boot_result_at is None and self.result_at is not None, 'duplicate or premature boot result')
                    self.boot_result_at = len(self.events)
                print(evidence, flush=True)
                continue
            if self.return_installed and marker and marker[1] == 'ARM_RETURN_RESULT':
                require(self.boot_result_at is not None and self.return_result_at is None,
                        'duplicate or premature return result')
                result = re.fullmatch(r'ARM_RETURN_RESULT:(0|[1-9][0-9]{0,2})', evidence)
                require(result, 'invalid guest return result')
                require(result[1] == '0', f'guest return failed; rc={result[1]}, markers={len(self.events)}')
                self.return_result_at = len(self.events)
                print(evidence, flush=True)
                continue
            if self.return_installed and marker and marker[1] in RETURN_INSTALLED_EVENTS:
                name = marker[1]
                require(self.boot_result_at is not None and self.return_result_at is None,
                        'return evidence outside the return phase')
                if name == 'ARM_RETURN_VERIFIED':
                    match = re.fullmatch(r'ARM_RETURN_VERIFIED router=([0-9]{1,5}) lan=([0-9]{1,5}) rejected=0',
                                         evidence)
                    require(match and min(map(int, match.groups())) >= 2, 'invalid installed return path counts')
                else:
                    require(evidence == name, f'malformed return evidence: {name}')
                self.events.append(name)
                print(evidence, flush=True)
                continue
            stage = re.fullmatch(r'ARM_SWAP_STAGE=([a-zA-Z0-9_-]{1,64}) (uptime|status)=(\d{1,12})', line)
            if re.fullmatch(r'ARM_WATCH phase=(?:active|stopping|restored|starting|resuming|checking|none) '
                            r'trial=[01] pending=[01] installed=(?:candidate|legacy|none) '
                            r'enabled=(?:[01]|unknown) slots= *[0-9]{1,4} uptime=[0-9]{1,12}', line):
                print(line, flush=True)
            elif re.fullmatch(r'ARM_WATCH_RESULT=(?:deadline|busy|active|conflict|service|command|snapshot|published|'
                              r'pending|uci|tree|apk-(?:config|inventory|kit|removal|solver)|unknown|unexpected)', line):
                print(line, flush=True)
            elif self.trial_kill and marker and marker[1] in (
                    'ARM_TRIAL_ACTIVE', 'ARM_TRIAL_KILLED', 'ARM_TRIAL_CHECKING'):
                name = marker[1]
                pid = r'([1-9][0-9]{0,6})'
                if name == 'ARM_TRIAL_ACTIVE':
                    match = re.fullmatch(rf'{name} controller={pid} watcher={pid} '
                                         r'router=([0-9]{1,5}) forwarded=([0-9]{1,5}) '
                                         r'delivered=([0-9]{1,5}) direct=([0-9]{1,5}) rejected=0',
                                         evidence)
                    require(match, 'malformed trial active evidence')
                    controller, watcher = map(int, match.groups()[:2])
                    require(self.trial_pids is None and controller != watcher
                            and all(2 <= n <= 4194304 for n in (controller, watcher)),
                            'invalid or duplicate trial active PIDs')
                    require(all(int(n) >= low for n, low in zip(match.groups()[2:], (4, 2, 1, 1))),
                            'incorrect trial active path counts')
                    self.trial_pids = controller, watcher
                elif name == 'ARM_TRIAL_KILLED':
                    match = re.fullmatch(rf'{name} controller={pid} status=137', evidence)
                    require(match and self.trial_pids and int(match[1]) == self.trial_pids[0],
                            'invalid trial killed evidence')
                else:
                    match = re.fullmatch(rf'{name} watcher={pid}', evidence)
                    require(match and self.trial_pids and int(match[1]) == self.trial_pids[1],
                            'invalid trial checking evidence')
                self.events.append(name)
                print(evidence, flush=True)
            elif marker and marker[1] == 'ARM_TRIAL_RETURN_DELAY':
                require(self.delay_return_lan and self.fail_active_lan and self.result_at is None
                        and self.events[-1:] == ['ARM_TRIAL_LAN_DENIED'], 'unexpected trial return delay')
                match = re.fullmatch(r'ARM_TRIAL_RETURN_DELAY router=([0-9]{1,5}) lan=0 rejected=([0-9]{1,5}) '
                                     r'seconds=([1-9][0-9]{1,2}) checking=1', evidence)
                require(match, 'malformed trial return delay')
                router, rejected, seconds = map(int, match.groups())
                require(router >= 2 and rejected >= 3 and 13 <= seconds < 180, 'invalid trial return delay')
                self.events.append(marker[1])
                print(evidence, flush=True)
            elif self.fail_active_lan and marker and marker[1] in (
                    'ARM_TRIAL_LAN_DENIED', 'ARM_TRIAL_LAN_RETURN', 'ARM_TRIAL_LAN_RESULT'):
                name = marker[1]
                count = r'([0-9]{1,5})'
                if name == 'ARM_TRIAL_LAN_DENIED':
                    match = re.fullmatch(rf'{name} router={count} ingress={count} delivered={count} '
                                         rf'rejected={count} forwarded=0 direct=0 escaped=0', evidence)
                    require(match, 'malformed trial LAN denial evidence')
                    router, ingress, delivered, rejected = map(int, match.groups())
                    require(min(router, ingress, delivered, rejected) >= 2 and ingress == delivered,
                            'incorrect trial LAN denial counts')
                elif name == 'ARM_TRIAL_LAN_RETURN':
                    match = re.fullmatch(rf'{name} router={count} lan={count} rejected=0', evidence)
                    require(match and all(int(n) >= 2 for n in match.groups()),
                            'invalid trial LAN return evidence')
                else:
                    require(evidence == f'{name} status=1 error=trial_connectivity_unverified '
                            'before_verified=true trial_verified=false return_verified=true install_authorized=false',
                            'invalid trial LAN result evidence')
                self.events.append(name)
                print(evidence, flush=True)
            elif marker and marker[1] == 'ARM_TRIAL_RUNTIME_IDLE':
                require(self.fail_vpn_exit and self.result_at is None and
                        re.fullmatch(r'ARM_TRIAL_RUNTIME_IDLE (?:core=0 ready=0|core=1 ready=[01])', evidence),
                        'invalid stopped trial runtime evidence')
                self.events.append(marker[1])
                print(evidence, flush=True)
            elif marker and marker[1].startswith('ARM_VPN_EXIT_'):
                name = marker[1]
                require(self.fail_vpn_exit and name in VPN_EXIT_EVENTS and self.result_at is None,
                        'unexpected VPN exit evidence')
                count = r'([0-9]{1,5})'
                match = re.fullmatch(rf'{name} ingress={count} intercepted={count} exit={count} '
                                     rf'origin={count} wan={count} managed=0 forwarded=0', evidence)
                require(match, 'malformed VPN exit evidence')
                ingress, intercepted, attempt, origin, wan = map(int, match.groups())
                require(ingress == intercepted and ingress >= 1 and attempt >= 1 and
                        ((origin == wan == 0) if name == 'ARM_VPN_EXIT_DENIED' else 1 <= wan <= origin),
                        'incorrect VPN exit path counts')
                self.events.append(name)
                print(evidence, flush=True)
            elif marker and marker[1] in PRIOR_EVENTS[1:]:
                require(self.prior and self.result_at is None and evidence == marker[1], 'invalid sequence marker')
                self.events.append(marker[1])
                print(evidence, flush=True)
            elif marker and marker[1] == 'ARM_TRIAL_VERIFIED':
                match = re.fullmatch(r'ARM_TRIAL_VERIFIED router=(\d{1,5}) forwarded=(\d{1,5}) '
                                     r'delivered=(\d{1,5}) direct=(\d{1,5}) rejected=0',
                                     evidence if self.keep_cli else line)
                first_trial = self.prior and 'ARM_NEXT_PREPARED' not in self.events
                limits = (4, 2, 2, 2) if self.keep_cli and not first_trial else (6, 4, 2, 2)
                require(match and all(int(n) >= low for n, low in zip(match.groups(), limits)),
                        'incorrect trial path counts')
                self.events.append(marker[1])
                print(line, flush=True)
            elif marker and marker[1] in ('ARM_CONFIRM_BLOCKED', 'ARM_CONFIRM_VERIFIED', 'ARM_TRIAL_BLOCKED'):
                match = re.fullmatch(r'(ARM_CONFIRM_BLOCKED|ARM_TRIAL_BLOCKED|ARM_CONFIRM_VERIFIED) router=(\d{1,5}) '
                                     r'lan=(\d{1,5}) rejected=(\d{1,5})', line)
                require(match, 'malformed confirmation evidence')
                name, router, lan, rejected = match.groups()
                require(int(router) >= 2 and ((int(lan) == 0 and int(rejected) >= 3) if name.endswith('_BLOCKED')
                                              else (int(lan) >= 2 and int(rejected) == 0)),
                        'incorrect confirmation path counts')
                self.events.append(name)
                print(line, flush=True)
            elif line.startswith('ARM_WAN_') and '_OK' in line:
                match = re.fullmatch(r'(ARM_WAN_([A-Z]+)_(ROUTER|LAN)_OK) dns=([23]|true) https=(true|false) syn=(\d{1,5})', line)
                require(match, 'malformed WAN evidence')
                name, phase, role, dns, https, syn = match.groups()
                blocked = phase == 'BLOCKED' and role == 'LAN'
                require((dns == 'true') == (role == 'LAN') and (https == 'false') == blocked
                        and int(syn) >= (3 if blocked else 2), f'invalid WAN evidence: {name}')
                self.events.append(name)
                print(line, flush=True)
            elif re.match(r'^(?:/mnt/(?:setup|clean|check-installer|check-lan|check-recovered|internet)\.sh:|ARM clean |mount: |chroot: |WellBoard: |WellBoard 1\.0\.5-r131: |RTNETLINK answers:|uci: |sleep: |cmp: |jq: |curl: |ERROR: |Command failed: |Failed to |Error: |ARM_SWAP_ERROR=|ARM WAN |WB_(?:LAN|NAMESPACE) dns=|--- FAIL: TestManual(?:LAN|Namespace)Probe|\s*manual_connectivity_test.go:\d+: )', line):
                print(re.sub(r'[a-f0-9]{32,}', '[id]', line[:170]), flush=True)
            elif stage:
                print(f'guest stage={stage[1]} {stage[2]}={stage[3]}', flush=True)
            elif re.match(r'^\s*(?:ARM recovered mode=|ARM LAN stage=|journal (?:active|checking|restored|starting|resuming|stopping)\.json|--- FAIL: TestARM|(?:arm_swap_(?:guest|probes)_test|manual-arm-swap-(?:test|probes))\.go:\d+: |collision (?:usr|www|etc)/|backup failed|(?:invalid|backup|network|apk)_[a-z_]+$)', line):
                if marker:
                    self.events.append(marker[1])
                print(re.sub(r'[a-f0-9]{32,}', '[id]', line[:220]), flush=True)
            elif marker:
                if marker[1] != 'ARM_SWAP_RESULT':
                    self.events.append(marker[1])
                print(marker[1], flush=True)

    def flush(self):
        sys.stdout.flush()


BRIDGE_LABEL = 'wellboard.arm.trial'
BRIDGE_ICC = 'com.docker.network.bridge.enable_icc'


def guest_subnet():
    ids = sp.check_output(['docker', 'network', 'ls', '-q', '--no-trunc'], text=True, timeout=10).split()
    require(ids and all(re.fullmatch('[a-f0-9]{64}', ident) for ident in ids), 'invalid network inventory')
    configs = sp.check_output(['docker', 'network', 'inspect', '--format', '{{json .IPAM.Config}}', *ids],
                              text=True, timeout=20).splitlines()
    require(len(configs) == len(ids), 'incomplete network inventory')
    used = [ipaddress.ip_network(entry['Subnet'], strict=False) for line in configs
            for entry in (json.loads(line) or []) if entry.get('Subnet') and ':' not in entry['Subnet']]
    routes = json.loads(sp.check_output(['ip', '-j', '-4', 'route', 'show', 'table', 'all'], timeout=10))
    used.extend(ipaddress.ip_network(route['dst'], strict=False) for route in routes
                if route.get('dst') and route['dst'] != 'default')
    for subnet in ipaddress.ip_network('172.31.0.0/16').subnets(new_prefix=29):
        if not any(subnet.overlaps(other) for other in used):
            return str(subnet)
    raise ValueError('no free ARM guest subnet')


@contextmanager
def isolated_bridge_network():
    name = 'wb-arm-swap-net-' + uuid.uuid4().hex[:12]
    subnet = guest_subnet()
    label = BRIDGE_LABEL + '=' + name

    def owned_networks():
        return sp.check_output(['docker', 'network', 'ls', '-q', '--no-trunc', '--filter', 'label=' + label],
                               text=True, timeout=10).split()

    def inspect(ident):
        require(re.fullmatch('[a-f0-9]{64}', ident), 'invalid ARM network ID')
        net, = json.loads(sp.check_output(['docker', 'network', 'inspect', ident], timeout=10))
        require(net['Id'] == ident and net['Name'] == name and (net.get('Labels') or {}).get(BRIDGE_LABEL) == name
                and net['Driver'] == 'bridge' and net['Scope'] == 'local' and net['Containers'] == {},
                'ARM bridge identity or membership changed')
        return net

    require(not owned_networks(), 'ARM bridge label already in use')
    ident = None
    try:
        ident = sp.check_output(['docker', 'network', 'create', '--driver', 'bridge', '--ipv6=false',
                                 '--subnet', subnet, '--label', label, '--opt', BRIDGE_ICC + '=false', name],
                                text=True, timeout=45).strip()
        net = inspect(ident)
        require(net['Internal'] is False and net['EnableIPv6'] is False and net['Options'].get(BRIDGE_ICC) == 'false'
                and [item['Subnet'] for item in net['IPAM']['Config']] == [subnet]
                and (Path('/sys/class/net/br-' + ident[:12]) / 'bridge').is_dir(), 'ARM bridge unavailable')
        print('QA bridge ready:', ident[:12], flush=True)
        yield ident
    finally:
        if ident is None:
            # Docker can create the bridge before a timeout interrupts its reply.
            found = owned_networks()
            require(len(found) <= 1, 'ambiguous ARM network creation')
            ident = found[0] if found else None
        if ident is not None:
            inspect(ident)
            sp.run(['docker', 'network', 'rm', ident], stdout=sp.DEVNULL, check=True, timeout=25)
            require(not owned_networks() and not Path('/sys/class/net/br-' + ident[:12]).exists(),
                    'ARM bridge cleanup incomplete')
            print('QA bridge removed:', ident[:12], flush=True)


def run_guest(runtime, root, image, kill_active, internet_preflight=False, internet=False,
              installer_preflight=False, clean=False, confirm=False, watch_process=False, trial_cli=False,
              *, fail_active_lan=False, keep_cli=False, return_installed=False, fail_vpn_exit=False, sequence=False,
              isolated_bridge=False, delay_return_lan=False):
    require(not delay_return_lan or (internet and trial_cli and fail_active_lan and confirm and not any((
                kill_active, watch_process, internet_preflight, installer_preflight, clean, keep_cli,
                return_installed, fail_vpn_exit, sequence))), 'delayed return requires the active LAN failure trial')
    require(not isolated_bridge or internet_preflight or internet, 'isolated bridge requires WAN mode')
    require(not sequence or return_installed, 'sequence requires an installed return')
    require(not fail_vpn_exit or (watch_process and confirm and not any((internet, internet_preflight,
                installer_preflight, clean, trial_cli, kill_active, fail_active_lan, keep_cli, return_installed))),
            'VPN exit failure requires the isolated offline combined swap with a pinned external watcher')
    require(not return_installed or (keep_cli and internet and trial_cli and confirm),
            'installed return requires keep CLI, internet, trial CLI and confirmation')
    require(not keep_cli or (internet and trial_cli and confirm and not any((
                kill_active, fail_active_lan, watch_process, internet_preflight, installer_preflight, clean))),
            'keep CLI requires an online trial CLI with confirmation and no other guest mode')
    require(not fail_active_lan or (internet and trial_cli and confirm and not any((
                kill_active, watch_process, internet_preflight, installer_preflight, clean))),
            'active LAN failure requires an online trial CLI with confirmation and no other guest mode')
    require(not trial_cli or (confirm and not watch_process), 'trial CLI requires its own watcher and confirmation')
    require(not watch_process or (confirm and not kill_active), 'watch process requires a surviving parent and confirmation')
    require(not confirm or internet or fail_vpn_exit, 'confirmation requires an online swap')
    require(sum((internet_preflight, internet, installer_preflight, clean)) <= 1 and
            not (kill_active and (internet_preflight or installer_preflight or clean)), 'incompatible guest modes')
    name = 'wb-arm-swap-' + uuid.uuid4().hex[:12]
    network, nic = 'none', ['-nic', 'none']
    if internet_preflight or internet:
        network = 'bridge'
        nic = ['-netdev', 'user,id=qa,net=198.51.100.0/24,host=198.51.100.1,dns=198.51.100.3,ipv6=off',
               '-device', 'virtio-net-device,netdev=qa,mac=52:54:00:13:10:01']
    args = ['run', '--name', name, '--rm', '-i', '--pull=never', '--network', network, '--read-only',
            '--cap-drop=ALL', '--security-opt=no-new-privileges', '--user', '65534:65534', '--cpus=2',
            '--memory=3g', '--pids-limit', '96', '--tmpfs', '/tmp:rw,noexec,nosuid,size=32m',
            '--tmpfs', '/var/tmp:rw,noexec,nosuid,nodev,size=768m,mode=0700,uid=65534,gid=65534',
            '-v', f'{runtime}:/vm:ro', '-v', f'{root}:/root.img:ro', '-v', f'{image}:/data.img:ro',
            '-e', 'LD_LIBRARY_PATH=/vm', QEMU_IMAGE, '/vm/qemu', '-name', name,
            '-machine', 'virt,accel=tcg,gic-version=3', '-cpu', 'cortex-a53', '-smp', '2', '-m', '1536',
            *nic, '-nodefaults', '-display', 'none', '-sandbox',
            'on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny',
            '-serial', 'stdio', '-monitor', 'none', '-no-reboot', '-kernel', '/vm/kernel', '-append',
            'console=ttyAMA0 root=/dev/vdb rootfstype=ext4 rw rootwait panic=2',
            '-drive', 'file=/root.img,format=raw,if=none,id=os,snapshot=on', '-device', 'virtio-blk-device,drive=os',
            '-drive', 'file=/data.img,format=raw,if=none,id=kit,readonly=on', '-device', 'virtio-blk-device,drive=kit']
    if keep_cli:
        args.remove('-no-reboot')
    if clean:
        args[args.index('-drive'):args.index('-drive')] = [
            '-drive', 'file=/vm/rootfs,format=raw,if=none,id=bpi,readonly=on',
            '-device', 'virtio-blk-device,drive=bpi']
    trial_kill = trial_cli and kill_active
    log = StageLog(trial_kill, fail_active_lan=fail_active_lan, keep_cli=keep_cli,
                   return_installed=return_installed, fail_vpn_exit=fail_vpn_exit, delay_return_lan=delay_return_lan)
    expected = expected_events(kill_active, internet_preflight, internet, installer_preflight, clean, confirm,
                               watch_process, trial_cli, fail_active_lan=fail_active_lan, keep_cli=keep_cli,
                               return_installed=return_installed, fail_vpn_exit=fail_vpn_exit,
                               delay_return_lan=delay_return_lan)
    if sequence:
        pos = expected.index('ARM_TRIAL_VERIFIED')
        expected = expected[:pos] + PRIOR_EVENTS + expected[pos:]
        log.prior = True
    with isolated_bridge_network() if isolated_bridge else nullcontext(network) as selected:
        args[args.index('--network') + 1] = selected
        run_console(name, args, log, expected, internet_preflight or installer_preflight or clean, sequence)


def run_console(name, args, log, expected, short, sequence):
    keep_cli, return_installed = log.keep_cli, log.return_installed
    guest = pexpect.spawn('docker', args, encoding='utf-8', codec_errors='replace', timeout=90)
    guest.logfile_read = log
    try:
        def enter_console():
            guest.expect('Please press Enter')
            guest.sendline('')
            guest.expect(r'root@(?:OpenWrt|\(none\)):[^#]*#')

        enter_console()
        mount = 'mount -t ext4 -o ro,noload,nodev,nosuid,exec /dev/vda /mnt'
        guest.sendline(f'sleep 8; {mount} && sh /mnt/setup.sh; echo ARM_SWAP_RESULT:$?')
        guest.expect(r'(?m)^ARM_SWAP_RESULT:(\d+)\r*\n', timeout=420 if short else (4800 if sequence else 2850))
        code = guest.match.group(1)
        if keep_cli:
            through_boot = expected[:-len(RETURN_INSTALLED_EVENTS)] if return_installed else expected
            first_phase = through_boot[:-len(KEEP_BOOT_EVENTS)]
            require(code == '0' and log.events == first_phase and log.result_at == len(first_phase)
                    and log.boot_result_at is None, f'invalid keep install evidence; rc={code}, markers: {log.events}')
            guest.sendline('cd /; sync; reboot')
            enter_console()
            require(log.events == first_phase and log.boot_result_at is None, 'boot evidence before verify-boot')
            guest.sendline(f'{mount} && sh /mnt/setup.sh verify-boot; echo ARM_BOOT_RESULT:$?')
            guest.expect(r'(?m)^ARM_BOOT_RESULT:([0-9]+)\r*\n', timeout=400)
            boot_code = guest.match.group(1)
            if return_installed:
                require(boot_code == '0' and log.events == through_boot and log.boot_result_at == len(through_boot)
                        and log.return_result_at is None,
                        f'invalid boot evidence before return; rc={boot_code}, markers: {log.events}')
                guest.sendline('sh /mnt/setup.sh return-installed; echo ARM_RETURN_RESULT:$?')
                guest.expect(r'(?m)^ARM_RETURN_RESULT:([0-9]+)\r*\n', timeout=1200)
                return_code = guest.match.group(1)
        guest.sendline('cd /; sync; poweroff')
        guest.expect(pexpect.EOF, timeout=25)
        if keep_cli:
            require(boot_code == '0' and log.boot_result_at == len(through_boot),
                    f'invalid boot result; rc={boot_code}, markers: {log.events}')
        if return_installed:
            require(return_code == '0' and log.return_result_at == len(expected),
                    f'invalid return result; rc={return_code}, markers: {log.events}')
        require(not (log.trial_kill or log.fail_active_lan or log.fail_vpn_exit) or log.result_at == len(expected),
                'guest result before complete trial evidence')
        require(code == '0' and log.events == expected,
                f'guest rc={code}, missing markers: {sorted(set(expected) - set(log.events))}, sequence: {log.events}')
    except (pexpect.TIMEOUT, pexpect.EOF) as err:
        raise ValueError(f'guest console {type(err).__name__}; markers: {log.events}') from None
    finally:
        try:
            live = sp.check_output(['docker', 'ps', '-a', '--format', '{{.Names}}'], text=True, timeout=15)
            if name in live.splitlines():
                sp.run(['docker', 'rm', '-f', name], check=True, timeout=20, stdout=sp.DEVNULL)
        finally:
            guest.close(force=True)


def guest_images(rootfs, kit):
    scratch = kit.parent
    root_image = scratch/'root.img'
    copy_pinned(rootfs, root_image, ROOT_SHA)
    with root_image.open('r+b') as out:
        out.truncate(768 << 20)
    require(sp.run(['e2fsck', '-fp', root_image]).returncode in (0, 1), 'rootfs repair failed')
    sp.run(['e2fsck', '-fn', root_image], check=True)
    sp.run(['resize2fs', root_image], check=True)
    image = scratch/'kit.img'
    sp.run(['mke2fs', '-q', '-t', 'ext4', '-d', kit, image, '320M'], check=True)
    image.chmod(0o644)
    return root_image, image


def clean_install(root, work, runtime, rootfs):
    release, _, dist, testkit = release_inputs(work)
    verify(runtime/'rootfs', BPI_ROOT_SHA)
    feeds = work/'dep189/kit'
    userspace = feeds/'packages/aarch64_cortex-a53'
    target = feeds/'targets/mediatek/filogic'
    repos = {'armsr': work/'arm191/kit', 'filogic': target/'kmods'/BPI_KMOD_ABI,
             'target': target/'packages', 'base': userspace/'base', 'packages': userspace/'packages'}
    with tempfile.TemporaryDirectory(prefix='wb-arm-clean-', dir=work) as tmp:
        kit = Path(tmp)/'guest'
        for name, sha in dist.items():
            copy_pinned(release/'dist'/name, kit/'release'/name, sha)
        copy_pinned(release/'dist/SHA256SUMS', kit/'release/SHA256SUMS', DIST_SHA)
        copy_pinned(release/'testkit/installed.sha', kit/'installed.sha', testkit['installed.sha'])
        (kit/'release').chmod(0o700)
        for repo, sha in CLEAN_INDEX.items():
            copy_pinned(repos[repo]/'packages.adb', kit/repo/'packages.adb', sha)
        for name, sha in DEPS.items():
            if name in BPI_KMOD:
                copy_pinned(repos['armsr']/name, kit/'armsr'/name, sha)
                copy_pinned(repos['filogic']/name, kit/'filogic'/name, BPI_KMOD[name])
            else:
                matches = [repo for repo in ('base', 'packages') if (repos[repo]/name).is_file()]
                require(len(matches) == 1, f'expected one OpenWrt feed for {name}')
                repo = matches[0]
                copy_pinned(repos[repo]/name, kit/repo/name, sha)
        for src, dst in [('manual-arm-clean.sh.in', 'setup.sh'), ('manual-arm-clean-root.sh.in', 'clean.sh')]:
            shutil.copyfile(regular(root/'openwrt/tests'/src), kit/dst)
            sp.run(['sh', '-n', kit/dst], check=True)
        (kit/'wb-arm-clean').touch()
        root_image, image = guest_images(rootfs, kit)
        print('Starting offline ARM clean install with BPI-R4 userspace and armsr kernel', flush=True)
        run_guest(runtime, root_image, image, False, clean=True)


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument('work', type=Path)
    active = ap.add_mutually_exclusive_group()
    active.add_argument('--kill-active', action='store_true')
    active.add_argument('--fail-active-lan', action='store_true',
                        help='Check that active LAN HTTPS failure is reported after a verified trial rollback')
    active.add_argument('--fail-vpn-exit', action='store_true',
                        help='Offline: stop and restart the isolated VPN exit during the combined swap')
    active.add_argument('--keep-cli', action='store_true',
                        help='Check permanent CLI installation and services after guest reboot')
    ap.add_argument('--return-installed', action='store_true',
                    help='After verifying the reboot in keep mode, return to Nikki in the same guest')
    ap.add_argument('--delay-return-lan', action='store_true',
                    help='With --fail-active-lan, delay LAN recovery until the same controller retries both paths')
    mode = ap.add_mutually_exclusive_group()
    mode.add_argument('--internet-preflight-only', action='store_true',
                      help='Give the disposable guest user-mode WAN for DNS and verified HTTPS; stop before APK swap')
    mode.add_argument('--internet', action='store_true',
                      help='Check router and isolated LAN HTTPS before, during and after the swap using user-mode WAN')
    mode.add_argument('--installer-preflight-only', action='store_true',
                      help='Offline: check the shipped installer and manual recovery tools with live legacy services')
    mode.add_argument('--clean-install', action='store_true',
                      help='Offline: check, install and remove the shipped APKs in clean BPI-R4 userspace')
    watcher = ap.add_mutually_exclusive_group()
    watcher.add_argument('--watch-source-sha', help='Overlay only the single legacy watcher source')
    watcher.add_argument('--watch-process-sha', help='Pin the parent source set and run the external confirmation helper as watcher')
    watcher.add_argument('--trial-cli', action='store_true',
                         help='Use the pinned recovery CLI for backup, trial, rollback and confirmation, without combined')
    ap.add_argument('--confirm-helper', type=Path, help='Release-bound ARM64 recovery profile for the watcher or return checks')
    ap.add_argument('--confirm-sha', help='Expected SHA256 of the confirmation helper')
    ap.add_argument('--trial-then-keep', action='store_true', help='Verify temporary return and a new backup on the same guest before installation')
    ap.add_argument('--isolated-bridge', action='store_true',
                    help='Create and remove a private Docker bridge for this WAN guest')
    opts = ap.parse_args()
    if opts.isolated_bridge and not (opts.internet or opts.internet_preflight_only):
        ap.error('--isolated-bridge requires --internet or --internet-preflight-only')
    if opts.trial_then_keep and not opts.return_installed:
        ap.error('--trial-then-keep requires --return-installed')
    confirm = opts.confirm_helper is not None or opts.confirm_sha is not None
    if confirm and not ((opts.internet or opts.fail_vpn_exit) and opts.confirm_helper and opts.confirm_helper.is_absolute()
                        and re.fullmatch('[a-f0-9]{64}', opts.confirm_sha or '')):
        ap.error('use --internet or --fail-vpn-exit, an absolute --confirm-helper and --confirm-sha')
    if opts.fail_vpn_exit and (not opts.watch_process_sha or not confirm or any((
            opts.internet, opts.internet_preflight_only, opts.installer_preflight_only, opts.clean_install,
            opts.trial_cli, opts.return_installed, opts.watch_source_sha is not None))):
        ap.error('--fail-vpn-exit requires the offline combined swap, --watch-process-sha and a pinned helper')
    if opts.delay_return_lan and not opts.fail_active_lan:
        ap.error('--delay-return-lan requires --fail-active-lan')
    if opts.fail_active_lan and not (opts.internet and opts.trial_cli and confirm):
        ap.error('--fail-active-lan requires --internet, --trial-cli, --confirm-helper and --confirm-sha')
    if opts.keep_cli and not (opts.internet and opts.trial_cli and confirm):
        ap.error('--keep-cli requires --internet, --trial-cli, --confirm-helper and --confirm-sha')
    if opts.return_installed and not (opts.keep_cli and opts.internet and opts.trial_cli and confirm):
        ap.error('--return-installed requires --keep-cli, --internet, --trial-cli, --confirm-helper and --confirm-sha')
    if opts.trial_cli and not confirm:
        ap.error('trial CLI requires --internet, --confirm-helper and --confirm-sha')
    watch_process = opts.watch_process_sha is not None
    if watch_process and (not confirm or opts.kill_active or not re.fullmatch('[a-f0-9]{64}', opts.watch_process_sha)):
        ap.error('watch process requires a source digest, confirmation helper and surviving parent')
    if (opts.internet_preflight_only or opts.installer_preflight_only or opts.clean_install) and opts.kill_active:
        ap.error('this mode does not start a controller')
    if (opts.installer_preflight_only or opts.clean_install) and opts.watch_source_sha is not None:
        ap.error('installer checks use only the shipped tools and frozen source')
    root = Path.cwd()
    require(Path(__file__).resolve().parent == root/'openwrt/tests', 'run from repository root')
    work = opts.work
    require(work.is_dir() and work.resolve() == work and not work.is_relative_to(root),
            'work must be a canonical absolute directory outside the repository')
    runtime = work/'arm188/runtime'
    verify(runtime/'qemu', QEMU_SHA)
    verify(runtime/'kernel', KERNEL_SHA)
    require(all(not p.is_symlink() for p in runtime.iterdir()), 'symlink in ARM runtime')
    rootfs = verify(work/'arm191/root.img', ROOT_SHA)
    if opts.clean_install:
        return clean_install(root, work, runtime, rootfs)
    index = read_index(sys.stdin.buffer)
    release, sources, dist, testkit = release_inputs(work)
    for fixture in (*FIXTURES, *GO_FIXTURES):
        regular(root/'openwrt/tests'/fixture)
    with tempfile.TemporaryDirectory(prefix='wb-arm-swap-', dir=work) as tmp:
        scratch = Path(tmp)
        source, staged_dist, kit = (scratch/name for name in ('src', 'dist', 'guest'))
        kit.mkdir()
        for name, sha in sources.items():
            copy_pinned(release/'src'/name, source/name, sha)
        if watch_process:
            stage_watch_process(root, source, opts.watch_process_sha)
            (kit/'watch-process').touch()
            print('QA watcher process sources SHA256:', opts.watch_process_sha, flush=True)
        if opts.watch_source_sha is not None:
            name = 'internal/profilecmd/manual_watch.go'
            require(re.fullmatch(r'[0-9a-f]{64}', opts.watch_source_sha), 'invalid watcher SHA256')
            require(name in sources, 'watcher missing from release')
            copy_pinned(root/name, source/name, opts.watch_source_sha)
            print('QA watcher overlay SHA256:', opts.watch_source_sha, flush=True)
        for name, sha in dist.items():
            copy_pinned(release/'dist'/name, staged_dist/name, sha)
        for name in APK_NAMES:
            copy_pinned(staged_dist/name, kit/'new'/name, dist[name])
        copy_pinned(release/'testkit/installed.sha', kit/'installed.sha', testkit['installed.sha'])
        copy_pinned(release/'recovery/profile', kit/'profile', RECOVERY_SHA)
        (kit/'profile').chmod(0o700)
        if confirm:
            stage_confirmation(opts.confirm_helper, opts.confirm_sha, kit/'confirm-profile', dist,
                               keep_cli=opts.keep_cli, return_installed=opts.return_installed)
            if opts.return_installed:
                (kit/'return-installed').touch()
            if opts.trial_then_keep:
                (kit/'trial-then-keep').touch()
            if opts.keep_cli:
                (kit/'keep-cli').touch()
            if opts.trial_cli:
                require(b'migrate-manual-trial' in (kit/'confirm-profile').read_bytes(), 'trial CLI missing')
                (kit/'trial-cli').touch()
            print('QA confirmation helper SHA256:', opts.confirm_sha, flush=True)
        for name, sha in NIKKI.items():
            copy_pinned(work/'nikki1262'/name, kit/'kit'/name, sha)
        (kit/'kit/packages.adb').write_bytes(index)
        deps = work/'dep189/kit/packages/aarch64_cortex-a53'
        packages = {p.name: p for p in deps.glob('*/*.apk')}
        require(len(packages) == 8, 'unexpected ARM userspace dependency inventory')
        for name, sha in DEPS.items():
            inp = work/'arm191/kit'/name if name.startswith('kmod-') else packages[name]
            copy_pinned(inp, kit/'deps'/name, sha)
        veth = 'kmod-veth-6.12.112-r1.apk'
        copy_pinned(work/veth, kit/'deps'/veth, VETH_SHA)
        copy_pinned(kit/'deps'/FLOCK, kit/'new'/FLOCK, DEPS[FLOCK])
        fixtures = FIXTURES.copy()
        if opts.installer_preflight_only:
            for name, sha in dist.items():
                copy_pinned(staged_dist/name, kit/'release'/name, sha)
            copy_pinned(release/'dist/SHA256SUMS', kit/'release/SHA256SUMS', DIST_SHA)
            (kit/'release').chmod(0o700)
            (kit/'installer-preflight-only').touch()
            fixtures['manual-arm-installer.sh.in'] = 'check-installer.sh'
        if opts.internet_preflight_only or opts.internet:
            fixtures['manual-arm-internet.sh.in'] = 'internet.sh'
            (kit/'wb-arm-internet').touch()
            (kit/('internet-preflight-only' if opts.internet_preflight_only else 'internet-swap')).touch()
        for name, target in fixtures.items():
            dest = kit/target
            shutil.copyfile(regular(root/'openwrt/tests'/name), dest)
            dest.chmod(0o755)
            sp.run(['sh', '-n', dest], check=True)
        for marker in ('wb-arm130', 'wb-arm-swap') + (('kill-active',) if opts.kill_active else ()):
            (kit/marker).touch()
        if opts.fail_active_lan:
            (kit/'fail-active-lan').touch()
        if opts.delay_return_lan:
            (kit/'delay-return-lan').touch()
        if opts.fail_vpn_exit:
            (kit/'fail-vpn-exit').touch()
        print('Preparing pinned ARM64 test binaries', flush=True)
        build(root, scratch, source, staged_dist, kit, opts.installer_preflight_only)
        for directory in (kit/'kit', kit/'new'):
            directory.chmod(0o700)
        if not opts.installer_preflight_only and not opts.trial_cli:
            (kit/'combined').chmod(0o700)
        root_image, image = guest_images(rootfs, kit)
        if opts.return_installed:
            label = 'WAN permanent CLI install + reboot + return'
        elif opts.keep_cli:
            label = 'WAN permanent CLI install + reboot'
        elif opts.fail_active_lan:
            label = 'WAN recovery CLI trial (active LAN failure)'
        elif opts.fail_vpn_exit:
            label = 'offline swap (synthetic VPN exit failure and recovery)'
        elif opts.trial_cli:
            label = 'WAN recovery CLI trial (kill active)' if opts.kill_active else 'WAN recovery CLI trial'
        elif opts.installer_preflight_only:
            label = 'offline installer preflight'
        elif opts.internet_preflight_only:
            label = 'WAN preflight'
        else:
            label = 'WAN swap' if opts.internet else 'offline swap'
        print(f'Starting ARM {label} guest', flush=True)
        run_guest(runtime, root_image, image, opts.kill_active, opts.internet_preflight_only, opts.internet,
                  opts.installer_preflight_only, confirm=confirm, watch_process=watch_process, trial_cli=opts.trial_cli,
                  fail_active_lan=opts.fail_active_lan, keep_cli=opts.keep_cli, return_installed=opts.return_installed,
                  fail_vpn_exit=opts.fail_vpn_exit, sequence=opts.trial_then_keep, isolated_bridge=opts.isolated_bridge,
                  delay_return_lan=opts.delay_return_lan)


if __name__ == '__main__':
    sys.dont_write_bytecode = True
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(143))
    try:
        main()
    except (ValueError, KeyError, OSError, sp.SubprocessError) as err:
        raise SystemExit(f'ARM swap: {err}') from None
