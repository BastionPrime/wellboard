package geodata_test

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	"google.golang.org/protobuf/proto"
)

func TestPreparedSnapshotScope(t *testing.T) {
	root := t.TempDir()
	pins, _ := geoFixture(t, root, 2, 3)
	read := func(key string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, key))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	ip, site := read(pins.IP), read(pins.Site)
	prepared, err := geodata.PrepareSnapshot(ip, site, []string{"zone0"}, []string{"ZONE0"})
	if err != nil {
		t.Fatal(err)
	}
	ip[0], site[0] = 0xff, 0xff
	oldLoader, oldMatcher := geodata.LoaderName(), geodata.SiteMatcherName()
	geodata.SetLoader("standard")
	geodata.SetSiteMatcher("succinct")
	t.Cleanup(func() {
		geodata.SetLoader(oldLoader)
		geodata.SetSiteMatcher(oldMatcher)
	})
	addr := netip.MustParseAddr("10.0.0.2")
	check := func(pins geodata.Snapshot, cached *geodata.PreparedSnapshot, match bool) {
		t.Helper()
		finish, err := geodata.BeginPreparedSnapshot(root, &pins, cached)
		if err != nil {
			t.Fatal(err)
		}
		defer finish()
		a, err := geodata.LoadGeoIPMatcher("Zone0")
		if err != nil || a.Match(addr) != match || (a == prepared.IPMatcher("ZONE0")) != (cached != nil) {
			t.Fatal("wrong IP generation or reuse", err)
		}
		d, err := geodata.LoadGeoSiteMatcher("zone0")
		if err != nil || d.ApplyDomain("site0-2.invalid") != match || (d == prepared.SiteMatcher("Zone0")) != (cached != nil) {
			t.Fatal("wrong site generation or reuse", err)
		}
		neg, err := geodata.LoadGeoIPMatcher("!zone0")
		if err != nil || neg.Match(addr) == match {
			t.Fatal("lost IP inversion")
		}
		filtered, err := geodata.LoadGeoSiteMatcher("zone0@absent")
		if err != nil || filtered.ApplyDomain("site0-0.invalid") || filtered == d {
			t.Fatal("ignored attribute filter", err)
		}
		other, err := geodata.LoadGeoSiteMatcher("!zone1")
		if err != nil || other.ApplyDomain("site1-0.invalid") || !other.ApplyDomain("site0-0.invalid") {
			t.Fatal("unprepared category fallback failed", err)
		}
		if _, err := geodata.LoadGeoIPMatcher("missing"); err == nil {
			t.Fatal("unknown category resolved")
		}
	}
	check(pins, prepared, true)
	next, _ := geoFixture(t, root, 2, 1)
	check(next, nil, false)
	check(pins, nil, true)
	check(pins, prepared, true)
	reject := func(pins *geodata.Snapshot, prep *geodata.PreparedSnapshot) {
		t.Helper()
		if finish, err := geodata.BeginPreparedSnapshot(root, pins, prep); err == nil {
			finish()
			t.Fatal("accepted mismatched prepared data")
		}
	}
	reject(nil, prepared)
	reject(&pins, new(geodata.PreparedSnapshot))
	reject(&next, prepared)
	reject(&geodata.Snapshot{IP: pins.Site, Site: pins.IP}, prepared)
	reject(&geodata.Snapshot{IP: pins.IP, Site: next.Site}, prepared)
	for _, key := range []string{pins.IP, pins.Site} {
		path := filepath.Join(root, key)
		original := read(key)
		if err := os.WriteFile(path, []byte("modified"), 0600); err != nil {
			t.Fatal(err)
		}
		reject(&pins, prepared)
		if err := os.WriteFile(path, original, 0600); err != nil {
			t.Fatal(err)
		}
		if os.Rename(path, path+".original") != nil || os.Symlink(path+".original", path) != nil {
			t.Fatal("symlink fixture")
		}
		reject(&pins, prepared)
		if os.Remove(path) != nil || os.Rename(path+".original", path) != nil {
			t.Fatal("restore fixture")
		}
		check(pins, prepared, true)
	}
}

func TestPreparedSnapshotStrict(t *testing.T) {
	marshal := func(m proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	cidr := &router.CIDR{Ip: []byte{192, 0, 2, 0}, Prefix: 24}
	tags := []string{"unit"}
	for _, group := range []*router.GeoIP{
		{CountryCode: "unit"},
		{CountryCode: "unit", ReverseMatch: true, Cidr: []*router.CIDR{cidr}},
		{CountryCode: "unit", Cidr: []*router.CIDR{{Ip: []byte{10, 0, 0, 1}, Prefix: 8}}},
		{CountryCode: "unit", Cidr: []*router.CIDR{{Ip: cidr.Ip, Prefix: 33}}},
		{CountryCode: "unit", Cidr: []*router.CIDR{{Ip: netip.MustParseAddr("::ffff:192.0.2.0").AsSlice(), Prefix: 120}}},
		{CountryCode: "missing", Cidr: []*router.CIDR{cidr}},
	} {
		data := marshal(&router.GeoIPList{Entry: []*router.GeoIP{group}})
		if _, err := geodata.PrepareSnapshot(data, nil, tags, nil); err == nil {
			t.Fatal("accepted invalid IP data")
		}
	}
	for _, domain := range []*router.Domain{{Type: 99, Value: "a.invalid"}, {Type: router.Domain_Full}, {Type: router.Domain_Regex, Value: "["}} {
		data := marshal(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "unit", Domain: []*router.Domain{domain}}}})
		if _, err := geodata.PrepareSnapshot(nil, data, nil, tags); err == nil {
			t.Fatal("accepted invalid site data")
		}
	}
	good := marshal(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "unit", Cidr: []*router.CIDR{cidr}}}})
	for _, list := range [][]byte{append(append([]byte{}, good...), good...), good[:len(good)-1]} {
		if _, err := geodata.PrepareSnapshot(list, nil, tags, nil); err == nil {
			t.Fatal("accepted ambiguous index")
		}
	}
	if _, err := geodata.PrepareSnapshot(good, nil, []string{"UNIT", "unit"}, nil); err == nil {
		t.Fatal("accepted duplicate tag")
	}
}
