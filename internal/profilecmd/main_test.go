package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
)

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func write(t *testing.T, path, s string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(s), 0600); e != nil {
		t.Fatal(e)
	}
}
func encode(t *testing.T, v any) []byte {
	t.Helper()
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return b
}
func call(t *testing.T, h helper, op string, b []byte, success bool) []byte {
	t.Helper()
	var out bytes.Buffer
	err := h.run(op, bytes.NewReader(b), &out)
	if (err == nil) != success || ((!success || op == "probe") && out.Len() != 0) {
		t.Fatalf("%s: %v output=%s", op, err, out.String())
	}
	return out.Bytes()
}
func fixture(t *testing.T) (helper, []byte) {
	h := helper{current: t.TempDir(), vault: t.TempDir(), artifacts: t.TempDir(), leases: filepath.Join(t.TempDir(), "leases")}
	write(t, h.leases, "0 02:00:00:00:00:01 192.168.1.1 * *\n0 02:00:00:00:00:02 192.168.1.2 * *\n")
	raw := read(t, "../../contracts/fixtures/acceptance-profile.json")
	return h, raw
}
func acceptanceSources(t *testing.T, h helper, raw []byte) {
	t.Helper()
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, server := range p.Servers {
		write(t, filepath.Join(dir, server.SecretRef), `{"type":"ss","server":"192.0.2.1","port":443,"cipher":"aes-128-gcm","password":"fixture"}`)
	}
}
func TestAcceptance(t *testing.T) {
	h, raw := fixture(t)
	acceptanceSources(t, h, raw)
	var plan apply.Plan
	if err := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); err != nil || plan.Sources == nil || len(plan.Sources) == 0 {
		t.Fatal(err, plan)
	}
	plan.Profile = raw
	b := encode(t, plan)
	var a artifacts
	if err := json.Unmarshal(call(t, h, "compile", b, true), &a); err != nil {
		t.Fatal(err)
	}
	call(t, h, "probe", b, true)
	var p model.Profile
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	c, err := h.compile(p, plan)
	if err != nil {
		t.Fatal(err)
	}
	body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	if !bytes.Contains(body, []byte(`"wellboard-routes"`)) || h.check(a, body) != nil || !slices.Equal(a.Network.WAN, []string{"w1", "w2"}) {
		t.Fatal(a)
	}
	if len(a.Network.Bypass) != 1 {
		t.Fatal(a.Network)
	}
	type row struct {
		Domain, Rule string
		Action       routing.Action
	}
	var g struct {
		PC1 []row
		PC2 row
	}
	if err = json.Unmarshal(read(t, "../../test/golden/routing/acceptance-18.3.json"), &g); err != nil || len(g.PC1) != 5 || !slices.Equal(a.Network.Bypass, []string{g.PC2.Rule}) {
		t.Fatal(err, a)
	}
	for _, x := range g.PC1 {
		for id, want := range map[string]row{"pc1": x, "pc2": g.PC2} {
			d := c.NetworkPlan.Bindings[id]
			got := c.Simulate(routing.Flow{Source: d.Addresses[0], MAC: d.MACs[0], Domain: x.Domain, IP: netip.MustParseAddr("192.0.2.1"), Protocol: "tcp", DstPort: 443})
			if got.RuleID != want.Rule || got.Action != want.Action {
				t.Fatal(got, want)
			}
		}
	}
	a.Core.RuleIDs[0] = "!"
	if h.check(a, body) == nil {
		t.Fatal("bad rule id")
	}
}
func TestPinnedOffline(t *testing.T) {
	h, raw := fixture(t)
	acceptanceSources(t, h, raw)
	var p model.Profile
	if e := json.Unmarshal(raw, &p); e != nil {
		t.Fatal(e)
	}
	p.RuleSources = []model.RuleSource{{ID: "list", Name: "List", Kind: "domain", URLRef: "local"}}
	p.Services[0].RuleSourceIDs = []string{"list"}
	raw = encode(t, p)
	call(t, h, "resolve", raw, false)
	const data = "example.org\n"
	path := filepath.Join(h.current, "local")
	write(t, path, data)
	var plan apply.Plan
	if e := json.Unmarshal(call(t, h, "resolve", raw, true), &plan); e != nil || plan.Sources["list"] != store.Digest([]byte(data)) {
		t.Fatal(e, plan)
	}
	plan.Profile = raw
	write(t, path, "changed.test")
	b := encode(t, plan)
	call(t, h, "probe", b, true)
	var a artifacts
	if e := json.Unmarshal(call(t, h, "compile", b, true), &a); e != nil {
		t.Fatal(e)
	}
	if !bytes.Contains(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), []byte("example.org")) {
		t.Fatal("pin not used")
	}
	write(t, filepath.Join(h.vault, plan.Sources["list"]), "changed.test")
	call(t, h, "compile", b, false)
	call(t, h, "probe", b, false)
}
func TestInvalid(t *testing.T) {
	h, raw := fixture(t)
	call(t, h, "resolve", []byte(`{`), false)
	call(t, h, "resolve", []byte(`{}`), false)
	call(t, h, "compile", raw, false)
	call(t, h, "probe", []byte(`{"profile":{},"sources":{}}`), false)
	call(t, h, "other", raw, false)
}

