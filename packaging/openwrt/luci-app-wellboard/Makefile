include $(TOPDIR)/rules.mk

PKG_NAME:=luci-app-wellboard
# Keep in sync with the repo-root VERSION file (see packaging/openwrt/Makefile).
PKG_VERSION:=$(strip $(shell cat $(CURDIR)/../../../VERSION))
PKG_LICENSE:=GPL-3.0-only
PKG_RELEASE:=138
LUCI_TITLE:=LuCI support for WellBoard
LUCI_DEPENDS:=+wellboard +luci-base

LUCI_PKGARCH:=all

include $(TOPDIR)/feeds/luci/luci.mk

# call BuildPackage - OpenWrt buildroot signature
