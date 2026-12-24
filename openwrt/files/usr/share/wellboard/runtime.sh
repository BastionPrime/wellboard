#!/bin/sh
vpn_netns() {
    local link id
    link=$(readlink "/proc/$1/ns/net") || return 1
    id=${link#net:\[}
    id=${id%\]}
    case "$id" in ''|*[!0-9]*) return 1;; esac
    [ "$link" = "net:[$id]" ] || return 1
    printf '%s\n' "$id"
}

vpn_runtime_clear() {
    local pid exe own other pids rc
    rc=0
    pids=$(pidof wellboard wellboard-core) || rc=$?
    case "$rc" in
        0) [ -n "$pids" ] || return 1;;
        1) [ -z "$pids" ] || return 1;;
        *) return 1;;
    esac
    own=''
    for pid in $pids; do
        case "$pid" in 0|*[!0-9]*) return 1;; esac
        case " $1 " in *" $pid "*) continue;; esac
        # OpenWrt names the BusyBox init script itself "wellboard".
        exe=$(readlink "/proc/$pid/exe") || return 1
        [ "$exe" = /bin/busybox ] && continue
        if [ -z "$own" ]; then own=$(vpn_netns self) || return 1; fi
        other=$(vpn_netns "$pid") || return 1
        [ "$other" != "$own" ] || return 42
    done
    return 0
}

vpn_still_disabled() {
    local changes
    changes=$(uci -q changes wellboard) || return 1
    [ -z "$changes" ] && [ "$(uci -q get wellboard.main.enabled)" = 0 ]
}

vpn_service_empty() {
    printf '%s\n' "$1" | jq -es 'length == 1 and (.[0] | . == {} or
        (type == "object" and keys == ["wellboard-core"] and
        (.["wellboard-core"] | type == "object" and
        (has("instances") == false or .instances == {}))))' >/dev/null
}

vpn_service_stopped() {
    local reply
    reply=$(ubus -t 2 call service list '{"name":"wellboard-core"}') || return 1
    vpn_service_empty "$reply" && vpn_runtime_clear ""
}

vpn_no_trial() {
    local dir
    vpn_start_confirmed || return 1
    [ ! -L /var/run/wellboard ] || return 1
    for dir in /var/run/wellboard/trial.??????; do
        [ ! -L "$dir" ] || return 1
        [ ! -d "$dir" ] || return 1
    done
    return 0
}

WB_START_MARKER=/etc/wellboard/.startup-pending
WB_TRIAL_MARKER=/etc/.wellboard-manual-startup-pending
vpn_start_confirmed() {
    [ ! -e "$WB_START_MARKER" ] && [ ! -L "$WB_START_MARKER" ] &&
        [ ! -e "$WB_TRIAL_MARKER" ] && [ ! -L "$WB_TRIAL_MARKER" ]
}

vpn_migration_allows_start() {
    if [ ! -e /etc/.wellboard-uci104 ] && [ ! -L /etc/.wellboard-uci104 ] &&
       [ ! -e /etc/.wellboard-recovery104 ] && [ ! -L /etc/.wellboard-recovery104 ]; then
        return 0
    fi
    local check=migrate104-start-allowed
    case "${1:-}" in boot|boot-guard) check=migrate104-boot-allowed;; esac
    [ -z "${BOOT:-}" ] || check=migrate104-boot-allowed
    /usr/libexec/wellboard/profile "$check"
}