func TestExtended(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SecretRef: "local", WanBindingID: "w1"}}
	p.ServerGroups = []model.ServerGroup{}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge"}
	p.DefaultFailover = nil
	p.Geography = nil
	legacy := apply.Plan{Profile: encode(t, p), Sources: map[string]string{}}
	call(t, h, "resolve", legacy.Profile, false)
	call(t, h, "compile", encode(t, legacy), false)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "local")
	write(t, file, `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	raw = encode(t, p)
	var plan apply.Plan
	pins := call(t, h, "resolve", raw, true)
	if bytes.Contains(pins, []byte("uuid")) || !model.StrictJSON(pins, &plan) || len(plan.Sources["edge"]) != 64 {
		t.Fatal("pins")
	}
	plan.Profile = raw
	write(t, file, `{}`)
	call(t, h, "resolve", raw, false)
	if root := os.Getenv("WB_TEST_HOME"); root != "" {
		h.artifacts = filepath.Join(root, "artifacts")
	}
	var a artifacts
	if json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a) != nil {
		t.Fatal("manifest")
	}
	call(t, h, "probe", encode(t, plan), true)
	body := read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json"))
	if !bytes.Equal(body, bytes.TrimSpace(read(t, "../../test/golden/routing/extended.json"))) || store.Digest(body) != a.Core.SHA256 {
		t.Fatal("extended golden mismatch")
	}
	if root := os.Getenv("WB_TEST_HOME"); root != "" {
		client := coreclient.New(filepath.Join(root, "core.sock"))
		ctx := context.Background()
		m := encode(t, a.Core)
		if client.CheckManifest(ctx, m) != nil || client.ApplyManifest(ctx, m) != nil || client.ApplyManifest(ctx, m) == nil || client.CheckManifest(ctx, m) == nil {
			t.Fatal("CoreControl round trip")
		}
	}
	write(t, filepath.Join(h.vault, plan.Sources["edge"]), `{}`)
	call(t, h, "compile", encode(t, plan), false)
}
func TestDirectTarget(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.DefaultAction = model.RouteAction{Kind: "DIRECT", TargetID: "edge"}
	if _, err := json.Marshal(p); err == nil {
		t.Fatal("export accepted DIRECT target")
	}
	p.DefaultAction.TargetID = ""
	raw = encode(t, p)
	for _, v := range []string{`"edge"`, `""`, `null`} {
		bad := bytes.Replace(raw, []byte(`"default_action":{"kind":"DIRECT"}`), []byte(`"default_action":{"kind":"DIRECT","target_id":`+v+`}`), 1)
		call(t, h, "resolve", bad, false)
		call(t, h, "compile", encode(t, apply.Plan{Profile: bad, Sources: map[string]string{}}), false)
	}
}

func TestMixed(t *testing.T) {
	h, raw := fixture(t)
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.Servers = []model.ProfileServer{{ID: "edge1", Name: "V", Type: "vless", SecretRef: "v"}, {ID: "edge2", Name: "S", Type: "unknown", SecretRef: "s"}, {ID: "unused", Name: "Unused", Type: "vless", SecretRef: "missing"}}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge2"}
	plan := apply.Plan{Profile: encode(t, p), Sources: map[string]string{}}
	for op, b := range map[string][]byte{"resolve": plan.Profile, "compile": encode(t, plan)} {
		if err := h.run(op, bytes.NewReader(b), new(bytes.Buffer)); !errors.Is(err, errProtocol) {
			t.Fatal(op, err)
		}
	}
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "v"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	for _, fallback := range []bool{false, true} {
		p.DefaultAction.TargetID = "edge1"
		if fallback {
			p.DefaultAction.TargetID = "edge2"
			p.DefaultFailover = &model.FailurePolicy{Kind: "FALLBACK", Targets: []string{"edge1"}, Final: "BLOCK"}
		}
		plan.Profile = encode(t, p)
		if json.Unmarshal(call(t, h, "resolve", plan.Profile, true), &plan) != nil || len(plan.Sources) != 1 || plan.Sources["edge1"] == "" {
			t.Fatal(plan.Sources)
		}
		var a artifacts
		if json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a) != nil {
			t.Fatal("compile")
		}
		var cfg coreArtifact
		if json.Unmarshal(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), &cfg) != nil || len(cfg.Proxies) != 1 || cfg.Routes[0].Primary != "edge1" {
			t.Fatal("target")
		}
	}
}

type testNetwork struct{ prepared []uint64 }

func (n *testNetwork) Prepare(_ context.Context, b []byte) error {
	var p network
	if err := json.Unmarshal(b, &p); err != nil {
		return err
	}
	n.prepared = append(n.prepared, p.Revision)
	return nil
}
func (*testNetwork) Check(context.Context, []byte) error { return nil }
func (*testNetwork) Activate(context.Context) error      { return nil }
func (*testNetwork) Health(context.Context) error        { return nil }
func (*testNetwork) Hold(context.Context) error          { return nil }

func TestCoreRollback(t *testing.T) {
	root := os.Getenv("WB_TEST_HOME")
	if root == "" {
		t.Skip("run via TestHelperSocket")
	}
	h, raw := fixture(t)
	h.artifacts = filepath.Join(root, "artifacts")
	var p model.Profile
	if !model.StrictJSON(raw, &p) {
		t.Fatal("fixture")
	}
	p.Rules = []model.Rule{}
	p.Revision = 10
	h.vault = filepath.Join(h.vault, "profiles")
	urls, err := (store.Vault{Root: h.vault}).BeginURLs(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Subscriptions) != 1 {
		t.Fatal("expected one fixture subscription")
	}
	p.Subscriptions[0].URLRef, err = urls.Put("https://rollback.invalid/sub")
	if err != nil || urls.Commit() != nil {
		t.Fatal("fixture subscription not stored")
	}
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "V", Type: "vless", SecretRef: "v"}}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge"}
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "v"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	base := apply.Change{Plan: apply.Plan{Profile: encode(t, p)}}
	if err := json.Unmarshal(call(t, h, "resolve", base.Profile, true), &base.Plan); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	client := coreclient.New(filepath.Join(root, "core.sock"))
	net := new(testNetwork)
	rt := apply.Local{Core: client, Network: net, Compile: func(_ context.Context, plan apply.Plan) ([]byte, []byte, error) {
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil {
			return nil, nil, err
		}
		return encode(t, a.Core), encode(t, a.Network), nil
	}, Probe: func(_ context.Context, plan apply.Plan) error {
		return h.run("probe", bytes.NewReader(encode(t, plan)), new(bytes.Buffer))
	}}
	manifest, _, err := rt.Compile(ctx, base.Plan)
	if err != nil {
		t.Fatal(err)
	}
	if err = client.ApplyManifest(ctx, manifest); err != nil {
		t.Fatal(err)
	}
	vault := store.Vault{Root: h.vault}
	m := apply.NewSafe(vault, rt, 0)
	if err = m.Bootstrap(base, 10); err != nil {
		t.Fatal(err)
	}
	p.DefaultAction = model.RouteAction{Kind: "DIRECT"}
	next := apply.Change{Plan: apply.Plan{Profile: encode(t, p), Sources: map[string]string{}}}
	st, err := m.Begin(10, next, false)
	if err != nil || st.Revision != 11 {
		t.Fatal(st, err)
	}
	if err = m.Decide(st.ID, false); err != nil {
		t.Fatal(err)
	}
	j, err := vault.Read()
	if err != nil || j.Pending || j.History[0].Revision != 12 || j.History[0].Sources["edge"] != base.Sources["edge"] {
		t.Fatal(j, err)
	}
	var expected struct {
		Revision uint64 `json:"revision"`
		SHA256   string `json:"sha256"`
	}
	if err = json.Unmarshal(manifest, &expected); err != nil {
		t.Fatal(err)
	}
	expected.Revision = 12
	if err = client.VerifyManifest(ctx, encode(t, expected)); err != nil {
		t.Fatal(err)
	}
	if st, err = m.Begin(12, next, true); err != nil || st.Revision != 13 || !slices.Equal(net.prepared, []uint64{11, 12, 13}) {
		t.Fatal(st, err, net.prepared)
	}

	if bin := os.Getenv("WB_MANAGER_TEST_BIN"); bin != "" {
		cmd := exec.Command(bin, "-test.run=^TestUnsupportedManager$", "-test.v")
		cmd.Env = append(os.Environ(), "WB_TEST_VAULT="+h.vault)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(out))
		}
		t.Log(string(out))
	}
	for _, tc := range []struct {
		name           string
		base, revision uint64
		state          string
		cause          error
	}{
		{"GETOvertakesPUT", 13, 14, "COMMITTED", nil},
		{"MissingPUT", 14, 16, "ROLLED_BACK", coreclient.ErrManifestMismatch},
		{"AcknowledgedPUTNoGET", 16, 17, "COMMITTED", nil},
		{"LostResponseTemporaryGETFailure", 17, 18, "COMMITTED", nil},
		{"LostResponseInvalidGET", 18, 19, "RECOVERY_REQUIRED", coreclient.ErrManifestUnknown},
	} {
		if !t.Run(tc.name, func(t *testing.T) {
			st, err := m.Begin(tc.base, next, true)
			if !errors.Is(err, tc.cause) || st.Revision != tc.revision || st.State != tc.state {
				t.Fatal(st, err)
			}
			j, err := vault.Read()
			if err != nil || j.Pending != (tc.state == "RECOVERY_REQUIRED") || j.Pending && (j.Transaction != st.ID || j.RollbackRevision != 0 || j.Result != "APPLYING") {
				t.Fatal(j, err)
			}
		}) {
			return
		}
		if tc.revision == 18 {
			t.Run("SameRevisionWrongSHA", func(t *testing.T) {
				expected.Revision = 18
				expected.SHA256 = strings.Repeat("0", 64)
				if err := client.VerifyManifest(ctx, encode(t, expected)); !errors.Is(err, coreclient.ErrManifestMismatch) {
					t.Fatal(err)
				}
			})
		}
	}
	if !slices.Equal(net.prepared, []uint64{11, 12, 13, 14, 15, 16, 17, 18, 19}) {
		t.Fatal(net.prepared)
	}
	recoverAt := func(t *testing.T, rev uint64) {
		t.Helper()
		m = apply.NewSafe(vault, rt, 0)
		if err := m.Recover(); err != nil {
			t.Fatal(err)
		}
		j, err := vault.Read()
		if err != nil || j.Pending || j.History[0].Revision != rev || j.Result != "ROLLED_BACK" {
			t.Fatal(j, err)
		}
	}
	begin := func(t *testing.T, base uint64, cause error) {
		t.Helper()
		st, err := m.Begin(base, next, true)
		if st.Revision != base+1 || !errors.Is(err, cause) || errors.Is(err, coreclient.ErrManifestUnavailable) {
			t.Fatal(st, err)
		}
		j, e := vault.Read()
		if e != nil || j.Pending != (cause != nil) || j.Pending && (st.State != "RECOVERY_REQUIRED" || j.Result != "APPLYING" || j.RollbackRevision != 0) || !j.Pending && st.State != "COMMITTED" {
			t.Fatal(st, j, e)
		}
	}
	if !t.Run("RecoverAfterUnknown", func(t *testing.T) { recoverAt(t, 20); begin(t, 20, nil) }) {
		return
	}
	if !t.Run("InFlightBeyondBudget", func(t *testing.T) {
		begin(t, 21, coreclient.ErrManifestUnknown)
		var profile model.Profile
		if !model.StrictJSON(next.Profile, &profile) {
			t.Fatal("profile")
		}
		profile.Revision = 22
		plan := next.Plan
		plan.Profile = encode(t, profile)
		manifest, _, err := rt.Compile(ctx, plan)
		if err != nil {
			t.Fatal(err)
		}
		if err = client.VerifyManifest(ctx, manifest); err != nil {
			t.Fatal(err)
		}
		recoverAt(t, 23)
		begin(t, 23, nil)
	}) {
		return
	}
	if !t.Run("HealthContradictionThenUnavailable", func(t *testing.T) { begin(t, 24, coreclient.ErrManifestUnknown); recoverAt(t, 26) }) {
		return
	}
	t.Run("HealthChangedDigestUnavailable", func(t *testing.T) {
		compile := rt.Compile
		calls := 0
		rt.Compile = func(ctx context.Context, p apply.Plan) ([]byte, []byte, error) {
			b, n, e := compile(ctx, p)
			var a artifacts
			if json.Unmarshal(b, &a.Core) == nil && a.Core.Revision == 27 {
				calls++
				if calls == 3 {
					a.Core.SHA256 = strings.Repeat("0", 64)
					b = encode(t, a.Core)
				}
			}
			return b, n, e
		}
		m = apply.NewSafe(vault, rt, 0)
		st, err := m.Begin(26, next, true)
		if calls != 3 || !errors.Is(err, coreclient.ErrManifestUnavailable) || st.State != "RECOVERY_REQUIRED" {
			t.Fatal(calls, st, err)
		}
		recoverAt(t, 28)
	})
}

func TestStandaloneWANPin(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "synthetic"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000001"}`)
	site := filepath.Join(t.TempDir(), "site.json")
	t.Setenv("WB_SITE", site)
	write(t, site, `{"wan1":{"network":"wan","table":1},"wan2":{"network":"wanb","table":3}}`)
	if slot, ok := wanSlot(model.WanBinding{ID: "wanb", Interface: "wan1", Strict: true}); !ok || slot != "wan2" {
		t.Fatal("device name overrode site mapping", slot)
	}
	if _, ok := wanSlot(model.WanBinding{ID: "unknown", Interface: "wan2", Strict: true}); ok {
		t.Fatal("unknown network accepted via device name")
	}
	for _, slot := range []struct{ id, device, slot string }{{"wan", "up1", "wan1"}, {"wanb", "up2", "wan2"}} {
		p := model.Profile{ID: "test", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "edge"}, Servers: []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SecretRef: "synthetic", WanBindingID: slot.id}}, WanBindings: []model.WanBinding{{ID: slot.id, Interface: slot.device, Strict: true}}}
		var plan apply.Plan
		plan.Profile = encode(t, p)
		if err := json.Unmarshal(call(t, h, "resolve", plan.Profile, true), &plan); err != nil {
			t.Fatal(err)
		}
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil || !a.Network.Standalone || !a.Network.FailClosed || len(a.Network.WAN) != 1 || a.Network.WAN[0] != slot.id {
			t.Fatal("wrong network plan", a.Network, err)
		}
		var cfg coreArtifact
		if err := json.Unmarshal(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), &cfg); err != nil || cfg.Bindings["edge"] != (binding{WAN: slot.slot, Interface: slot.device}) {
			t.Fatal("lost pin", cfg.Bindings, err)
		}
	}
}

