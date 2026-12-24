#!/bin/sh
# Unit tests for the setup method catalog, read-only status and ACL.
# Stubs uci/ubus on PATH and rewrites the plugin config dir to a temp tree.
set -eu

root=$(cd "$(dirname "$0")/../.." && pwd)
plugin="$root/openwrt/files/usr/libexec/rpcd/wellboard.setup"
acl="$root/packaging/openwrt/luci-app-wellboard/root/usr/share/rpcd/acl.d/luci-app-wellboard.json"

failures=0

ok() {
    printf 'ok   - %s\n' "$1"
}

fail() {
    printf 'FAIL - %s\n' "$1"
    if [ "$#" -gt 1 ]; then
        shift
        printf '%s\n' "$@"
    fi
    failures=$((failures + 1))
}

check_eq() {
    if [ "$2" = "$3" ]; then
        ok "$1"
    else
        fail "$1" "  expected: $2" "  actual:   $3"
    fi
}

check_fail() {
    if [ "$rc" -ne 0 ] && [ -z "$out" ]; then
        ok "$1"
    else
        fail "$1" "  rc: $rc" "  stdout: $out"
    fi
}

check_ok() {
    if [ "$rc" -eq 0 ]; then
        ok "$1"
    else
        fail "$1" "  rc: $rc" "  stderr: $(cat "$tmp/stderr" 2>/dev/null || true)"
    fi
}

[ -x "$plugin" ] || { fail "plugin missing or not executable: $plugin"; exit 1; }
sh -n "$plugin" || { fail "sh -n plugin"; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

bin="$tmp/bin"
conf="$tmp/etc/wellboard"
mkdir -p "$bin" "$conf/profiles"

cat > "$bin/uci" <<'EOF'
#!/bin/sh
if [ "${1:-}" = "-q" ]; then shift; fi
if [ "${1:-}" = changes ]; then
    if [ "${WB_PENDING:-0}" = 1 ]; then echo pending; fi
    exit 0
fi
if [ "${1:-}" = "get" ]; then
    if [ -n "${WB_TEST_SETUP_LOCK:-}" ]; then
        [ -f "$WB_TEST_SETUP_LOCK" ] && ! flock -n "$WB_TEST_SETUP_LOCK" true || exit 1
    fi
    shift
fi
if [ "${1:-}" = "wellboard.main.enabled" ] && [ "${WB_UCI_ENABLED+set}" = "set" ]; then
    printf '%s\n' "$WB_UCI_ENABLED"
    exit 0
fi
exit 1
EOF
chmod 755 "$bin/uci"

cat > "$bin/ubus" <<'EOF'
#!/bin/sh
if [ "${WB_UBUS_FAIL:-0}" = "1" ]; then
    exit 1
fi
if [ "${WB_RESTART:-0}" = 1 ] && [ "$1" = -t ]; then
    echo '{"wellboard-core":{"instances":{"core":{"running":true}}}}'
    exit 0
fi
cat "${WB_UBUS_REPLY:?}"
EOF
chmod 755 "$bin/ubus"

grep -q '^confdir=/etc/wellboard$' "$plugin" || { fail "plugin confdir anchor changed"; exit 1; }
cat > "$bin/network" <<'EOF'
#!/bin/sh
[ "$1" = verify-off ] && [ "${WB_NET_FAIL:-0}" = 0 ]
EOF
chmod 755 "$bin/network"
mkdir "$tmp/run"
sed -e "s|/var/run/wellboard|$tmp/run|g" -e "s|/etc/.wellboard-manual-startup-pending|$tmp/manual-boot|g" -e "s|/etc/wellboard/.startup-pending|$tmp/pending-boot|g" "$root/openwrt/files/usr/share/wellboard/runtime.sh" >"$tmp/runtime.sh"
cat >"$bin/pidof" <<'EOF'
#!/bin/sh
case "${WB_PID:-none}" in
    none) exit 1;;
    same) echo "$$"; exit 0;;
    malformed) echo bad; exit 0;;
    empty) exit 0;;
    *) exit 2;;
esac
EOF
chmod 755 "$bin/pidof"
sed -e "s|/var/run/wellboard-setup|$tmp/jobs|g" -e "s|/usr/share/wellboard/runtime.sh|$tmp/runtime.sh|" -e "s|^confdir=.*|confdir=$conf|" -e "s|/usr/share/wellboard/network|$bin/network|" "$plugin" > "$tmp/plugin"
chmod 755 "$tmp/plugin"

reset_files() {
    rm -rf "$conf"
    mkdir -p "$conf/profiles"
}

put_file() {
    mkdir -p "$conf/$(dirname "$1")"
    printf '{}\n' > "$conf/$1"
}

