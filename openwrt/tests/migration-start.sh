#!/bin/sh
set -eu
root=$(cd "$(dirname "$0")/../files" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export WB_RUN="$tmp/net"
mkdir "$WB_RUN"
sed -e "s|/etc/.wellboard-uci104|$tmp/slot|g" -e "s|/etc/.wellboard-recovery104|$tmp/recovery|g" \
    -e "s|/usr/libexec/wellboard/profile|$tmp/profile|g" -e "s|/etc/.wellboard-manual-startup-pending|$tmp/manual-boot|g" -e "s|/etc/wellboard/.startup-pending|$tmp/marker|g" \
    "$root/usr/share/wellboard/runtime.sh" >"$tmp/runtime.sh"
for name in wellboard wellboard-core; do
    sed -e "s|/usr/share/wellboard/runtime.sh|$tmp/runtime.sh|g" -e "s|/usr/share/wellboard/network|$tmp/forbidden|g" \
        "$root/etc/init.d/$name" >"$tmp/$name"
done
cp "$root/usr/share/wellboard/network" "$tmp/network"
cat >"$tmp/profile" <<'SH'
#!/bin/sh
case "$1" in
    migrate104-start-allowed) test -f "${0%/*}/allow";;
    migrate104-boot-allowed) test -f "${0%/*}/confirmed";;
    *) exit 1;;
esac
SH
cat >"$tmp/forbidden" <<'SH'
#!/bin/sh
touch "${0%/*}/unexpected"
exit 1
SH
chmod 755 "$tmp/profile" "$tmp/forbidden"
extra_command() { :; }
EXTRA_COMMANDS=''
BOOT=''
config_load() { touch "$tmp/unexpected"; return 1; }
uci() { touch "$tmp/unexpected"; return 1; }
reject() { if "$@" >/dev/null 2>&1; then echo "unexpected activation: $*" >&2; exit 1; fi; }
. "$tmp/wellboard"
vpn_migration_allows_start boot
touch "$tmp/manual-boot"
( action=boot; . "$tmp/wellboard-core"; reject start_service )
rm "$tmp/manual-boot"
mkdir "$tmp/slot" "$tmp/recovery"
touch "$tmp/allow"
vpn_migration_allows_start vpn_on
for mode in boot start; do
    action=$mode
    if [ "$mode" = start ]; then BOOT=1; fi
    reject start_service
    ( . "$tmp/wellboard-core"; reject start_service )
    BOOT=''
done
touch "$tmp/confirmed"
vpn_migration_allows_start boot
vpn_migration_allows_start boot-guard
BOOT=1 vpn_migration_allows_start start
rm "$tmp/confirmed" "$tmp/allow"
action=start
reject start_service
reject vpn_on
( . "$tmp/wellboard-core"; reject start_service )
test ! -e "$tmp/unexpected"
for op in boot-guard guard prepare restore resume activate reconcile; do
    if sh "$tmp/network" "$op" /dev/null 2>"$tmp/log"; then exit 1; fi
    grep -Fq 'migration not cleared' "$tmp/log"
done
sh "$tmp/network" remove
sh "$tmp/network" hold
test ! -e "$WB_RUN/current"
rm "$tmp/profile"; reject vpn_migration_allows_start start
rmdir "$tmp/slot"; reject vpn_migration_allows_start start
rmdir "$tmp/recovery"; ln -s missing "$tmp/slot";reject vpn_migration_allows_start start
echo 'PASS: both boot paths, manual activation and seven network actions blocked; hold and removal available'
