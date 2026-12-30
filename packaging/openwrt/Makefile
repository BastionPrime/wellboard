include $(TOPDIR)/rules.mk

WB_ROOT ?= $(abspath $(realpath $(CURDIR))/../..)
PREBUILT_DIR ?= $(WB_ROOT)/.build
PKG_NAME:=wellboard
PKG_VERSION:=$(strip $(shell cat $(WB_ROOT)/VERSION))
PKG_RELEASE:=137
PKG_LICENSE:=GPL-3.0-only
PKG_MAINTAINER:=WellBoard project <dev@wellboard.local>

include $(INCLUDE_DIR)/package.mk

define Package/wellboard-core
  SECTION:=net
  CATEGORY:=Network
  TITLE:=WellBoard Client routing core
  CONFLICTS:=nikki nikki-mihomo
  EXTRA_DEPENDS:=$(if $(CONFIG_USE_APK),!nikki$(comma) !nikki-mihomo)
endef

define Package/wellboard
  SECTION:=net
  CATEGORY:=Network
  TITLE:=WellBoard Client Manager and UI
  DEPENDS:=+wellboard-core +ca-bundle +curl +rpcd +jq +flock +ip-full +nftables-json +kmod-nft-tproxy +kmod-nft-socket +kmod-inet-diag +firewall4 +kmod-nft-nat +uhttpd-mod-ubus +ucode +ucode-mod-uci
  EXTRA_DEPENDS:=wellboard-core (= $(PKG_VERSION)-r$(PKG_RELEASE))
endef

define Package/wellboard/conffiles
/etc/config/wellboard
endef

define Build/Prepare
	mkdir -p $(PKG_BUILD_DIR)
endef

define Build/Compile
endef

define Package/wellboard/install
	$(WB_ROOT)/scripts/stage-openwrt.sh wellboard $(1) $(PREBUILT_DIR)/wellboard-$(ARCH_PACKAGES) $(PREBUILT_DIR)/profile-$(ARCH_PACKAGES)
endef

define Package/wellboard-core/install
	$(WB_ROOT)/scripts/stage-openwrt.sh wellboard-core $(1) $(PREBUILT_DIR)/wellboard-core-$(ARCH_PACKAGES)
endef

$(eval $(call BuildPackage,wellboard-core))
$(eval $(call BuildPackage,wellboard))
