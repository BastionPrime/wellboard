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
wellboard|wellboard-core)
    # Register with rc.common on fresh installs only; preserve upgrade choices.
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
