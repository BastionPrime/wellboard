#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cd "$tmp"
mkdir bin kit
export PATH="$tmp/bin:$PATH" LOG="$tmp/calls" FREE=90000
for name in wellboard-core wellboard luci-app-wellboard; do
    printf '%s\n' "$name" >"kit/$name-1.0.5-r81-x86_64.apk"
done
"$root/scripts/bundle-apk.sh" 1.0.5-r81 x86_64 kit
cmd=./kit/install-wellboard-1.0.5-r81-x86_64.sh
sed -i "s|/var/run/wellboard-install.lock|$tmp/install.lock|;s|/etc/config/wellboard|$tmp/config|" "$cmd"
cat >bin/pidof <<'EOF'
#!/bin/sh
exit "${PID_RC:-1}"
EOF
cat >bin/df <<'EOF'
#!/bin/sh
printf 'Filesystem 1024-blocks Used Available Capacity Mounted on\n'
shift
for path do
    mount=/
    if [ "$path" = /usr ] && [ -n "${SPLIT:-}" ]; then mount=/usr; fi
    printf 'overlay 120000 30000 %s 25%% %s\n' "$FREE" "$mount"
done
EOF
cat >bin/apk <<'EOF'
#!/bin/sh
case "$1" in
    --print-arch)
        printf '%s\n' "${ARCH-x86_64}"
        exit "${APK_ARCH_RC:-0}";;
    adbdump)
        shift
        for file do
            printf 'info:\n  name: %s\n  arch: x86_64\n  version: %s\n  installed-size: %s\npaths:\n  - name: usr\n' "$(cat "$file")" "${VERSION:-1.0.5-r81}" "${SIZE:-1048576}"
        done;;
    *)
        case " $* " in
            *' --simulate '*) echo simulate >>"$LOG"; exit "${SIM_RC:-0}";;
            *) echo install >>"$LOG";;
        esac;;
esac
EOF
cat >bin/nft <<'EOF'
#!/bin/sh
[ "$*" = '-c -f -' ] || exit 1
sha256sum | grep -q '^ba1da7cb249c41900fbcefc23dfc3cbe1fdef91231566e571d609ef7281b6be8 ' || exit 1
if [ -e "$LOG.after" ] && [ -n "${FAIL_SECOND:-}" ]; then exit 1; fi
touch "$LOG.after"
exit "${NFT_RC:-0}"
EOF
chmod +x bin/*
reject() {
    : >"$LOG"
    if "$@" "$cmd" --install >out 2>&1; then echo 'unexpected success'; exit 1; fi
    if grep -q '^install$' "$LOG"; then echo 'unexpected write'; exit 1; fi
}
reject env FREE=11275
grep -q 'Недостаточно места' out
reject env FREE=unknown
reject env SPLIT=1
reject env ARCH=wrong
reject env VERSION=wrong
reject env SIZE=0
reject env PID_RC=0
reject env PID_RC=2
reject env NFT_RC=1
grep -q 'kmod-nft-socket' out
[ ! -s "$LOG" ]
rm -f "$LOG.after"
reject env FAIL_SECOND=1
[ "$(cat "$LOG")" = simulate ]
reject env SIM_RC=1
[ "$(cat "$LOG")" = simulate ]
: >"$LOG"
FREE=11276 "$cmd" --check >out
[ "$(cat "$LOG")" = simulate ]
: >"$LOG"
FREE=11276 "$cmd" --install >out
[ "$(cat "$LOG")" = 'simulate
install' ]
printf 'changed\n' >>kit/wellboard-core-1.0.5-r81-x86_64.apk
reject env
[ ! -s "$LOG" ]
rm kit/luci-app-wellboard-1.0.5-r81-x86_64.apk
reject env
[ ! -s "$LOG" ]
echo 'PASS: installer preflight, capacity boundary, offline simulation and kit integrity'

check_arch() {
    expected=$1 case_name=$2 target=$3 reported=$4 apk_rc=${5:-0}
    : >"$LOG"
    result=accept
    if ARCH="$reported" APK_ARCH_RC="$apk_rc" sh ./check-arch "$target" >out 2>&1; then
        :
    else
        result=reject
    fi
    if [ "$result" != "$expected" ] || [ -s "$LOG" ]; then
        printf 'FAIL: %s: %s (expected %s, got %s)\n' "$template" "$case_name" "$expected" "$result" >&2
        exit 1
    fi
}

for template in install-apk.sh.in migrate104.sh.in; do
    awk '
        /^[[:space:]]*apk_arch=\$\(apk --print-arch\)/ {block=1}
        block {print}
        block && /^[[:space:]]*esac[[:space:]]*$/ {done=1; exit}
        END {if (!done) exit 1}
    ' "$root/scripts/$template" >arch-block || { echo "Missing architecture block: $template" >&2; exit 1; }
    {
        printf '%s\n' 'set -eu' 'arch=$1' 'fail() { exit 1; }'
        sed 's|/etc/apk/arch|./apk-arch|g' arch-block
    } >check-arch
    sh -n ./check-arch

    arm=aarch64_cortex-a53
    rm -f apk-arch
    check_arch accept x86_exact x86_64 x86_64
    check_arch reject x86_wrong x86_64 aarch64
    check_arch reject arm_exact_missing_file "$arm" "$arm"
    check_arch reject arm_missing_file "$arm" aarch64
    printf '%s\n' "$arm" >apk-arch
    check_arch accept arm_exact "$arm" "$arm"
    check_arch accept arm_bpi_r4 "$arm" aarch64
    check_arch reject arm_wrong_reported "$arm" x86_64
    check_arch reject arm_generic_reported "$arm" aarch64_generic
    check_arch reject arm_empty_reported "$arm" ''
    check_arch reject arm_apk_error "$arm" aarch64 1
    check_arch reject arm_apk_error_exact "$arm" "$arm" 1
    printf '%s\n' aarch64_generic >apk-arch
    check_arch reject arm_exact_generic_file "$arm" "$arm"
    check_arch reject arm_generic_file "$arm" aarch64
    printf '%s\n' x86_64 >apk-arch
    check_arch reject arm_wrong_file "$arm" aarch64
    : >apk-arch
    check_arch reject arm_empty_file "$arm" aarch64
    printf '%s\n' "$arm" aarch64_generic >apk-arch
    check_arch reject arm_multiple_lines "$arm" aarch64
    printf '%s %s\n' "$arm" aarch64_generic >apk-arch
    check_arch reject arm_multiple_values "$arm" aarch64
    printf '%s\n' "$arm" >apk-arch-target
    rm apk-arch
    ln -s apk-arch-target apk-arch
    check_arch reject arm_symlink_file "$arm" aarch64
    echo "PASS: architecture checks in $template"
done
