"""Build the BPI-R4 recovery program after the three APKs, never inside them."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
ARCH = 'aarch64_cortex-a53'
PACKAGES = ('luci-app-wellboard', 'wellboard', 'wellboard-core')
IMAGE = 'node@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54'
INSTALL = r"""
set -eu
cd /tmp
mkdir root
cp /in/*.apk .
sha256sum ./*.apk
apk mkpkg -I name:test-only-platform -I version:1.0-r0 -I arch:aarch64_cortex-a53 -I 'provides:ca-bundle curl rpcd jq flock ip-full nftables-json kmod-nft-tproxy kmod-nft-socket kmod-inet-diag firewall4 kmod-nft-nat uhttpd-mod-ubus ucode ucode-mod-uci luci-base' -o platform.apk
apk add --root /tmp/root --root-tmpfs=no --arch aarch64_cortex-a53 --no-network --repositories-file /dev/null --allow-untrusted --initdb --usermode --no-scripts --no-commit-hooks /tmp/*.apk >/dev/null
cmp root/etc/config/wellboard /factory
cmp root/usr/share/nftables.d/chain-pre/input/95-wellboard.nft /input.nft
test "$(readlink root/usr/bin/wellboard)" = ../libexec/wellboard/profile
cat root/lib/apk/db/installed
"""


def require(value, reason):
    if not value:
        raise ValueError(reason)


def digest(path):
    require(not path.is_symlink() and path.is_file() and 0 < path.stat().st_size <= 128 << 20,
            'invalid build input: ' + path.name)
    with path.open('rb') as stream:
        return hashlib.file_digest(stream, 'sha256').hexdigest()


def staged_paths():
    paths = {}
    with tempfile.TemporaryDirectory() as work:
        for name in PACKAGES:
            stage = Path(work) / name
            # Only the paths are used here; both binaries are the same in a single-manager build.
            subprocess.run([ROOT / 'scripts/stage-openwrt.sh', name, stage,
                            ROOT / 'VERSION', ROOT / 'VERSION'], check=True, stdout=subprocess.DEVNULL)
            for path in stage.rglob('*'):
                if path.is_file() or path.is_symlink():
                    rel = path.relative_to(stage).as_posix()
                    require(rel not in paths, 'overlapping packages')
                    paths[rel] = name
    return paths


def records(db, version):
    result = {}
    paths = {}
    for raw in db.rstrip(b'\n').split(b'\n\n'):
        fields = {}
        for line in raw.split(b'\n'):
            if line[:2] in (b'C:', b'P:', b'V:', b'A:'):
                key = chr(line[0])
                require(key not in fields, 'duplicate APK field')
                fields[key] = line[2:].decode('ascii')
        name = fields['P']
        if name == 'test-only-platform':
            continue
        require(name in PACKAGES and name not in result and fields['A'] == ARCH
                and fields['V'] == version, 'unexpected APK identity')
        require(re.fullmatch(r'Q1[A-Za-z0-9+/]{27}=', fields['C']), 'invalid APK identifier')
        folder = None
        for line in raw.split(b'\n'):
            if line.startswith(b'F:'):
                folder = line[2:].decode('utf-8')
            if line.startswith(b'R:'):
                require(folder, 'missing APK folder')
                path = folder + '/' + line[2:].decode('utf-8')
                require(path not in paths, 'duplicate APK file')
                paths[path] = name
        result[name] = (fields['C'], hashlib.sha256(raw + b'\n').hexdigest())
    require(set(result) == set(PACKAGES), 'incomplete installed database')
    require(paths == staged_paths(), 'APK file list differs from staging')
    return result, paths


def verify_inputs(directory, version):
    installer = directory / f'install-wellboard-{version}-{ARCH}.sh'
    require(installer.is_file() and not installer.is_symlink(), 'missing bundled installer')
    files = {name: directory / f'{name}-{version}-{ARCH}.apk' for name in PACKAGES}
    sums = {name: digest(file) for name, file in files.items()}
    expected = sorted(f'{sums[name]}  ./{file.name}' for name, file in files.items())
    lines = installer.read_text().splitlines()
    begin = next(i for i, line in enumerate(lines) if "sha256sum -c - <<'SUMS'" in line)
    require(sorted(lines[begin + 1:lines.index('SUMS')]) == expected, 'installer checksums differ')
    first = lines.index("check_firewall() {")
    require(lines[first+1].startswith("    nft -c -f - <<'WB_NFT_CHECK' || fail "), 'missing nft check')
    probe = lines[first+2:lines.index('WB_NFT_CHECK')]
    rules = (ROOT / 'openwrt/files/usr/share/nftables.d/chain-pre/input/95-wellboard.nft').read_text()
    expected_probe = ['add rule inet fw4 input ' + line for line in rules.splitlines()
                      if line and not line.startswith('#')]
    expected_probe += [f'add rule inet fw4 prerouting meta l4proto {proto} tproxy to :12345'
                       for proto in ('tcp', 'udp')]
    require(probe == expected_probe and len(probe) == 4, 'installer nft probe differs from staging')
    return files, sums, expected, '\n'.join(probe) + '\n'


def pins(directory, version):
    files, sums, expected, probe = verify_inputs(directory, version)
    cmd = ['docker', 'run', '--rm', '--network', 'none', '--read-only', '--cap-drop=ALL',
           '--security-opt=no-new-privileges', '--user', '65534:65534', '--tmpfs',
           '/tmp:rw,noexec,nosuid,size=160m', '-v', f'{ROOT}/openwrt/files/etc/config/wellboard:/factory:ro',
           '-v', f'{ROOT}/openwrt/files/usr/share/nftables.d/chain-pre/input/95-wellboard.nft:/input.nft:ro']
    for path in files.values():
        cmd += ['-v', f'{path}:/in/{path.name}:ro']
    raw = subprocess.check_output(cmd + [IMAGE, 'sh', '-c', INSTALL])
    *checksums, db = raw.split(b'\n', 3)
    require(sorted(line.decode('ascii') for line in checksums) == expected, 'APK changed during inspection')
    found, paths = records(db, version)
    source = ['package migration', '', 'const CandidateProbe104 = ' + json.dumps(probe), '',
              'var candidatePackages104 = []package104{']
    for name in PACKAGES:
        source.append(f'\t{{"{name}", "{version}", bpiArch104, "{found[name][0]}", "{sums[name]}"}},')
    source += ['}', '', 'var candidateRecords104 = map[string]string{']
    source += [f'\t"{name}": "{found[name][1]}",' for name in PACKAGES]
    source += ['}', '', 'var candidatePaths104 = map[string]string{']
    source += [f'\t{json.dumps(path)}: "{name}",' for path, name in sorted(paths.items())]
    return '\n'.join(source + ['}', '']), sums


FLOCK_VERSION = '2.41.5-r1'
FLOCK_SHA = '09baeb293e12f7bbae97a431a5ebf0da623dbc62e1920f19cb5476a20414c474'


def manual_pins(flock):
    require(flock.name == f'flock-{FLOCK_VERSION}.apk' and digest(flock) == FLOCK_SHA,
            'unsupported flock package')
    with tempfile.TemporaryDirectory() as tmp:
        copy = Path(tmp) / 'flock.apk'
        shutil.copyfile(flock, copy)
        copy.chmod(0o644)
        require(digest(copy) == FLOCK_SHA, 'flock changed during inspection')
        cmd = ['docker', 'run', '--rm', '--network', 'none', '--read-only', '--cap-drop=ALL',
               '--security-opt=no-new-privileges', '--user', '65534:65534', '--tmpfs',
               '/tmp:rw,noexec,nosuid,size=20m', '-v', f'{copy}:/flock.apk:ro']
        db = subprocess.check_output(cmd + [IMAGE, 'sh', '-ec', """
cd /tmp
mkdir root
apk mkpkg -I name:test-only-platform -I version:1.0-r0 -I arch:aarch64_cortex-a53 -I 'provides:libc librt' -o platform.apk
apk add --root /tmp/root --root-tmpfs=no --arch aarch64_cortex-a53 --no-network --repositories-file /dev/null --allow-untrusted --initdb --usermode --no-scripts --no-commit-hooks /tmp/platform.apk /flock.apk >/dev/null
cat root/lib/apk/db/installed
"""])
    found = [record for record in db.rstrip(b'\n').split(b'\n\n') if b'P:flock' in record.splitlines()]
    require(len(found) == 1, 'expected a single flock record')
    raw = found[0]
    fields = [line.decode('ascii') for line in raw.splitlines() if line[:2] in (b'C:', b'P:', b'V:', b'A:')]
    require(len(fields) == 4 and fields[1:] == ['P:flock', 'V:' + FLOCK_VERSION, 'A:' + ARCH]
            and re.fullmatch(r'C:Q1[A-Za-z0-9+/]{27}=', fields[0]), 'invalid flock metadata')
    record = hashlib.sha256(raw + b'\n').hexdigest()
    return ('package migration\n\n'
            f'var manualFlockPackage = package104{{"flock", "{FLOCK_VERSION}", bpiArch104, "{fields[0][2:]}", "{FLOCK_SHA}"}}\n'
            f'var manualFlockRecord = "{record}"\n')


def build(directory, version, output, test, flock=None):
    base = (ROOT / 'VERSION').read_text().strip()
    require(base == '1.0.5' and re.fullmatch(r'1\.0\.5-r[1-9][0-9]{0,5}', version), 'unsupported release')
    require(not output.exists() and not output.is_symlink(), 'output already exists')
    source, sums = pins(directory, version)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        work = Path(tmp)
        (work / 'pins.go').write_text(source)
        overlay = {'/app/internal/migration/candidate_pins104.go': '/work/pins.go'}
        if flock is not None:
            (work / 'flock.go').write_text(manual_pins(flock))
            overlay['/app/internal/migration/manual_pins.go'] = '/work/flock.go'
        (work / 'overlay.json').write_text(json.dumps({'Replace': overlay}))
        cmd = ['docker', 'run', '--rm', '--network', 'none', '--cpus=3', '--memory=3g',
               '-v', f'{ROOT}:/app:ro', '-v', f'{ROOT}/.build/gocache:/cache',
               '-v', f'{ROOT}/.build/gopath:/gopath:ro', '-v', f'{work}:/work', '-w', '/app',
               '-e', 'GOCACHE=/cache', '-e', 'GOPATH=/gopath', '-e', 'CGO_ENABLED=0',
               '-e', 'GOOS=linux', '-e', 'GOARCH=' + ('amd64' if test else 'arm64'), 'golang:1.23-alpine']
        flags = ['-mod=readonly', '-trimpath', '-overlay=/work/overlay.json', '-ldflags',
                 f'-s -w -X main.version={version}']
        if test:
            subprocess.run(cmd + ['go', 'test', '-c', '-vet=off', *flags, '-o', '/work/probe',
                                  './internal/migration'], check=True)
            subprocess.run(cmd + ['go', 'build', '-mod=readonly', '-trimpath', '-ldflags',
                                  '-s -w', '-o', '/work/manager', './cmd/wellboard-v0'], check=True)
        if test and flock is not None:
            flags.append('-tags=wb_manual_fixture')
        subprocess.run(cmd + ['go', 'build', *flags, '-o', '/work/profile', './cmd/profile-helper'], check=True)
        with (work / 'profile').open('rb') as stream:
            header = stream.read(20)
        require(header[:6] == b'\x7fELF\x02\x01' and header[18:20] == (b'>\0' if test else b'\xb7\0'),
                'wrong recovery architecture')
        require(verify_inputs(directory, version)[1] == sums, 'APK changed during build')
        if flock is not None:
            require(digest(flock) == FLOCK_SHA, 'flock changed during build')
            helper = (work / 'profile').read_bytes()
            require((b'test-manual-recover' in helper) == test, 'wrong recovery fixture mode')
            require(all(h.encode('ascii') in helper for h in [*sums.values(), FLOCK_SHA]),
                    'missing manual recovery package pin')
            (work / 'flock.go').unlink()
        (work / 'profile').chmod(0o700)
        (work / 'overlay.json').unlink()
        (work / 'pins.go').unlink()
        require(not output.exists() and not output.is_symlink(), 'output already exists')
        work.rename(output)
    print(version, 'test only' if test else ARCH, digest(output / 'profile'), flush=True)


def migration_bundle(directory, version, output, legacy, nikki, engine):
    require(not output.exists() and not output.is_symlink(), 'output already exists')
    require(re.fullmatch(r'1\.0\.5-r[1-9][0-9]{0,5}', version), 'unsupported release')
    sources, sums, _, _ = verify_inputs(directory, version)
    with tempfile.TemporaryDirectory(dir=output.parent) as tmp:
        staging = Path(tmp)
        kit = staging / 'migration'
        kit.mkdir(mode=0o700)
        for name in ('candidate', 'legacy'):
            (kit / name).mkdir(mode=0o700)
        for name, src in sources.items():
            target = kit / 'candidate' / src.name
            shutil.copyfile(src, target)
            target.chmod(0o644)
            require(digest(target) == sums[name], 'changed candidate')
        old = [*legacy.glob('*.apk'), *nikki.glob('*.apk')]
        old = [p for p in old if not p.name.startswith('mihomo-') or p.name.startswith(f'mihomo-{engine}-')]
        require(len(old) == 6 and len({p.name for p in old}) == 6, 'expected six legacy packages')
        for src in old:
            require(re.fullmatch(r'[A-Za-z0-9][A-Za-z0-9.~_+-]*\.apk', src.name), 'invalid package name')
            expected = digest(src)
            target = kit / 'legacy' / src.name
            shutil.copyfile(src, target)
            target.chmod(0o600)
            require(digest(target) == expected, 'changed legacy package')
        subprocess.run([ROOT / 'scripts/bundle-apk.sh', version, ARCH, kit / 'candidate'], check=True)
        build(kit / 'candidate', version, staging / 'helper', False)
        (kit / 'candidate' / f'install-wellboard-{version}-{ARCH}.sh').unlink()
        (staging / 'helper/profile').rename(kit / 'profile')
        helper = (kit / 'profile').read_bytes()
        for path in kit.glob('*/*.apk'):
            path.chmod(0o600)
            require(digest(path).encode('ascii') in helper, 'package not pinned by recovery: ' + path.name)
        paths = sorted(p.relative_to(kit) for p in kit.rglob('*') if p.is_file())
        require(len(paths) == 10, 'extra migration files')
        template = (ROOT / 'scripts/migrate104.sh.in').read_text()
        checks = '\n'.join(f'{digest(kit / p)}  ./{p}' for p in paths)
        require(template.count('@CHECKSUMS@') == 1, 'missing checksum slot')
        launcher = kit / 'migrate.sh'
        launcher.write_text(template.replace('@CHECKSUMS@', checks).replace('@ARCH@', ARCH))
        launcher.chmod(0o700)
        subprocess.run(['sh', '-n', launcher], check=True)
        require(not output.exists() and not output.is_symlink(), 'output already exists')
        kit.rename(output)
    print('migration launcher SHA256', digest(output / 'migrate.sh'), flush=True)


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('version')
    parser.add_argument('directory', type=Path)
    parser.add_argument('output', type=Path)
    parser.add_argument('--test', action='store_true', help='native binaries for rollback-apk.sh only')
    parser.add_argument('--manual-flock', type=Path, help='bind the manual-install recovery to the BPI flock APK')
    parser.add_argument('--migration', nargs=2, type=Path, metavar=('LEGACY', 'NIKKI'))
    parser.add_argument('--engine', choices=('meta', 'alpha'))
    args = parser.parse_args()
    if args.migration:
        if args.manual_flock is not None:
            parser.error('--manual-flock is separate from the six-package migration')
        if args.test or not args.engine:
            parser.error('--migration requires --engine and cannot include test binaries')
        migration_bundle(args.directory.resolve(strict=True), args.version, args.output.absolute(),
                         *args.migration, args.engine)
    else:
        if args.engine:
            parser.error('--engine requires --migration')
        build(args.directory.resolve(strict=True), args.version, args.output.absolute(), args.test, args.manual_flock)