func TestStandaloneProxy(t *testing.T) {
	h, _ := fixture(t)
	dir := filepath.Join(h.current, "proxies")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(dir, "synthetic"), `{"type":"vless","server":"192.0.2.1","port":443,"uuid":"00000000-0000-4000-8000-000000000000"}`)
	for _, target := range []model.RouteAction{{Kind: "SERVER", TargetID: "edge"}, {Kind: "GROUP", TargetID: "pool"}} {
		p := model.Profile{ID: "test", SchemaVersion: 1, Revision: 1, DefaultAction: target, Servers: []model.ProfileServer{{ID: "edge", Name: "Edge", Type: "vless", SecretRef: "synthetic"}}}
		if target.Kind == "GROUP" {
			p.ServerGroups = []model.ServerGroup{{ID: "pool", Name: "Pool", Strategy: "ordered", ServerIDs: []string{"edge"}}}
		}
		var plan apply.Plan
		plan.Profile = encode(t, p)
		if err := json.Unmarshal(call(t, h, "resolve", plan.Profile, true), &plan); err != nil {
			t.Fatal(err)
		}
		var a artifacts
		if err := json.Unmarshal(call(t, h, "compile", encode(t, plan), true), &a); err != nil || !a.Network.Standalone || !a.Network.FailClosed {
			t.Fatal(target.Kind, "network")
		}
		var cfg coreArtifact
		if err := json.Unmarshal(read(t, filepath.Join(h.artifacts, a.Core.ConfigRef+".json")), &cfg); err != nil || len(cfg.Rules) != 1 || cfg.Rules[0] != "MATCH,edge" || cfg.Bindings["edge"].WAN != "AUTO" || len(cfg.Proxies) != 1 {
			t.Fatal(target.Kind, "proxy lost")
		}
	}
}
