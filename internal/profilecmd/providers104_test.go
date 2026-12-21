package profilecmd

import (
	"encoding/json"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
)

func TestProvider104RouteDecisions(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "old")
	dest := filepath.Join(root, "out")
	archive := filepath.Join(root, "snapshot")
	if os.Chmod(root, 0700) != nil || os.MkdirAll(filepath.Join(src, "templates", "providers"), 0700) != nil {
		t.Fatal("setup")
	}
	state := `{"version":3,"settings":{"default_policy":{"type":"direct"}},
 "sources":[{"id":"manual","kind":"manual"}],"servers":[{"id":"s1","name":"A","type":"ss","source_id":"manual","raw":{"name":"A","type":"ss","port":443,"server":"192.0.2.1","cipher":"aes-128-gcm","password":"private-fixture"}}],
 "routes":[{"id":"blocked","name":"Blocked","enabled":true,"order":3,"providers":["ai"],"target":{"type":"reject"}},
 {"id":"vpn","name":"VPN","enabled":true,"order":1,"conditions":[{"type":"ip-cidr","value":"192.0.2.0/24"}],"providers":["custom"],"target":{"type":"server","id":"s1"}}]}`
	for file, value := range map[string]string{"state.json": state, "hwid": "synthetic-hwid-104\n" + strings.Repeat("ba", 32) + "\n", "templates/providers/custom.yaml": "payload: [exact.invalid, '+.zone.invalid']\n"} {
		if err := os.WriteFile(filepath.Join(src, file), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	pass := []byte("synthetic-104-password")
	if _, err := migration.Backup104(src, archive, pass); err != nil {
		t.Fatal(err)
	}
	if inv, err := migration.StageRoutes104(archive, dest, pass); err != nil || inv.Routes != 2 {
		t.Fatal("staging failed", err)
	}
	raw := read(t, filepath.Join(dest, "routes.json"))
	var p model.Profile
	if !model.StrictJSON(raw, &p) || len(p.RuleSources) != 2 || strings.Contains(string(raw), "exact.invalid") {
		t.Fatal("bad list references")
	}
	h, _ := fixture(t)
	h.current = filepath.Join(dest, "sources")
	h.vault = filepath.Join(dest, "profiles")
	for _, list := range p.RuleSources {
		st, err := os.Stat(filepath.Join(h.current, list.URLRef))
		if err != nil || st.Mode().Perm() != 0600 {
			t.Fatal("closed list unavailable")
		}
	}
	call(t, h, "validate", raw, true)
	var plan apply.Plan
	if json.Unmarshal(call(t, h, "resolve", raw, true), &plan) != nil || len(plan.Sources) != 3 {
		t.Fatal("missing pins")
	}
	plan.Profile = raw
	call(t, h, "probe", encode(t, plan), true)
	cfg, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ domain, ip, kind, rule, target string }{
		{"exact.invalid", "198.51.100.77", "SERVER", "vpn", "s1"}, {"child.exact.invalid", "198.51.100.77", "DIRECT", "", ""},
		{"zone.invalid", "198.51.100.77", "SERVER", "vpn", "s1"}, {"nested.child.zone.invalid", "198.51.100.77", "SERVER", "vpn", "s1"},
		{"notzone.invalid", "198.51.100.77", "DIRECT", "", ""}, {"openai.com", "198.51.100.77", "BLOCK", "blocked", ""},
		{"other.openai.com", "198.51.100.77", "DIRECT", "", ""}, {"outside.invalid", "192.0.2.88", "SERVER", "vpn", "s1"}, {"outside.invalid", "198.51.100.77", "DIRECT", "", ""},
	} {
		for _, proto := range []string{"tcp", "udp"} {
			r, err := predictRoute(&cfg, routing.Flow{Domain: row.domain, IP: netip.MustParseAddr(row.ip), Protocol: proto, DstPort: 443}, 4, p.Revision)
			if err != nil || r.Kind != row.kind || r.RuleID != row.rule || r.TargetID != row.target {
				t.Fatalf("%s %s got %s %s %s", row.domain, proto, r.Kind, r.RuleID, r.TargetID)
			}
		}
	}
	for _, row := range []struct{ dst, kind string }{{"child.exact.invalid", "BLOCK"}, {"exact.invalid", "SERVER"}, {"192.0.2.88", "SERVER"}} {
		q := c.Request{Destination: row.dst, Protocol: "tcp", Family: 4, Port: 443}
		data := call(t, h, "explain", encode(t, map[string]any{"plan": plan, "query": q}), true)
		var r c.Route
		if json.Unmarshal(data, &r) != nil || r.Kind != row.kind || r.RuleID != "vpn" || row.kind == "BLOCK" && len(r.Warnings) == 0 {
			t.Fatal("wrong diagnostic without DNS")
		}
	}
	if err := os.Remove(filepath.Join(h.current, p.RuleSources[0].URLRef)); err != nil {
		t.Fatal(err)
	}
	call(t, h, "validate", raw, false)
	call(t, h, "probe", encode(t, plan), true)
}