touch_file() {
    mkdir -p "$conf/$(dirname "$1")"
    : > "$conf/$1"
}

put_dir() {
    mkdir -p "$conf/$1"
}

set_reply() {
    printf '%s' "$1" > "$tmp/reply"
}

run_plugin() {
    rc=0
    out=$(PATH="$bin:$PATH" WB_UBUS_REPLY="$tmp/reply" "$tmp/plugin" "$@" 2>"$tmp/stderr") || rc=$?
}

unset WB_UCI_ENABLED

run_plugin list
check_eq "list declares status, preview, create, vpn_off and vpn_on" '{"status":{},"preview":{"ubus_rpc_session":""},"create":{"ubus_rpc_session":"","lan":"","wan":"","wan2":""},"vpn_off":{"ubus_rpc_session":"","confirm":""},"vpn_on":{"ubus_rpc_session":"","confirm":""}}' "$out"
check_eq "list exit code" "0" "$rc"

run_plugin call apply
check_fail "unknown method refused"

run_plugin
check_fail "missing args refused"

run_plugin bogus
check_fail "bad mode refused"

# rpcd writes the request blob (session, params) to stdin; it must be ignored
reset_files
put_file network.json
put_file network-site.json
put_file baseline.json
set_reply '{}'
export WB_UCI_ENABLED=1
run_plugin call status
check_eq "status happy path" '{"enabled":true,"configured":true,"manager_running":false,"core_running":false,"off_verified":false}' "$out"
out=$(printf '{"ubus_rpc_session":"x","params":{}}\n' | PATH="$bin:$PATH" WB_UBUS_REPLY="$tmp/reply" "$tmp/plugin" call status 2>/dev/null) || rc=$?
rc=${rc:-0}
check_eq "stdin request blob ignored" '{"enabled":true,"configured":true,"manager_running":false,"core_running":false,"off_verified":false}' "$out"

# status success paths
set_reply '{"wellboard-core":{"instances":{"manager":{"running":true},"core":{"running":false}}}}'
run_plugin call status
check_eq "manager up, core down" '{"enabled":true,"configured":true,"manager_running":true,"core_running":false,"off_verified":false}' "$out"

export WB_UCI_ENABLED=0
run_plugin call status
check_eq "enabled=false via uci" '{"enabled":false,"configured":true,"manager_running":true,"core_running":false,"off_verified":false}' "$out"

set_reply '{}'
run_plugin call status
check_eq "absent service = not running" '{"enabled":false,"configured":true,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

run_plugin call status
check_ok "absent service exits zero"
rm -f "$tmp/jobs/lock"
WB_TEST_SETUP_LOCK="$tmp/jobs/lock" run_plugin call status
check_ok "first status holds the shared lock before UCI"
check_eq "first status verifies idle state" true "$(printf '%s' "$out" | jq -c '.off_verified')"
exec 8>>"$tmp/jobs/lock"
flock -n 8
run_plugin call status
check_ok "status available while control runs"
check_eq "in-flight startup prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
exec 8>&-
run_plugin call status
check_eq "off verified again after control exits" true "$(printf '%s' "$out" | jq -c '.off_verified')"
WB_NET_FAIL=1 run_plugin call status
check_eq "residual network state prevents off confirmation" 'false' "$(printf '%s' "$out" | jq -c '.off_verified')"
check_ok "failed cleanup verification does not hide service status"

for reply in '{"wellboard-core":{"instances":{"core":{"running":false}}}}' '{"wellboard-core":{"instances":{"unexpected":{"running":true}}}}' '{"wellboard-core":{"instances":null}}' '{"wellboard-core":null}' '{"other":{}}'; do
    set_reply "$reply"
    run_plugin call status
    check_eq "pending or ambiguous service prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
done
set_reply '{"wellboard-core":{"instances":{}}}'
run_plugin call status
check_eq "empty instances permit verified shutdown" true "$(printf '%s' "$out" | jq -c '.off_verified')"
set_reply '{}'
WB_PENDING=1 run_plugin call status
check_eq "pending UCI prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
WB_RESTART=1 run_plugin call status
check_eq "late respawn prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
for pid in same malformed empty error; do
    WB_PID="$pid" run_plugin call status
    check_eq "pid lookup $pid prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
done
mkdir "$tmp/run/trial.abc123"
run_plugin call status
check_eq "unfinished trial prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
rmdir "$tmp/run/trial.abc123"
touch "$tmp/pending-boot"
run_plugin call status
check_eq "persistent trial prevents verified shutdown" false "$(printf '%s' "$out" | jq -c '.off_verified')"
rm "$tmp/pending-boot"

reset_files
put_file network.json
put_file network-site.json
put_file profiles/journal.json
run_plugin call status
check_eq "journal satisfies baseline requirement" '{"enabled":false,"configured":true,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

