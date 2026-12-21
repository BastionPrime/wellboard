package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	geo "github.com/metacubex/mihomo/component/geodata"
	"github.com/metacubex/mihomo/component/geodata/router"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
	"google.golang.org/protobuf/proto"
)

func TestGeo104Initial(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "old")
	dest := filepath.Join(root, "candidate")
	archive := filepath.Join(root, "archive")
	dir := filepath.Join(root, "geo")
	if os.Chmod(root, 0700) != nil || os.Mkdir(src, 0700) != nil || os.Mkdir(dir, 0700) != nil {
		t.Fatal("fixture")
	}
	raw := `{"version":3,"settings":{"default_policy":{"type":"direct"}},"routes":[{"id":"geo","name":"Geo","enabled":true,"conditions":[{"type":"geoip","value":"nl"},{"type":"geosite","value":"Media"}],"target":{"type":"reject"}}]}`
	pass := "synthetic-test-secret"
	for name, data := range map[string]string{"state.json": raw, "hwid": "synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := migration.Backup104(src, archive, []byte(pass)); err != nil {
		t.Fatal(err)
	}
	h, _ := fixture(t)
	oldMode, oldLevel := geo.GeodataMode(), log.Level()
	configureGeo(h.current)
	t.Cleanup(func() {
		geo.ClearGeoIPCache()
		geo.ClearGeoSiteCache()
		C.SetManagedGeoDir("")
		geo.SetGeodataMode(oldMode)
		log.SetLevel(oldLevel)
	})
	inspect := func(context.Context) (setupPreview, error) {
		return setupPreview{LAN: "br-lan", WAN: "wan", Port: 7893, IPv6: true, tables: [2]int{11, 12}}, nil
	}
	run := func(code int, flags ...string) {
		t.Helper()
		var out bytes.Buffer
		checks := 0
		check := func(context.Context, string) error { checks++; return nil }
		args := append([]string{"migrate104-initial", archive, dest}, flags...)
		rc := h.runInitial(args, strings.NewReader(pass+"\n"), &out, inspect, check)
		if rc != code || checks != 1-code || strings.Contains(out.String(), root) || strings.Contains(out.String(), pass) {
			t.Fatalf("rc=%d checks=%d", rc, checks)
		}
		if code != 0 {
			if _, err := os.Lstat(dest); !os.IsNotExist(err) {
				t.Fatal("partially published")
			}
			if leftovers, _ := filepath.Glob(filepath.Join(root, ".restore104-*")); len(leftovers) != 0 {
				t.Fatal("temporary files")
			}
		}
	}
	put := func(name string, v proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(dir, name), b, 0600); err != nil {
			t.Fatal(err)
		}
		return b
	}
	ip := put("geoip.dat", &router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "NL", Cidr: []*router.CIDR{{Ip: []byte{192, 0, 2, 0}, Prefix: 24}}}, {CountryCode: "EXCLUDED"}}})
	run(1)
	run(1, "--geo-dir", "relative")
	run(1, "--geo-dir", dir)
	put("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "OTHER"}}})
	run(1, "--geo-dir", dir)
	site := put("GeoSite.dat", &router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "one.invalid"}}}, {CountryCode: "EXCLUDED"}}})
	run(0, "--geo-dir", dir)
	if !bytes.Equal(read(t, filepath.Join(dir, "geoip.dat")), ip) || !bytes.Equal(read(t, filepath.Join(dir, "GeoSite.dat")), site) {
		t.Fatal("original changed")
	}
	h.current = filepath.Join(dest, "sources")
	h.vault = filepath.Join(dest, "profiles")
	for _, name := range []string{"GeoIP.dat", "GeoSite.dat"} {
		path := filepath.Join(h.current, name)
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm() != 0600 || bytes.Contains(read(t, path), []byte("EXCLUDED")) {
			t.Fatal("invalid snapshot", name)
		}
	}
	if err := os.Rename(dir, dir+"-offline"); err != nil {
		t.Fatal(err)
	}
	b := read(t, filepath.Join(dest, "baseline.json"))
	p, err := cli.ReadProfile(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var plan apply.Plan
	if json.Unmarshal(call(t, h, "resolve", b, true), &plan) != nil || len(plan.Sources) != 2 || plan.Sources[ipPin] == "" || plan.Sources[sitePin] == "" {
		t.Fatal("missing pin")
	}
	plan.Profile = b
	cfg, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ host, addr, want string }{{"one.invalid", "198.51.100.1", "BLOCK"}, {"sub.one.invalid", "198.51.100.1", "DIRECT"}, {"other.invalid", "192.0.2.1", "BLOCK"}} {
		if d := cfg.Simulate(routing.Flow{Domain: tc.host, IP: netip.MustParseAddr(tc.addr), Protocol: "tcp", DstPort: 443}); d.Action.Kind != tc.want {
			t.Fatal(tc, d.Action.Kind)
		}
	}
	v := store.Vault{Root: h.vault}
	if err = apply.NewSafe(v, bootstrap104{h: h, healthy: true}, 0).Bootstrap(apply.Change{Plan: plan}, 1); err != nil {
		t.Fatal(err)
	}
	j, err := v.Read()
	if err != nil || len(j.History) != 1 {
		t.Fatal("no journal")
	}
	saved, err := v.Profile(j.History[0])
	if err != nil {
		t.Fatal(err)
	}
	restart := encode(t, apply.Plan{Profile: saved, Sources: j.History[0].Sources})
	if err = os.Rename(h.current, h.current+"-offline"); err != nil {
		t.Fatal(err)
	}
	call(t, h, "probe", restart, true)
	if err = os.WriteFile(filepath.Join(h.vault, plan.Sources[sitePin]), []byte("tampered"), 0600); err != nil {
		t.Fatal(err)
	}
	call(t, h, "probe", restart, false)
}

