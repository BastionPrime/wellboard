package geodata_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	_ "github.com/metacubex/mihomo/component/geodata/standard"
	"google.golang.org/protobuf/proto"
)

func storeFixture(t testing.TB, root string, m proto.Message) string {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	key := fmt.Sprintf("%x", sha256.Sum256(b))
	if err := os.WriteFile(filepath.Join(root, key), b, 0600); err != nil {
		t.Fatal(err)
	}
	return key
}

func geoFixture(t testing.TB, root string, lists, size int) (geodata.Snapshot, []string) {
	t.Helper()
	ip, site := &router.GeoIPList{}, &router.GeoSiteList{}
	var names []string
	for i := 0; i < lists; i++ {
		name := fmt.Sprintf("Zone%d", i)
		names = append(names, name)
		a, b := &router.GeoIP{CountryCode: name}, &router.GeoSite{CountryCode: name}
		for j := 0; j < size; j++ {
			a.Cidr = append(a.Cidr, &router.CIDR{Ip: []byte{10, byte(i), byte(j >> 8), byte(j)}, Prefix: 32})
			b.Domain = append(b.Domain, &router.Domain{Type: router.Domain_Full, Value: fmt.Sprintf("site%d-%d.invalid", i, j), Attribute: []*router.Domain_Attribute{{Key: "fixture"}}})
		}
		ip.Entry = append(ip.Entry, a)
		site.Entry = append(site.Entry, b)
	}
	return geodata.Snapshot{IP: storeFixture(t, root, ip), Site: storeFixture(t, root, site)}, names
}

func TestGeoSnapshotIndex(t *testing.T) {
	root := t.TempDir()
	pins, _ := geoFixture(t, root, 3, 5)
	loader, err := geodata.GetGeoDataLoader("standard")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{5, 1, 5} {
		set := pins
		if n == 1 {
			set, _ = geoFixture(t, root, 3, n)
		}
		func() {
			finish, err := geodata.BeginSnapshot(root, &set)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			sites, err := loader.LoadGeoSite("ZONE2")
			if err != nil || len(sites) != n || sites[0].Value != "site2-0.invalid" || sites[0].Attribute[0].Key != "fixture" {
				t.Fatal("wrong sites", err)
			}
			ips, err := loader.LoadGeoIP("zone1")
			if err != nil || len(ips) != n || ips[0].Ip[1] != 1 || ips[0].Prefix != 32 {
				t.Fatal("wrong addresses", err)
			}
			sites[0].Attribute[0].Key = "changed"
			ips[0].Ip[1] = 77
			freshSites, se := loader.LoadGeoSite("Zone2")
			freshIPs, ie := loader.LoadGeoIP("Zone1")
			if se != nil || ie != nil || freshSites[0].Attribute[0].Key != "fixture" || freshIPs[0].Ip[1] != 1 {
				t.Fatal("loader exposed mutable snapshot records")
			}
			if _, err = loader.LoadGeoSite("missing"); err == nil {
				t.Fatal("missing domain category resolved")
			}
			if _, err = loader.LoadGeoIP("missing"); err == nil {
				t.Fatal("missing address category resolved")
			}
		}()
	}
}

func BenchmarkManagedGeoSnapshot(b *testing.B) {
	root := b.TempDir()
	pins, names := geoFixture(b, root, 24, 512)
	loader, err := geodata.GetGeoDataLoader("standard")
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		finish, err := geodata.BeginSnapshot(root, &pins)
		if err != nil {
			b.Fatal(err)
		}
		for _, name := range names {
			ips, err := loader.LoadGeoIP(name)
			if err != nil || len(ips) != 512 {
				finish()
				b.Fatal("missing addresses", err)
			}
			sites, err := loader.LoadGeoSite(name)
			if err != nil || len(sites) != 512 {
				finish()
				b.Fatal("missing domains", err)
			}
		}
		finish()
	}
}

func TestGeoSnapshotRejectInvalidIndex(t *testing.T) {
	root := t.TempDir()
	pins, _ := geoFixture(t, root, 1, 1)
	bad := []byte{10, 12, 10, 2, 65, 66}
	broken := fmt.Sprintf("%x", sha256.Sum256(bad))
	if err := os.WriteFile(filepath.Join(root, broken), bad, 0600); err != nil {
		t.Fatal(err)
	}
	duplicate := storeFixture(t, root, &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "Tag"}, {CountryCode: "TAG"}}})
	missing := storeFixture(t, root, &router.GeoIPList{Entry: []*router.GeoIP{{Cidr: []*router.CIDR{{Prefix: 1}}}}})
	for _, invalid := range []geodata.Snapshot{{Site: duplicate}, {IP: missing}, {IP: broken}, {IP: pins.IP, Site: broken}} {
		if finish, err := geodata.BeginSnapshot(root, &invalid); err == nil {
			finish()
			t.Fatal("malformed or ambiguous snapshot accepted")
		}
		finish, err := geodata.BeginSnapshot(root, &pins)
		if err != nil {
			t.Fatal("invalid snapshot poisoned the next parse", err)
		}
		finish()
	}
}
