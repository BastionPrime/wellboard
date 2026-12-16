package config_test

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	"github.com/metacubex/mihomo/config"
	C "github.com/metacubex/mihomo/constant"
	"google.golang.org/protobuf/proto"
)

func TestManagedGeoRevision(t *testing.T) {
	dir := t.TempDir()
	prev := geodata.GeodataMode()
	C.SetManagedGeoDir(dir)
	geodata.SetGeodataMode(true)
	t.Cleanup(func() {
		geodata.ClearGeoSiteCache()
		geodata.ClearGeoIPCache()
		C.SetManagedGeoDir("")
		geodata.SetGeodataMode(prev)
	})
	replace := func(name string, v proto.Message) {
		t.Helper()
		b, err := proto.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, name)
		if err = os.WriteFile(path+".new", b, 0600); err != nil {
			t.Fatal(err)
		}
		if err = os.Rename(path+".new", path); err != nil {
			t.Fatal(err)
		}
	}
	install := func(host string, octet byte) {
		replace("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: host}}}}})
		replace("GeoIP.dat", &router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "DE", Cidr: []*router.CIDR{{Ip: []byte{192, 0, octet, 0}, Prefix: 24}}}}})
	}
	data := []byte(`{"rules":["GEOSITE,media,DIRECT","GEOIP,DE,DIRECT","MATCH,REJECT"],"wellboard-routes":[{"rule_id":"site"},{"rule_id":"ip"},{"rule_id":"default"}],"bindings":{},"proxies":[]}`)
	compile := func(rev uint64) (*config.Config, error) {
		m := config.CoreConfig{ProfileID: "lab", Revision: rev, SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RuleIDs: []string{"site", "ip", "default"}}
		return m.Compile(data)
	}
	check := func(c *config.Config, host, ip string, want bool) {
		t.Helper()
		for i := 0; i < 2; i++ {
			md := &C.Metadata{Host: host, DstIP: netip.MustParseAddr(ip)}
			ok, _ := c.Rules[i].Match(md, C.RuleMatchHelper{})
			if ok != want {
				t.Errorf("rule %d, %s %s: got %t want %t", i, host, ip, ok, want)
			}
		}
	}
	install("one.test", 2)
	old, err := compile(1)
	if err != nil {
		t.Fatal(err)
	}
	check(old, "one.test", "192.0.2.1", true)
	install("two.test", 3)
	next, err := compile(2)
	if err != nil {
		t.Fatal(err)
	}
	check(next, "two.test", "192.0.3.1", true)
	check(next, "one.test", "192.0.2.1", false)
	check(old, "one.test", "192.0.2.1", true)
	check(old, "two.test", "192.0.3.1", false)
	replace("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "OTHER"}}})
	if _, err = compile(3); err == nil {
		t.Error("accepted missing category")
	}
	check(next, "two.test", "192.0.3.1", true)
}