func TestGeo104UnsafePaths(t *testing.T) {
	p := model.Profile{Rules: []model.Rule{{Enabled: true, Condition: &model.Condition{Op: "geosite", Value: "media"}}}}
	dir := t.TempDir()
	dest := t.TempDir()
	data, err := proto.Marshal(&router.GeoSiteList{Entry: []*router.GeoSite{{CountryCode: "MEDIA", Domain: []*router.Domain{{Type: router.Domain_Full, Value: "one.invalid"}}}}})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "GeoSite.dat")
	other := filepath.Join(dir, "geosite.dat")
	if os.WriteFile(file, data, 0600) != nil || os.WriteFile(other, data, 0600) != nil {
		t.Fatal("fixture")
	}
	reject := func(src string) {
		t.Helper()
		if stageCategories104(src, dest, p) == nil {
			t.Fatal("unsafe source accepted")
		}
	}
	reject(dir)
	if os.Remove(other) != nil || os.Chmod(file, 0666) != nil {
		t.Fatal("permissions")
	}
	reject(dir)
	link := filepath.Join(t.TempDir(), "dir")
	if os.Chmod(file, 0600) != nil || os.Symlink(dir, link) != nil {
		t.Fatal("symlink")
	}
	reject(link)
	if os.Rename(file, file+".orig") != nil || os.Symlink(file+".orig", file) != nil {
		t.Fatal("symlink")
	}
	reject(dir)
}

func TestGeoSnapshotBeforeSwap104(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	profile := model.Profile{Rules: []model.Rule{{Enabled: true, Condition: &model.Condition{Op: "geoip", Value: "NL"}}, {Enabled: false, Condition: &model.Condition{Op: "geosite", Value: "absent"}}}}
	save := func(ip []byte) {
		b, err := proto.Marshal(&router.GeoIPList{Entry: []*router.GeoIP{{CountryCode: "NL", Cidr: []*router.CIDR{{Ip: ip, Prefix: 24}}}, {CountryCode: "EXCLUDED"}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "geoip.dat"), b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := captureGeo104(dir, profile); err == nil {
		t.Fatal("accepted missing file")
	}
	save([]byte{192, 0, 2, 1})
	if _, err := captureGeo104(dir, profile); err == nil {
		t.Fatal("accepted invalid prefix")
	}
	save([]byte{192, 0, 2, 0})
	snap, err := captureGeo104(dir, profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "geoip.dat")); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if snap.validate(profile) != nil || snap.write(dest) != nil {
		t.Fatal("snapshot required original file after capture")
	}
	if got := read(t, filepath.Join(dest, "GeoIP.dat")); !bytes.Equal(got, snap.ip) || bytes.Contains(got, []byte("EXCLUDED")) {
		t.Fatal("incorrect subset")
	}
	profile.Rules[0].Condition.Value = "DE"
	if snap.validate(profile) == nil {
		t.Fatal("accepted unpinned tag")
	}
}
