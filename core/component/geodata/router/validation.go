package router

import "net/netip"

func ValidSiteCategory(site *GeoSite) bool {
	if len(site.GetDomain()) == 0 {
		return false
	}
	for _, d := range site.Domain {
		if d.GetValue() == "" || d.Type < Domain_Plain || d.Type > Domain_Full {
			return false
		}
	}
	return true
}

func ValidIPCategory(group *GeoIP) bool {
	if len(group.GetCidr()) == 0 || group.ReverseMatch {
		return false
	}
	for _, c := range group.Cidr {
		a, ok := netip.AddrFromSlice(c.GetIp())
		if !ok || a.Is4In6() || c.Prefix > uint32(a.BitLen()) {
			return false
		}
		if p := netip.PrefixFrom(a, int(c.Prefix)); p != p.Masked() {
			return false
		}
	}
	return true
}
