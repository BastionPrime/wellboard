#!/bin/sh
# package-apk.sh NAME VERSION RELEASE ARCH BINARY [PROFILE]
set -eu
NAME=$1 VERSION=$2 RELEASE=$3 ARCH=$4 SRC=${5:-} PROFILE=${6:-}
. "$(dirname "$0")/package-common.sh"
# Alpine apk-tools 3.0.11-r0, immutable multiarch image.
IMAGE=node@sha256:c20202e30389495313c0525dea9595a486ff2b09dda6bdf40bf95706e2498a54
OUT=$NAME-$VERSION-r$RELEASE-$ARCH.apk
case $NAME in
wellboard) DEPS="wellboard-core=$VERSION-r$RELEASE $DEPS" ;;
wellboard-core) DEPS="!nikki !nikki-mihomo" ;;
esac
set --
case $NAME in
wellboard)
    # Register with rc.common on fresh installs only; preserve upgrade choices.
    # rpcd scans /usr/libexec/rpcd only at startup, so a fresh or replaced
    # plugin is invisible to ubus until rpcd reloads (SIGHUP keeps the rpcd
    # PID). With no running rpcd, e.g. offline image builds, the reload is a
    # tolerated no-op.
    {
        printf '#!/bin/sh\nset -e\n'
        printf '/etc/init.d/%s enable\n' "$NAME"
        printf '/etc/init.d/rpcd reload >/dev/null 2>&1 || :\n'
    } >"$WORK/enable"
    printf '#!/bin/sh\nexec /etc/init.d/%s disable\n' "$NAME" >"$WORK/disable"
    # Upgrades run post-upgrade, not post-install: re-register the replaced
    # plugin without touching the enable state.
    printf '#!/bin/sh\n/etc/init.d/rpcd reload >/dev/null 2>&1 || :\n' >"$WORK/rpcd-reload"
    set -- --script post-install:/w/enable --script pre-deinstall:/w/disable \
        --script post-upgrade:/w/rpcd-reload
    ;;
wellboard-core)
    for action in enable disable; do
        printf '#!/bin/sh\nexec /etc/init.d/%s %s\n' "$NAME" "$action" >"$WORK/$action"
    done
    set -- --script post-install:/w/enable --script pre-deinstall:/w/disable
    ;;
esac
docker run --rm --network none --user "$(id -u):$(id -g)" \
    -v "$WORK:/w:ro" -v "$DIST:/dist" "$IMAGE" \
    apk mkpkg -F /w/data -o "/dist/$OUT" -I "name:$NAME" \
    -I "version:$VERSION-r$RELEASE" -I "description:$DESC" \
    -I license:GPL-3.0-only -I "arch:$ARCH" -I "depends:$DEPS" "$@"
echo "built: $DIST/$OUT"
kit_version=$VERSION-r$RELEASE
if [ -f "$DIST/wellboard-core-$kit_version-$ARCH.apk" ] &&
   [ -f "$DIST/wellboard-$kit_version-$ARCH.apk" ] &&
   [ -f "$DIST/luci-app-wellboard-$kit_version-$ARCH.apk" ]; then
    "$ROOT/scripts/bundle-apk.sh" "$kit_version" "$ARCH" "$DIST"
fi
