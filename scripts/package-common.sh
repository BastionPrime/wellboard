ROOT=$(cd "$(dirname "$0")/.." && pwd)
WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
STAGE=$WORK/data
DIST=$ROOT/dist
mkdir -p "$DIST"
case $NAME in
wellboard)
    DESC="WellBoard Client Manager and UI"
    DEPS="ca-bundle curl rpcd jq flock ip-full nftables-json kmod-nft-tproxy kmod-nft-socket"
    ;;
wellboard-core)
    DESC="WellBoard Client routing core"
    DEPS=""
    ;;
luci-app-wellboard)
    DESC="LuCI integration for WellBoard Client"
    ARCH=all
    DEPS="luci-base wellboard"
    ;;
*) echo "unknown package: $NAME" >&2; exit 1 ;;
esac
"$ROOT/scripts/stage-openwrt.sh" "$NAME" "$STAGE" "$SRC" "$PROFILE"
