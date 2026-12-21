#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/run"
sed "s|/var/run/wellboard|$tmp/run|g" "$root/openwrt/files/usr/share/wellboard/runtime.sh" >"$tmp/runtime.sh"
sed -e "s|/usr/share/wellboard/runtime.sh|$tmp/runtime.sh|" -e "s|/var/run/wellboard|$tmp/run|g" \
    -e "s|/tmp/wb-off|$tmp/wb-off|g" -e 's|/etc/init.d/wellboard-core |unexpected |g' \
    "$root/openwrt/files/etc/init.d/wellboard" >"$tmp/init"
extra_command() { :; }
EXTRA_COMMANDS=''
. "$tmp/init"
WB_START_MARKER=$tmp/pending-boot
sync() { :; }
NET=network_cmd
action=recover_trial
logger() { :; }
unexpected() { echo unexpected >>"$tmp/actions"; return 1; }
ubus() { echo '{}'; }
pidof() { return 1; }
uci() {
    case "$1:$2" in
        -q:changes) if [ -f "$tmp/pending" ]; then echo pending; fi;;
        -q:get) cat "$tmp/enabled";;
        -q:export) cat "$tmp/enabled" "$tmp/profile";;
        -t:*) case "$3" in
            set) test "$4" = wellboard.main.enabled=0 || return 1; echo disable >>"$tmp/actions";;
            commit) echo 0 >"$tmp/enabled";;
            *) unexpected;; esac;;
        *) unexpected;;
    esac
}
network_cmd() {
    echo "$1" >>"$tmp/actions"
    case "$1" in remove) :;; verify-off) [ ! -f "$tmp/fail" ];; *) unexpected;; esac
}
id=trial.abc123
dir=$tmp/run/$id
begin() {
    mkdir "$dir"; touch "$dir/$1"; echo "$2" >"$tmp/enabled"; echo original >"$tmp/profile"
    printf '0\noriginal\n' >"$dir/original"; printf '1\noriginal\n' >"$dir/expected"
    : >"$tmp/actions"
}
blocked() {
    if recover_trial "$id"; then echo "unexpected recovery: $1"; exit 1; fi
    [ -d "$dir" ] && [ ! -s "$tmp/actions" ] || { echo "unsafe mutation: $1"; exit 1; }
}
begin committing 1
touch "$tmp/pending"; blocked pending; rm "$tmp/pending"
echo changed >"$tmp/profile"; blocked changed; echo original >"$tmp/profile"
mkdir "$tmp/run/trial.def456"; blocked concurrent; rmdir "$tmp/run/trial.def456"
touch "$dir/armed"; blocked ambiguous; rm "$dir/armed"
touch "$tmp/fail"
if recover_trial "$id"; then exit 1; fi
[ -f "$dir/committing" ]; [ "$(cat "$tmp/enabled")" = 0 ]
[ "$(cat "$tmp/actions")" = 'disable
remove
verify-off' ]
rm "$tmp/fail"; : >"$tmp/actions"
recover_trial "$id"; [ ! -e "$dir" ]; [ "$(cat "$tmp/actions")" = 'remove
verify-off' ]
: >"$tmp/actions"; recover_trial "$id"; [ ! -s "$tmp/actions" ]
begin armed 1; blocked enabled; echo 0 >"$tmp/enabled"
recover_trial "$id"; [ ! -d "$dir" ]; [ "$(cat "$tmp/actions")" = 'remove
verify-off' ]
begin committing 1
recover_trial "$id"; [ ! -d "$dir" ]; [ "$(cat "$tmp/enabled")" = 0 ]
[ "$(cat "$tmp/actions")" = 'disable
remove
verify-off' ]
echo 'PASS: interrupted activation, ownership, failed cleanup, retry and idempotence'

(
    begin committing 0
    mkdir "$dir/save"
    ready=0
    vpn_ready() {
        ready=$((ready+1))
        case "$mode:$ready" in early:1|late:2) return 1;; esac
        return 0
    }
    uci() {
        case "$1:$2" in
            -q:changes) if [ "$mode" = pending ]; then echo change; fi;;
            -q:export) cat "$tmp/enabled" "$tmp/profile";;
            -q:-t) if [ "$mode" = staged ]; then echo mismatch; else cat "$dir/expected"; fi;;
            -q:get) cat "$tmp/enabled";;
            -t:*) test "$3" = commit || return 1; echo commit >>"$tmp/actions"; echo 1 >"$tmp/enabled";;
            *) unexpected;;
        esac
    }
    for mode in early pending changed staged late healthy; do
        echo 0 >"$tmp/enabled"; echo original >"$tmp/profile"; : >"$tmp/actions"; ready=0
        if [ "$mode" = changed ]; then echo other >"$tmp/profile"; fi
        rc=0; vpn_commit_trial "$dir" "$$" || rc=$?
        case "$mode" in
            healthy) test "$rc" = 0; test "$ready" = 2; test "$(cat "$tmp/actions")" = commit;;
            late) test "$rc" != 0; test "$ready" = 2; test "$(cat "$tmp/actions")" = commit
                test -s "$WB_START_MARKER"; rm "$WB_START_MARKER";;
            *) test "$rc" != 0; test ! -s "$tmp/actions"; test "$(cat "$tmp/enabled")" = 0;;
        esac
    done
    vpn_start_confirmed
    rm -rf "$dir"
)
echo 'PASS: no autostart commit before readiness and snapshot checks'

(
    begin committing 0
    vpn_save_pending "$dir"
    test -s "$WB_START_MARKER"
    if vpn_start_confirmed || vpn_save_pending "$dir"; then exit 1; fi
    rm -rf "$dir"
    if vpn_no_trial; then exit 1; fi
    vpn_recover_boot
    vpn_start_confirmed; test ! -s "$tmp/actions"
    begin committing 1
    vpn_save_pending "$dir"; rm -rf "$dir"
    touch "$tmp/pending"
    if vpn_recover_boot; then exit 1; fi
    rm "$tmp/pending"; echo other >"$tmp/profile"
    if vpn_recover_boot; then exit 1; fi
    test -s "$WB_START_MARKER"; test ! -s "$tmp/actions"; test "$(cat "$tmp/enabled")" = 1
    echo original >"$tmp/profile"
    vpn_recover_boot
    test "$(cat "$tmp/actions")" = disable; test "$(cat "$tmp/enabled")" = 0
    vpn_start_confirmed; vpn_no_trial
    echo corrupt >"$WB_START_MARKER"
    if vpn_recover_boot || vpn_start_confirmed; then exit 1; fi
    test -f "$WB_START_MARKER"
)
echo 'PASS: reboot before and after commit; changed, pending and corrupt state blocked'
