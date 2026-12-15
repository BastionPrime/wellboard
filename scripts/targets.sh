#!/bin/sh
ARCHES="aarch64_cortex-a53 x86_64 aarch64_generic arm_cortex-a7_neon-vfpv4 mipsel_24kc"

target() {
    unset GOARM GOMIPS
    case "$1" in
        aarch64_cortex-a53|aarch64_generic) GOARCH=arm64 ;;
        x86_64) GOARCH=amd64 ;;
        arm_cortex-a7_neon-vfpv4) GOARCH=arm; export GOARM=7 ;;
        mipsel_24kc) GOARCH=mipsle; export GOMIPS=softfloat ;;
        *) echo "Unknown OpenWrt architecture: $1" >&2; exit 1 ;;
    esac
    export CGO_ENABLED=0 GOOS=linux GOARCH
}
