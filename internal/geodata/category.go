package geodata

import (
	"errors"
	"net/netip"
	"sort"
	"strings"

	"github.com/metacubex/mihomo/component/geodata/router"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

var errCategory = errors.New("geodata: invalid or ambiguous category")

func categoryRecord(dat []byte, tag string) ([]byte, error) {
	entries, err := selectedRecords(dat, []string{tag})
	if err != nil {
		return nil, err
	}
	return entries[strings.ToLower(tag)], nil
}

// Snapshot keeps the original protobuf records, including attributes, in a
// stable order so equivalent selections share one content-addressed object.
func Snapshot(dat []byte, tags []string) ([]byte, error) {
	entries, err := selectedRecords(dat, tags)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	var out []byte
	for _, name := range names {
		out = protowire.AppendTag(out, 1, protowire.BytesType)
		out = protowire.AppendBytes(out, entries[name])
	}
	return out, nil
}

func selectedRecords(dat []byte, tags []string) (map[string][]byte, error) {
	if len(tags) == 0 {
		return nil, ErrInvalidTag
	}
	entries := make(map[string][]byte, len(tags))
	for _, tag := range tags {
		if !validTag(tag) {
			return nil, ErrInvalidTag
		}
		entries[strings.ToLower(tag)] = nil
	}
	for len(dat) > 0 {
		num, typ, n := protowire.ConsumeTag(dat)
		if n < 0 || num != 1 || typ != protowire.BytesType {
			return nil, errCategory
		}
		entry, size := protowire.ConsumeBytes(dat[n:])
		if size < 0 {
			return nil, errCategory
		}
		dat = dat[n+size:]
		var name string
		for fields := entry; len(fields) > 0; {
			id, t, k := protowire.ConsumeTag(fields)
			if k < 0 {
				return nil, errCategory
			}
			fields = fields[k:]
			if id == 1 {
				if name != "" || t != protowire.BytesType {
					return nil, errCategory
				}
				v, l := protowire.ConsumeBytes(fields)
				if l < 0 || len(v) == 0 {
					return nil, errCategory
				}
				name = string(v)
				fields = fields[l:]
				continue
			}
			l := protowire.ConsumeFieldValue(id, t, fields)
			if l < 0 {
				return nil, errCategory
			}
			fields = fields[l:]
		}
		if name == "" {
			return nil, errCategory
		}
		key := strings.ToLower(name)
		if prev, needed := entries[key]; needed {
			if prev != nil {
				return nil, errCategory
			}
			entries[key] = entry
		}
	}
	for _, entry := range entries {
		if entry == nil {
			return nil, ErrBadTag
		}
	}
	return entries, nil
}

func SiteMatcher(dat []byte, tag string) (router.DomainMatcher, error) {
	raw, err := categoryRecord(dat, tag)
	if err != nil {
		return nil, err
	}
	var site router.GeoSite
	if proto.Unmarshal(raw, &site) != nil || len(site.Domain) == 0 {
		return nil, errCategory
	}
	for _, d := range site.Domain {
		if d.Value == "" || d.Type < router.Domain_Plain || d.Type > router.Domain_Full {
			return nil, errCategory
		}
	}
	return router.NewSuccinctMatcherGroup(site.Domain)
}

func IPMatcher(dat []byte, tag string) (router.IPMatcher, error) {
	raw, err := categoryRecord(dat, tag)
	if err != nil {
		return nil, err
	}
	var group router.GeoIP
	if proto.Unmarshal(raw, &group) != nil || len(group.Cidr) == 0 || group.ReverseMatch {
		return nil, errCategory
	}
	for _, c := range group.Cidr {
		a, ok := netip.AddrFromSlice(c.Ip)
		if !ok || a.Is4In6() || c.Prefix > uint32(a.BitLen()) {
			return nil, errCategory
		}
		if p := netip.PrefixFrom(a, int(c.Prefix)); p != p.Masked() {
			return nil, errCategory
		}
	}
	return router.NewGeoIPMatcher(group.Cidr)
}
