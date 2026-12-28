package profilecmd

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func preparedFixture(t testing.TB, networks, domains int) (helper, model.Profile, apply.Plan) {
	t.Helper()
	h := helper{current: t.TempDir(), vault: t.TempDir(), artifacts: t.TempDir(), leases: filepath.Join(t.TempDir(), "leases")}
	if err := os.WriteFile(h.leases, nil, 0600); err != nil {
		t.Fatal(err)
	}
	oldMode, oldLevel := geodata.GeodataMode(), log.Level()
	configureGeo(h.current)
	t.Cleanup(func() {
		geodata.ClearGeoIPCache()
		geodata.ClearGeoSiteCache()
		C.SetManagedGeoDir("")
		geodata.SetGeodataMode(oldMode)
		log.SetLevel(oldLevel)
	})
	p := model.Profile{ID: "test", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}}
	var ips router.GeoIPList
	var sites router.GeoSiteList
	for i := 0; i < 7; i++ {
		name := fmt.Sprintf("TAG-%d", i)
		group := &router.GeoIP{CountryCode: name}
		site := &router.GeoSite{CountryCode: name}
		for j := i; j < networks; j += 7 {
			group.Cidr = append(group.Cidr, &router.CIDR{Ip: []byte{10, byte(i), byte(j / 7 >> 8), byte(j / 7)}, Prefix: 32})
		}
		for j := i; j < domains; j += 7 {
			site.Domain = append(site.Domain, &router.Domain{Type: router.Domain_Full, Value: fmt.Sprintf("d%d.invalid", j)})
		}
		ips.Entry = append(ips.Entry, group)
		sites.Entry = append(sites.Entry, site)
		p.Rules = append(p.Rules, model.Rule{ID: name, Name: name, Enabled: true, Priority: i + 1, Action: model.RouteAction{Kind: "DIRECT"}, Failure: model.FailurePolicy{Kind: "BLOCK"}, Condition: &model.Condition{Op: "AND", Children: []model.Condition{{Op: "geoip", Value: name}, {Op: "geosite", Value: name}}}})
	}
	for name, data := range map[string]proto.Message{"GeoIP.dat": &ips, "GeoSite.dat": &sites} {
		b, err := proto.Marshal(data)
		if err != nil || os.WriteFile(filepath.Join(h.current, name), b, 0600) != nil {
			t.Fatal("category fixture", err)
		}
	}
	raw, err := json.Marshal(p)
	if err != nil || !model.StrictJSON(raw, &p) || !p.Standalone() {
		t.Fatal("profile fixture")
	}
	pins, err := h.resolve(p)
	if err != nil {
		t.Fatal(err)
	}
	return h, p, apply.Plan{Profile: raw, Sources: pins}
}

func prepareAndCheck(t testing.TB, h helper, p model.Profile, plan apply.Plan) (artifacts, []byte) {
	t.Helper()
	c, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	if h.geo != nil && h.geo.prepared == nil {
		t.Fatal("missing prepared snapshot")
	}
	a, body, err := h.project(p, c, plan.Sources)
	if err != nil {
		t.Fatal(err)
	}
	if err = h.check(a, body); err != nil || h.geo != nil && h.geo.prepared != nil {
		t.Fatal("snapshot check", err)
	}
	return a, body
}

func TestPreparedProfileConsistency(t *testing.T) {
	h, p, plan := preparedFixture(t, 70, 70)
	original, expected := prepareAndCheck(t, h, p, plan)
	h.geo = new(requestGeo)
	a, body := prepareAndCheck(t, h, p, plan)
	if !bytes.Equal(body, expected) || !reflect.DeepEqual(a, original) {
		t.Fatal("manifest changed")
	}
	wire := encode(t, plan)
	var reply artifacts
	if json.Unmarshal(call(t, h, "compile", wire, true), &reply) != nil || !reflect.DeepEqual(a, reply) {
		t.Fatal("CLI output changed")
	}
	call(t, h, "probe", wire, true)
	call(t, h, "validate", plan.Profile, true)
	c, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, ip, want string }{{"d0.invalid", "10.0.0.0", "DIRECT"}, {"d0.invalid", "10.1.0.0", "BLOCK"}, {"d1.invalid", "10.1.0.0", "DIRECT"}, {"other.invalid", "10.0.0.0", "BLOCK"}} {
		if got := c.Simulate(routing.Flow{Domain: tc.host, IP: netip.MustParseAddr(tc.ip), Protocol: "tcp", DstPort: 443}).Action.Kind; got != tc.want {
			t.Fatal(tc, got)
		}
	}
	for _, k := range []string{ipPin, sitePin} {
		path := filepath.Join(h.vault, plan.Sources[k])
		original := read(t, path)
		if _, err = h.compile(p, plan); err != nil {
			t.Fatal(err)
		}
		write(t, path, "changed")
		if err := h.check(a, body); err == nil || h.geo.prepared != nil {
			t.Fatal("accepted modified pin")
		}
		write(t, path, string(original))
	}
	for _, bad := range []string{"tag-missing", "tag-0"} {
		if _, err = h.compile(p, plan); err != nil {
			t.Fatal(err)
		}
		var config coreArtifact
		if json.Unmarshal(body, &config) != nil {
			t.Fatal("artifact fixture")
		}
		if bad == "tag-missing" {
			config.Rules[0] = "GEOSITE," + bad + ",DIRECT"
		} else {
			config.Geo.IP, config.Geo.Site = config.Geo.Site, config.Geo.IP
		}
		raw := encode(t, config)
		changed := a
		changed.Core.ConfigRef = store.Digest(raw)
		changed.Core.SHA256 = changed.Core.ConfigRef
		if h.check(changed, raw) == nil {
			t.Fatal("accepted mismatched rule or snapshot")
		}
	}
	var group router.GeoIPList
	if proto.Unmarshal(read(t, filepath.Join(h.vault, plan.Sources[ipPin])), &group) != nil {
		t.Fatal("IP fixture")
	}
	var duplicate []byte
	for i, x := range group.Entry {
		item, err := proto.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			item = protowire.AppendTag(item, 1, protowire.BytesType)
			item = protowire.AppendString(item, x.CountryCode)
		}
		duplicate = protowire.AppendTag(duplicate, 1, protowire.BytesType)
		duplicate = protowire.AppendBytes(duplicate, item)
	}
	key := store.Digest(duplicate)
	write(t, filepath.Join(h.vault, key), string(duplicate))
	plan.Sources[ipPin] = key
	if _, err = h.compile(p, plan); err == nil || h.geo.prepared != nil {
		t.Fatal("accepted duplicate category name field")
	}
}

func BenchmarkPreparedProfile(b *testing.B) {
	h, p, plan := preparedFixture(b, 146127, 75802)
	for _, mode := range []string{"separate", "prepared"} {
		b.Run(mode, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				local := h
				if mode == "prepared" {
					local.geo = new(requestGeo)
				}
				prepareAndCheck(b, local, p, plan)
			}
		})
	}
}
