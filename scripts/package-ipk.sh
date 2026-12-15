#!/bin/sh
# package-ipk.sh NAME VERSION ARCH BINARY [PROFILE]
set -eu
NAME=$1 VERSION=$2 ARCH=$3 SRC=${4:-} PROFILE=${5:-}
. "$(dirname "$0")/package-common.sh"
if [ "$NAME" = luci-app-wellboard ]; then ARCH=all; fi
mkdir -p "$STAGE/CONTROL"
DEPENDS=$(echo "$DEPS" | sed 's/ /, /g')
if [ "$NAME" = wellboard ]; then
    DEPENDS="wellboard-core (= $VERSION), $DEPENDS"
    echo /etc/config/wellboard > "$STAGE/CONTROL/conffiles"
fi

# CONTROL/control is the ipk metadata file ipkg-build reads and packs
# into control.tar.gz (it also derives the output file name from it).
{
    echo "Package: $NAME"
    echo "Version: $VERSION"
    echo "Architecture: $ARCH"
    echo "Maintainer: WellBoard project <dev@wellboard.local>"
    echo "Section: net"
    echo "Priority: optional"
    if [ -n "$DEPENDS" ]; then echo "Depends: $DEPENDS"; fi
    if [ "$NAME" = wellboard-core ]; then echo "Conflicts: nikki, nikki-mihomo"; fi
    echo "Source: wellboard"
    echo "License: GPL-3.0-only"
    echo "Description: $DESC"
} > "$STAGE/CONTROL/control"

IPKG_BUILD=${IPKG_BUILD:-}

# Pinned fallback: the official OpenWrt ipkg-build at a released tag,
# verified by sha256. Pinning (rather than tracking master) keeps the
# package layout reproducible; the checksum makes the download safe.
IPKG_BUILD_REF="v24.10.0"
IPKG_BUILD_SHA256="60714afe9b93fd0d3ecfd2fcef7839928b1a99e826ae30e2e3c0e24f1efde474"
IPKG_BUILD_URL="https://raw.githubusercontent.com/openwrt/openwrt/${IPKG_BUILD_REF}/scripts/ipkg-build"
if [ -z "$IPKG_BUILD" ] && command -v curl >/dev/null 2>&1; then
    if curl -fsSL -o "$WORK/ipkg-build" "$IPKG_BUILD_URL" 2>/dev/null &&
        echo "$IPKG_BUILD_SHA256  $WORK/ipkg-build" | sha256sum -c - >/dev/null 2>&1; then
        chmod +x "$WORK/ipkg-build"
        IPKG_BUILD="$WORK/ipkg-build"
        echo "package-ipk: using the pinned OpenWrt ipkg-build ($IPKG_BUILD_REF)"
    else
        echo "package-ipk: pinned ipkg-build download/checksum failed" >&2
    fi
fi

if [ -z "$IPKG_BUILD" ] || [ ! -x "$IPKG_BUILD" ]; then
    echo "package-ipk: ipkg-build not found." >&2
    echo "  Provide the real opkg toolchain, e.g.:" >&2
    echo "    IPKG_BUILD=<openwrt-checkout>/scripts/ipkg-build scripts/package-ipk.sh ..." >&2
    echo "  (a hand-made ar archive is deliberately NOT produced)" >&2
    exit 1
fi

# ipkg-build needs GNU tar (see the header): warn early and loudly.
if ! tar --version 2>/dev/null | head -n 1 | grep -q "GNU tar"; then
    echo "package-ipk: warning: tar is not GNU tar; ipkg-build will pack EMPTY archives." >&2
    echo "  Install GNU tar (busybox tar does not honour --format=gnu/--sort/--mtime)." >&2
fi

# ipkg-build packs $STAGE into $DIST/<Package>_<Version>_<Architecture>.ipk
# (its CLI is: ipkg-build [-v] [-h] [-m modes] <pkg_directory> [<destination>]).
echo "$IPKG_BUILD_SHA256  $IPKG_BUILD" | sha256sum -c - >/dev/null
"$IPKG_BUILD" "$STAGE" "$DIST" >/dev/null

echo "built: $DIST/${NAME}_${VERSION}_${ARCH}.ipk"