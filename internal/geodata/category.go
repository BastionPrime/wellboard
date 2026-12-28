package geodata

import (
	"errors"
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

func uniqueRecords(dat []byte, tags []string) (map[string][]byte, error) {
	entries, err := selectedRecords(dat, tags)
	if err != nil {
		return nil, err
	}
	if len(entries) != len(tags) {
		return nil, errCategory
	}
	return entries, nil
}

// CheckCategoryTags enforces the wire format before protobuf decoding can
// collapse duplicate name fields or ignore unknown top-level records.
func CheckCategoryTags(dat []byte, tags []string) error {
	_, err := uniqueRecords(dat, tags)
	return err
}

func visitMatchers[T any](dat []byte, tags []string, build func([]byte) (T, error), visit func(string, T)) error {
	entries, err := uniqueRecords(dat, tags)
	if err != nil {
		return err
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		m, err := build(entries[name])
		if err != nil {
			return err
		}
		if visit != nil {
			visit(name, m)
		}
	}
	return nil
}

// VisitSiteMatchers visits lowercase tags in sorted order. A nil visitor still
// builds and validates every matcher. Discard visited results on error.
func VisitSiteMatchers(dat []byte, tags []string, visit func(string, router.DomainMatcher)) error {
	return visitMatchers(dat, tags, siteMatcher, visit)
}

// VisitIPMatchers follows the same contract as VisitSiteMatchers.
func VisitIPMatchers(dat []byte, tags []string, visit func(string, router.IPMatcher)) error {
	return visitMatchers(dat, tags, ipMatcher, visit)
}

func SiteMatcher(dat []byte, tag string) (router.DomainMatcher, error) {
	raw, err := categoryRecord(dat, tag)
	if err != nil {
		return nil, err
	}
	return siteMatcher(raw)
}

func siteMatcher(raw []byte) (router.DomainMatcher, error) {
	var site router.GeoSite
	if proto.Unmarshal(raw, &site) != nil || !router.ValidSiteCategory(&site) {
		return nil, errCategory
	}
	return router.NewSuccinctMatcherGroup(site.Domain)
}

func IPMatcher(dat []byte, tag string) (router.IPMatcher, error) {
	raw, err := categoryRecord(dat, tag)
	if err != nil {
		return nil, err
	}
	return ipMatcher(raw)
}

func ipMatcher(raw []byte) (router.IPMatcher, error) {
	var group router.GeoIP
	if proto.Unmarshal(raw, &group) != nil || !router.ValidIPCategory(&group) {
		return nil, errCategory
	}
	return router.NewGeoIPMatcher(group.Cidr)
}
