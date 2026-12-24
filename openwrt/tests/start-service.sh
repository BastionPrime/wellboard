#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
sed -e 's@/etc/init.d/wellboard-core @run_core @g' -e "s@/usr/share/wellboard/runtime.sh@$root/openwrt/files/usr/share/wellboard/runtime.sh@" "$root/openwrt/files/etc/init.d/wellboard" >"$tmp/init"
extra_command() { :; }
EXTRA_COMMANDS=""
. "$tmp/init"
WB_START_MARKER=$tmp/pending-boot
WB_TRIAL_MARKER=$tmp/manual-boot
config_load() { :; }
config_get_bool() { enabled=$flag; }
config_get() { plan=$4; }
run_core() { echo "core $1"; }
ubus() { [ "$ready" = yes ]; }
network_cmd() { echo "$1"; }
NET=network_cmd
BOOT=''
check() {
    action=$1 flag=$2 ready=$3
    got=$(start_service)
    [ "$got" = "$4" ] || { echo "unexpected $action ($flag/$ready): $got" >&2; exit 1; }
}
check vpn_on 1 yes 'guard
core start'
check start 1 yes 'guard
core restart'
check boot 1 yes 'boot-guard'
check vpn_on 1 no 'guard'
check vpn_on 0 yes ''
(
    touch "$WB_TRIAL_MARKER"
    action=start flag=1 ready=yes
    if start_service; then exit 1; fi
    rm "$WB_TRIAL_MARKER"
)
echo 'start-service: 5 checks passed'

