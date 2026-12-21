package profilecmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/model"
)

func TestInventory104OfflineCompiler(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "old")
	out := filepath.Join(root, "new")
	if os.Chmod(root, 0700) != nil || os.Mkdir(src, 0700) != nil {
		t.Fatal("setup")
	}
	snapshot := filepath.Join(root, "snapshot")
	raw := `{"version":3,"sources":[{"id":"manual","kind":"manual"}],"servers":[{"id":"a","name":"A","type":"ss","source_id":"manual","raw":{"name":"A","type":"ss","port":"443","server":"192.0.2.1","cipher":"aes-128-gcm","password":"private-fixture"}}],"groups":[{"id":"top","name":"Top","type":"fallback","members":["child"]},{"id":"child","name":"Child","type":"fallback","members":["a"]}],"settings":{"default_policy":{"type":"group","id":"top"}},"routes":[{"id":"z","name":"Disabled","enabled":false,"order":0,"conditions":[{"type":"domain","value":"skip.invalid"}],"target":{"type":"reject"}},{"id":"a_rule","name":"Private","enabled":true,"order":0,"conditions":[{"type":"domain-suffix","value":"zone.invalid"},{"type":"dst-port","value":"8443"}],"target":{"type":"server","id":"a"},"on_unavailable":"direct"}]}`
	for name, body := range map[string]string{"state.json": raw, "hwid": "synthetic-hwid-104\n" + strings.Repeat("ab", 32) + "\n"} {
		if err := os.WriteFile(filepath.Join(src, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run := func(code int, args ...string) {
		t.Helper()
		var buf bytes.Buffer
		if cli.Run(args, strings.NewReader("test-only-passphrase\n"), &buf, "/nonexistent") != code || strings.Contains(buf.String(), "private-fixture") {
			t.Fatal("unexpected CLI result", args[0])
		}
	}
	run(0, "migrate104-backup", src, snapshot)
	run(0, "migrate104-inventory", snapshot, out)
	run(1, "migrate104-inventory", snapshot, out)
	data := read(t, filepath.Join(out, "inventory.json"))
	var p model.Profile
	if !model.StrictJSON(data, &p) || len(p.Servers) != 1 || p.Servers[0].SubscriptionID != "" || p.DefaultAction.Kind != "BLOCK" {
		t.Fatal("manual conversion")
	}
	p.DefaultAction = model.RouteAction{Kind: "GROUP", TargetID: "top"}
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	h, _ := fixture(t)
	h.current = filepath.Join(out, "sources")
	h.vault = filepath.Join(out, "profiles")
	if err = h.run("validate", bytes.NewReader(data), io.Discard); err != nil {
		t.Fatal(err)
	}
	routes := filepath.Join(root, "routes")
	run(0, "migrate104-routes", snapshot, routes)
	rawRoutes := read(t, filepath.Join(routes, "routes.json"))
	var got model.Profile
	if !model.StrictJSON(rawRoutes, &got) || got.Validate() != nil || len(got.Rules) != 2 || got.Rules[0].ID != "a_rule" || got.Rules[0].Failure.Kind != "DIRECT" || got.Rules[1].Enabled || got.DefaultAction.TargetID != "top" {
		t.Fatal("route conversion")
	}
	hr := h
	hr.current = filepath.Join(routes, "sources")
	hr.vault = filepath.Join(routes, "profiles")
	if err = hr.run("validate", bytes.NewReader(rawRoutes), io.Discard); err != nil {
		t.Fatal(err)
	}
	if err = os.Remove(filepath.Join(h.current, "proxies", p.Servers[0].SecretRef)); err != nil {
		t.Fatal(err)
	}
	if h.run("validate", bytes.NewReader(data), io.Discard) == nil {
		t.Fatal("proxy file not consulted")
	}
}

func TestInventory104SubscriptionSwitch(t *testing.T) {
	h, _ := fixture(t)
	if err := os.Mkdir(filepath.Join(h.current, "proxies"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"a", "b", "c"} {
		write(t, filepath.Join(h.current, "proxies", id), `{"type":"ss","server":"192.0.2.1","port":443,"cipher":"aes-128-gcm","password":"fixture"}`)
	}
	p := model.Profile{ID: "p", SchemaVersion: 1, Revision: 1,
		Subscriptions: []model.Subscription{{ID: "sub", Name: "Feed", URLRef: "feed"}},
		Servers:       []model.ProfileServer{{ID: "a", Name: "A", Type: "ss", SecretRef: "a", SubscriptionID: "sub"}, {ID: "b", Name: "B", Type: "ss", SecretRef: "b"}, {ID: "c", Name: "C", Type: "ss", SecretRef: "c", SubscriptionID: "sub", Disabled: true}},
		ServerGroups:  []model.ServerGroup{{ID: "grp", Name: "Pool", Strategy: "fallback", ServerIDs: []string{"c", "a", "b"}}}, DefaultAction: model.RouteAction{Kind: "GROUP", TargetID: "grp"}}
	for _, enabled := range []bool{false, true, false} {
		p.Subscriptions[0].Enabled = enabled
		data, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		var output struct {
			Sources map[string]string `json:"sources"`
		}
		if json.Unmarshal(call(t, h, "resolve", data, true), &output) != nil || output.Sources["c"] != "" || (output.Sources["a"] != "") != enabled || (!enabled && output.Sources["b"] == "") {
			t.Fatalf("server selection with subscription enabled=%v", enabled)
		}
	}
}
