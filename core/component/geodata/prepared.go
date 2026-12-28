package geodata

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/metacubex/mihomo/component/geodata/router"
)

// PreparedSnapshot belongs to one compilation. Only matchers derived from the
// indexed bytes may be shared with the parser of that same generation.
type PreparedSnapshot struct {
	pins Snapshot
	data *snapshotData
}

func snapshotDigest(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func PrepareSnapshot(ip, site []byte, ipTags, siteTags []string) (*PreparedSnapshot, error) {
	s, err := indexSnapshot(ip, site)
	if err != nil {
		return nil, err
	}
	bad := errors.New("invalid managed category")
	s.ipMatchers = make(map[string]router.IPMatcher, len(ipTags))
	s.siteMatchers = make(map[string]router.DomainMatcher, len(siteTags))
	for _, tag := range ipTags {
		key := strings.ToLower(tag)
		entry := s.ip[key]
		if entry == nil || !strings.EqualFold(entry.CountryCode, key) || s.ipMatchers[key] != nil || !router.ValidIPCategory(entry) {
			return nil, bad
		}
		m, err := router.NewGeoIPMatcher(entry.Cidr)
		if err != nil {
			return nil, err
		}
		s.ipMatchers[key] = m
	}
	for _, tag := range siteTags {
		key := strings.ToLower(tag)
		entry := s.site[key]
		if entry == nil || !strings.EqualFold(entry.CountryCode, key) || s.siteMatchers[key] != nil || !router.ValidSiteCategory(entry) {
			return nil, bad
		}
		m, err := router.NewSuccinctMatcherGroup(entry.Domain)
		if err != nil {
			return nil, err
		}
		s.siteMatchers[key] = m
	}
	return &PreparedSnapshot{pins: Snapshot{IP: snapshotDigest(ip), Site: snapshotDigest(site)}, data: s}, nil
}

func (p *PreparedSnapshot) IPMatcher(tag string) router.IPMatcher {
	return p.data.ipMatchers[strings.ToLower(tag)]
}

func (p *PreparedSnapshot) SiteMatcher(tag string) router.DomainMatcher {
	return p.data.siteMatchers[strings.ToLower(tag)]
}