ubus() { echo '{}'; }
sleep() { :; }
pidof() {
    if [ "$ids" = error ]; then return 2; fi
    [ -n "$ids" ] || return 1
    echo "$ids"
}
readlink() {
    case "$1" in
        /proc/11/exe) echo /bin/busybox;;
        /proc/*/exe) echo /usr/bin/wellboard-core;;
        /proc/self/ns/net) echo 'net:[101]';;
        /proc/12/ns/net) echo 'net:[101]';;
        /proc/13/ns/net) echo 'net:[102]';;
        /proc/14/ns/net) return 1;;
        /proc/15/ns/net) echo 'unknown';;
        *) return 1;;
    esac
}
check_stop() {
    ids=$1
    if got=$(vpn_stop_runtime); then
        [ "$2" = stopped ] && [ "$got" = 'remove
verify-off' ] || { echo "unexpected release: $ids" >&2; exit 1; }
    else
        [ "$2" = guarded ] && [ -z "$got" ] || { echo "unexpected guard: $ids" >&2; exit 1; }
    fi
}
check_stop '' stopped
check_stop '11' stopped
check_stop '13 11 13' stopped
check_stop '12 13' guarded
check_stop '13 12 11' guarded
check_stop '14' guarded
check_stop '15' guarded
check_stop error guarded
echo 'stop-service: 8 checks passed'

ubus() { echo "$reply"; }
reply='{"wellboard-core":{"instances":{"core":{"pid":12,"running":true},"manager":{"pid":17,"running":true}}}}'
ids='11 12 13 17'
vpn_stop_preflight || exit 1
ids='12 13 17 14'
if vpn_stop_preflight; then exit 1; fi
ids='12 17 18'
if vpn_stop_preflight; then exit 1; fi
ids=12
for reply in '{}' 'not-json' '{"wellboard-core":{"instances":{"core":{"pid":12,"running":false}}}}' '{"wellboard-core":{"instances":{"core":{"pid":112,"running":true}}}}'; do
    if vpn_stop_preflight 2>/dev/null; then exit 1; fi
done
ids='11 13'; reply='{}'; vpn_stop_preflight || exit 1
ids='12 13';reply='{}'
uci() {
    case "$2" in
        changes) return 0;;
        get) echo 1;;
        *) echo mutated >>"$tmp/mutations"; return 1;;
    esac
}
rc=0; vpn_off || rc=$?
[ "$rc" = 42 ] && [ ! -f "$tmp/mutations" ] || exit 1
ids=14; rc=0; vpn_off || rc=$?
[ "$rc" = 1 ] && [ ! -f "$tmp/mutations" ] || exit 1
echo 'preflight: 10 checks passed'

check_late_stop() {
    local mode seen result
    mode=$1
    seen=0
    sleep() { seen=$((seen+1)); }
    uci() {
        case "$2" in
            changes) if [ "$mode:$seen" = pending:5 ]; then echo pending; fi;;
            get) if [ "$mode:$seen" = enabled:5 ]; then echo 1; else echo 0; fi;;
            *) return 1;;
        esac
    }
    pidof() {
        if [ "$seen" -lt 5 ] || [ "$mode" = persistent ]; then echo 12; else return 1; fi
    }
    ubus() {
        if [ "$mode:$seen" = restarted:5 ]; then
            echo '{"wellboard-core":{"instances":{"core":{"pid":17,"running":true}}}}'
        else
            echo '{}'
        fi
    }
    if result=$(vpn_stop_runtime requested); then
        [ "$mode" = transient ] && [ "$result" = 'remove
verify-off' ] || { echo "unsafe release: $mode" >&2; exit 1; }
    else
        [ "$mode" != transient ] && [ -z "$result" ] || { echo "unexpected failure: $mode" >&2; exit 1; }
    fi
}
for mode in transient persistent enabled pending restarted; do check_late_stop "$mode"; done
echo 'late stop: 5 checks passed'

# vpn_on preflight: stop before any trial, storage or service change.
(
    pidof() { return 1; }
    ubus() { echo '{}'; }
    uci() {
        case "$2:${3:-}" in
            changes:wellboard) :;;
            get:wellboard.main.enabled) echo 0;;
            get:wellboard.core.enabled) echo 1;;
            get:wellboard.core.profile) :;;
            get:wellboard.main.plan) echo /etc/wellboard/network.json;;
            get:wellboard.main.baseline) echo /etc/wellboard/baseline.json;;
            *) echo unexpected >>"$tmp/mutations"; return 1;;
        esac
    }
    network_cmd() {
        case "$1" in
            verify-off) return "$verify_rc";;
            check) return "$check_rc";;
            *) echo unexpected >>"$tmp/mutations"; return 1;;
        esac
    }
    verify_rc=0
    for check_rc in 43 44 45 46 42 1 77; do
        rc=0; vpn_on || rc=$?
        case "$check_rc" in 43|44|45|46) test "$rc" = "$check_rc";; *) test "$rc" = 1;; esac
    done
    verify_rc=43; check_rc=44; rc=0; vpn_on || rc=$?
    test "$rc" = 1 && test ! -f "$tmp/mutations"
)
echo 'vpn_on preflight: 8 checks passed'

(
    uci() {
        case "$2" in
            changes) if [ "$late" = uci ] && [ -f "$tmp/verified" ]; then echo pending; fi;;
            get) echo 0;;
            *) return 1;;
        esac
    }
    ubus() {
        if [ "$late" = respawn ] && [ -f "$tmp/verified" ]; then
            echo '{"wellboard-core":{"instances":{"core":{"running":false}}}}'
        else
            echo '{}'
        fi
    }
    pidof() {
        if [ "$late" = orphan ] && [ -f "$tmp/verified" ]; then echo 12; else return 1; fi
    }
    network_cmd() {
        case "$1" in remove) :;; verify-off) touch "$tmp/verified";; *) return 1;; esac
    }
    for late in respawn uci orphan clear; do
        rm -f "$tmp/verified"
        rc=0; vpn_stop_runtime requested || rc=$?
        test -f "$tmp/verified"
        if [ "$late" = clear ]; then test "$rc" = 0; else test "$rc" != 0; fi
    done
)
echo 'post-cleanup check: 4 checks passed'
