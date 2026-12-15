include $(TOPDIR)/rules.mk

# WellBoard is NOT compiled inside the buildroot: the binaries are
# prebuilt in a golang:1.23-alpine docker container by the Makefile in
# the repository root (targets: make cross / scripts/cross-compile.sh)
# and dropped into this directory before packaging. Build/Compile is
# therefore a no-op that only verifies the expected binaries exist.
PREBUILT_DIR ?= $(CURDIR)/prebuilt

PKG_NAME:=wellboard
PKG_VERSION:=$(strip $(shell cat $(CURDIR)/../../VERSION))
ifeq ($(PKG_VERSION),)
  $(error Missing WellBoard VERSION)
endif
PKG_RELEASE:=1
PKG_LICENSE:=AGPL-3.0-only
PKG_MAINTAINER:=WellBoard project <dev@wellboard.local>

include $(INCLUDE_DIR)/package.mk

define Package/wellboard
  SECTION:=net
  CATEGORY:=Network
  SUBMENU:=Proxy Utilities
  TITLE:=Remnawave subscription manager for nikki/mihomo
  URL:=https://wellboard.local
  DEPENDS:=+ca-bundle +curl +nikki
endef

define Package/wellboard/description
  WellBoard Client includes Manager, profile compiler and core.
endef

define Package/wellboard/conffiles
/etc/config/wellboard
endef

define Build/Prepare
	test -f "$(PREBUILT_DIR)/wellboard"
	test -f "$(PREBUILT_DIR)/profile"
	test -f "$(PREBUILT_DIR)/wellboard-core"
endef

define Build/Compile
	# nothing to compile: the binaries are prebuilt (see Build/Prepare)
endef

define Package/wellboard/install
	$(INSTALL_DIR) $(1)/usr/bin
	$(INSTALL_BIN) $(PREBUILT_DIR)/wellboard $(1)/usr/bin/wellboard
	$(INSTALL_BIN) $(PREBUILT_DIR)/wellboard-core $(1)/usr/bin/wellboard-core
	$(INSTALL_DIR) $(1)/usr/libexec/wellboard
	$(INSTALL_BIN) $(PREBUILT_DIR)/profile $(1)/usr/libexec/wellboard/profile

	$(INSTALL_DIR) $(1)/usr/share/wellboard
	$(CP) $(CURDIR)/../../templates $(1)/usr/share/wellboard/templates
	find $(1)/usr/share/wellboard/templates -type d | xargs chmod 0755
	find $(1)/usr/share/wellboard/templates -type f | xargs chmod 0644

	$(INSTALL_DIR) $(1)/etc/wellboard
	chmod 0700 $(1)/etc/wellboard

	$(INSTALL_DIR) $(1)/etc/config
	$(INSTALL_CONF) $(CURDIR)/files/wellboard.config $(1)/etc/config/wellboard

	$(INSTALL_DIR) $(1)/etc/init.d
	$(INSTALL_BIN) $(CURDIR)/files/wellboard.init $(1)/etc/init.d/wellboard

	$(INSTALL_DIR) $(1)/etc/uci-defaults
	$(INSTALL_BIN) $(CURDIR)/files/uci-defaults.sh $(1)/etc/uci-defaults/99_wellboard

	$(INSTALL_DIR) $(1)/lib/upgrade/keep.d
	$(INSTALL_DATA) $(CURDIR)/files/keep.d/wellboard $(1)/lib/upgrade/keep.d/wellboard
endef

$(eval $(call BuildPackage,wellboard))
