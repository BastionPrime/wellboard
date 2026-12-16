package config

import (
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"testing"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	C "github.com/metacubex/mihomo/constant"
	"google.golang.org/protobuf/proto"
)

func TestGeoSnapshotRollback(t *testing.T) {
	root := t.TempDir()
	prev := geodata.GeodataMode()
	geodata.SetGeodataMode(true)
	C.SetManagedGeoDir(t.TempDir())
	t.Cleanup(func() { C.SetManagedGeoDir(""); geodata.SetGeodataMode(prev) })
	save := func(v proto.Message) string {
		t.Helper()
		b, err := proto.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		key := fmt.Sprintf("%x", sha256.Sum256(b))
		if err = os.WriteFile(filepath.Join(root, key), b, 0600); err != nil {
			t.Fatal(err)
		}
		return key
	}
	makePins := func(host string, n byte) geodata.Snapshot {
		return geodata.Snapshot{
			Site: save(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: host}}}}}),
			IP:   save(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "DE", Cidr: []*router.CIDR{{Ip: []byte{192, 0, n, 0}, Prefix: 24}}}}})}
	}
	compile := func(rev uint64, pins geodata.Snapshot) (*Config, error) {
		b := []byte(fmt.Sprintf(`{"geo":{"site":%q,"ip":%q},"rules":["GEOSITE,media,DIRECT","GEOIP,DE,DIRECT","MATCH,REJECT"],"wellboard-routes":[{"rule_id":"site"},{"rule_id":"ip"},{"rule_id":"default"}],"bindings":{},"proxies":[]}`, pins.Site, pins.IP))
		m := CoreConfig{ProfileID: "lab", Revision: rev, SHA256: fmt.Sprintf("%x", sha256.Sum256(b)), RuleIDs: []string{"site", "ip", "default"}}
		return m.compileWithVault(b, root)
	}
	first, second := makePins("old.test", 2), makePins("new.test", 3)
	var configs []*Config
	for i, pins := range []geodata.Snapshot{first, second, first} {
		c, err := compile(uint64(i+1), pins)
		if err != nil {
			t.Fatal(err)
		}
		configs = append(configs, c)
	}
	if err := os.WriteFile(filepath.Join(root, first.Site), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := compile(4, first); err == nil {
		t.Fatal("corruption ignored")
	}
	for i, c := range configs {
		for j, host := range []string{"old.test", "new.test"} {
			for _, r := range c.Rules[:2] {
				md := &C.Metadata{Host: host, DstIP: netip.AddrFrom4([4]byte{192, 0, byte(2 + j), 1})}
				ok, _ := r.Match(md, C.RuleMatchHelper{})
				if ok != (i%2 == j) {
					t.Errorf("revision %d host %s: %v", i+1, host, ok)
				}
			}
		}
	}
}