reset_files
put_file network.json
put_file baseline.json
run_plugin call status
check_eq "missing site file = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

reset_files
touch_file network.json
put_file network-site.json
put_file baseline.json
run_plugin call status
check_eq "empty network.json = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

# directories must not satisfy the config requirements
reset_files
put_dir network.json
put_file network-site.json
put_file baseline.json
run_plugin call status
check_eq "directory instead of network.json = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

reset_files
put_file network.json
put_dir network-site.json
put_file baseline.json
run_plugin call status
check_eq "directory instead of network-site.json = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

reset_files
put_file network.json
put_file network-site.json
put_dir baseline.json
run_plugin call status
check_eq "directory instead of baseline.json = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

reset_files
put_file network.json
put_file network-site.json
put_dir profiles/journal.json
run_plugin call status
check_eq "directory instead of journal.json = not configured" '{"enabled":false,"configured":false,"manager_running":false,"core_running":false,"off_verified":true}' "$out"

# uci failure paths: error, never invented false
reset_files
put_file network.json
put_file network-site.json
put_file baseline.json
set_reply '{}'
unset WB_UCI_ENABLED
run_plugin call status
check_fail "uci unavailable = error"

WB_UCI_ENABLED=maybe run_plugin call status
check_fail "invalid uci value = error"

WB_UCI_ENABLED= run_plugin call status
check_fail "empty uci value = error"

# ubus failure paths
export WB_UCI_ENABLED=1
export WB_UBUS_FAIL=1
run_plugin call status
check_fail "ubus failure = error"
unset WB_UBUS_FAIL

set_reply 'not json'
run_plugin call status
check_fail "invalid ubus json = error"

set_reply '{"wellboard-core":{"instances":{"manager":{"running":"yes"}}}}'
run_plugin call status
check_fail "non-boolean running = error"

set_reply ''
run_plugin call status
check_fail "empty ubus reply = error"

set_reply '[1,2,3]'
run_plugin call status
check_fail "non-object ubus reply = error"

# corrupted runtime structures: error, never false (regression group)
set_reply '{"wellboard-core":{"instances":{"manager":{"running":null},"core":{"running":null}}}}'
run_plugin call status
check_fail "running null = error"

set_reply '{"wellboard-core":{"instances":{"manager":{},"core":{}}}}'
run_plugin call status
check_fail "existing instance without running = error"

set_reply '{"wellboard-core":{"instances":{"manager":{"running":null},"core":{"running":false}}}}'
run_plugin call status
check_fail "null running mixed with false = error"

set_reply '{"wellboard-core":{"instances":{"manager":{"running":true},"core":{}}}}'
run_plugin call status
check_fail "one instance without running = error"

set_reply '{"wellboard-core":{"instances":null}}'
run_plugin call status
check_eq "null instances = service treated as absent" '{"enabled":true,"configured":true,"manager_running":false,"core_running":false,"off_verified":false}' "$out"
check_ok "null instances exits zero"

set_reply '{"wellboard-core":null}'
run_plugin call status
check_eq "null service entry = service treated as absent" '{"enabled":true,"configured":true,"manager_running":false,"core_running":false,"off_verified":false}' "$out"
check_ok "null service entry exits zero"

set_reply '{"wellboard-core":{"instances":[1]}}'
run_plugin call status
check_fail "instances non-object = error"

set_reply '{"wellboard-core":"x"}'
run_plugin call status
check_fail "wellboard-core non-object = error"

set_reply '{"wellboard-core":{"instances":{"manager":{"running":true},"core":[]}}}'
run_plugin call status
check_fail "instance non-object = error"

unset WB_UCI_ENABLED

# Creation requires a separate write grant.
check_eq "acl read.ubus wellboard.setup grant" '["status","preview"]' "$(jq -c '.["luci-app-wellboard"].read.ubus["wellboard.setup"]' "$acl")"
check_eq "acl grant lists exactly two read methods" '2' "$(jq -c '.["luci-app-wellboard"].read.ubus["wellboard.setup"] | length' "$acl")"
check_eq "acl write.ubus create, vpn_off and vpn_on" '["create","vpn_off","vpn_on"]' "$(jq -c '.["luci-app-wellboard"].write.ubus["wellboard.setup"]' "$acl")"
check_eq "acl rc grant preserved" '["wellboard"]' "$(jq -c '.["luci-app-wellboard"].read.ubus.rc' "$acl")"
jq -e . "$acl" >/dev/null 2>&1 || fail "acl json invalid"

if [ "$failures" -eq 0 ]; then
    printf 'all tests passed\n'
else
    printf '%d test(s) failed\n' "$failures"
    exit 1
fi
