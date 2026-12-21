package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
)

func TestRefreshDraftTLS(t *testing.T) {
	t.Run("cancel", func(t *testing.T) { checkLateRefresh(t, false) })
	t.Run("replace", func(t *testing.T) { checkLateRefresh(t, true) })
}
func checkLateRefresh(t *testing.T, replace bool) {
	root := t.TempDir()
	v := store.Vault{Root: filepath.Join(root, "profiles")}
	var requests atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if !hwid.ValidPattern.MatchString(r.Header.Get("X-Hwid")) {
			t.Error("missing HWID")
		}
		switch r.URL.Path {
		case "/a/mihomo", "/b/mihomo":
		case "/slow/mihomo":
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		case "/limit/mihomo":
			w.Header().Set("x-hwid-limit", "true")
		case "/invalid/mihomo":
			fmt.Fprint(w, "proxies:\n - {name: valid, type: hysteria2, server: host.invalid, port: 443, password: fixture-pass}\n - {name: invalid, type: hysteria2, server: other.invalid, port: 443, password: fixture-pass, routing-mark: 123}\n")
			return
		default:
			t.Error("unexpected URL")
			w.WriteHeader(403)
			return
		}
		fmt.Fprint(w, "proxies:\n - {name: Edge, type: hysteria2, server: host.invalid, port: '443', password: fixture-pass}\n")
	}))
	defer srv.Close()
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	d, e := v.BeginURLs("profile")
	if e != nil {
		t.Fatal(e)
	}
	profile := model.Profile{ID: "profile", Revision: 1, SchemaVersion: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
	for _, id := range []string{"a", "b", "slow", "limit", "invalid", "disabled"} {
		ref, err := d.Put(srv.URL + "/" + id + "/mihomo?marker=private-url")
		if err != nil {
			t.Fatal(err)
		}
		profile.Subscriptions = append(profile.Subscriptions, model.Subscription{ID: id, Name: id, Enabled: id != "disabled", URLRef: ref})
	}
	if err := d.Commit(); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(profile)
	s := new(testProfile)
	if !model.StrictJSON(raw, &s.p) || s.p.Validate() != nil {
		t.Fatal("bad fixture")
	}
	g := grants{replaceMethod: true, refreshMethod: true, "tasks.get": true, "config.diff": true, "config.get": true, "config.cancel": true}
	m := NewManager(g, s)
	client := subscription.NewClient("test")
	client.HTTP = srv.Client()
	h := hwid.NewManager(root, true)
	h.MAC = "02:00:00:00:00:01"
	m.EnableSubscriptions(v, &subscription.Updater{Fetcher: client, HWIDManager: h, Device: &subscription.DeviceInfo{OS: "OpenWrt"}})
	call := func(method string, r c.Request) c.Reply {
		t.Helper()
		b, _ := json.Marshal(r)
		rep := m.Call(context.Background(), testSID, method, b)
		wire, _ := json.Marshal(rep)
		for _, secret := range []string{"private-url", "host.invalid", "fixture-pass", srv.URL} {
			if strings.Contains(string(wire), secret) {
				t.Fatal("secret in API response")
			}
		}
		return rep
	}
	poll := func(rep c.Reply) c.Task {
		t.Helper()
		job, ok := rep.Data.(c.Task)
		if !ok {
			t.Fatal("no task", rep.Error)
		}
		for i := 0; i < 2000; i++ {
			x := call("tasks.get", c.Request{ID: job.ID})
			if x.Error != nil {
				t.Fatal(x.Error)
			}
			task := x.Data.(c.Task)
			if task.State != "running" {
				return task
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timed out")
		return c.Task{}
	}
	fetch := func(id string) c.Task { return poll(call(refreshMethod, c.Request{ID: id})) }
	if job := fetch("a"); job.Error == nil || job.Error.Code != "forbidden" {
		t.Fatal("missing edit grant accepted")
	}
	g["config.save"] = true
	if job := fetch("disabled"); job.Error == nil || job.Error.Code != "invalid" || requests.Load() != 0 {
		t.Fatal("disabled source fetched")
	}
	if job := fetch("a"); job.Result != (c.Revision{Revision: 2}) {
		t.Fatal("first refresh", job.Error)
	}
	if job := fetch("b"); job.Result != (c.Revision{Revision: 3}) {
		t.Fatal("second refresh", job.Error)
	}
	diff := call("config.diff", c.Request{Revision: 3}).Data.(c.Diff)
	if len(diff.Active.Servers) != 0 || len(diff.Draft.Servers) != 2 || diff.Draft.Servers[0].ID == diff.Draft.Servers[1].ID {
		t.Fatal("sources collided or active state changed")
	}
	dir := filepath.Join(root, "sources", "proxies")
	for i, server := range diff.Draft.Servers {
		if server.SubscriptionID != []string{"a", "b"}[i] || len(server.SecretRef) != 32 {
			t.Fatal("incorrect source or reference")
		}
		data, err := os.ReadFile(filepath.Join(dir, server.SecretRef))
		var fields map[string]any
		if err != nil || !model.StrictJSON(data, &fields) || fields["name"] != server.ID || fields["password"] != "fixture-pass" || fields["port"] != float64(443) {
			t.Fatal("wrong compiler input")
		}
	}
	if job := fetch("limit"); job.Error == nil || job.Error.Message != "subscription:device_limit" {
		t.Fatal("limit ignored")
	}
	if job := fetch("invalid"); job.Error == nil || job.Error.Code != "invalid" {
		t.Fatal("invalid proxy accepted")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatal("partial write not cleared")
	}
	slow := call(refreshMethod, c.Request{ID: "slow"})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("no provider request")
	}
	if x := call("config.get", c.Request{}); x.Error != nil {
		t.Fatal("fetch blocked active read")
	}
	if replace {
		enabled := true
		x := call(replaceMethod, c.Request{Revision: 3, ID: "slow", Name: "New", URL: srv.URL + "/new/mihomo", Enabled: &enabled})
		if x.Data != (c.Revision{Revision: 4}) {
			t.Fatal("replace during fetch", x.Error)
		}
		close(release)
		if job := poll(slow); job.Error == nil || job.Error.Code != "conflict" {
			t.Fatal("old refresh replaced the edited draft")
		}
		if m.draft == nil || m.draft.Revision != 4 || len(m.draft.Servers) != 2 || m.draft.Subscriptions[2].Name != "New" {
			t.Fatal("draft changed")
		}
		before := requests.Load()
		if job := fetch("slow"); job.Error == nil || job.Error.Code != "conflict" || requests.Load() != before {
			t.Fatal("old address fetched while replacement pending")
		}
		if x := call("config.cancel", c.Request{Revision: 4}); x.Error != nil {
			t.Fatal(x.Error)
		}
	} else {
		if x := call("config.cancel", c.Request{Revision: 3}); x.Error != nil {
			t.Fatal("fetch blocked cancellation")
		}
		close(release)
		if job := poll(slow); job.Error == nil || job.Error.Code != "conflict" {
			t.Fatal("late response revived cancelled draft")
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("draft sources remain")
	}
	if m.draft != nil || len(s.p.Servers) != 0 || s.p.Revision != 1 {
		t.Fatal("unexpected publication")
	}
}

func TestMissingSubscriptionServer(t *testing.T) {
	root := t.TempDir()
	m := NewManager(grants{}, nil)
	m.EnableSubscriptions(store.Vault{Root: filepath.Join(root, "profiles")}, &subscription.Updater{})
	m.sequence = 1
	r, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	p := *r.Profile
	p.Subscriptions = []model.Subscription{{ID: "feed", Name: "Feed", Enabled: true, URLRef: "url"}}
	makeServer := func(name string) model.Server {
		raw := map[string]any{"name": name, "type": "hysteria2", "server": "host.invalid", "port": 443, "password": "fixture"}
		return model.Server{ID: subscription.ServerID("feed", subscription.Key(raw)), Name: name, SourceID: "feed", Type: "hysteria2", Raw: raw}
	}
	one, two, three := makeServer("One"), makeServer("Two"), makeServer("Three")
	p.WanBindings = []model.WanBinding{{ID: "w1", Interface: "eth1", Strict: true}}
	p.Servers = []model.ProfileServer{{ID: one.ID, Name: "Edited", Type: one.Type, SubscriptionID: "feed", WanBindingID: "w1"}, {ID: two.ID, Name: "Two", Type: two.Type, SubscriptionID: "feed", Disabled: true}}
	p.Servers[0].Tags = []string{"Работа", "eu"}
	p.Servers[1].Tags = []string{"Работа"}
	p.ServerGroups = []model.ServerGroup{{ID: "g", Name: "G", Strategy: "ordered", Tag: "Работа", ServerIDs: []string{two.ID, one.ID}}, {ID: "pick", Name: "Choice", Strategy: "select", Tag: "eu", SelectedID: one.ID, ServerIDs: []string{one.ID}}}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "GROUP", TargetID: "g"}
	p.DefaultFailover = nil
	p.Geography = nil
	stage := func(p model.Profile, servers ...model.Server) model.Profile {
		t.Helper()
		x := m.stageSubscription(context.Background(), p, "feed", servers, func() bool { return true })
		if x.Error != nil {
			t.Fatal(x.Error)
		}
		return *m.draft
	}
	full := stage(p, one, two, three)
	if x := m.stageSubscription(context.Background(), full, "feed", nil, func() bool { return true }); x.Error == nil || m.draft.Revision != full.Revision {
		t.Fatal("empty refresh replaced draft")
	}
	gone := stage(full, three)
	if gone.Servers[0].Disabled || !gone.Servers[0].Missing || !gone.Servers[1].Disabled || !gone.Servers[1].Missing || gone.Servers[0].SecretRef != "" || full.Servers[0].Missing {
		t.Fatal("absence changed manual state or prior profile")
	}
	data, _ := json.Marshal(gone)
	var restored model.Profile
	if !model.StrictJSON(data, &restored) || !restored.Servers[0].Missing {
		t.Fatal("missing state not persisted")
	}
	renamed := stage(restored, makeServer("Renamed"), three)
	if !renamed.Servers[0].Missing || len(renamed.Servers) != 4 || renamed.ServerGroups[0].ServerIDs[1] != one.ID {
		t.Fatal("renamed endpoint took over route")
	}
	back := stage(renamed, one, two, three)
	for _, step := range []model.Profile{full, gone, restored, renamed, back} {
		if !sameServerGroups(p.ServerGroups, step.ServerGroups) || !slices.Equal(step.Servers[0].Tags, []string{"Работа", "eu"}) || !slices.Equal(step.Servers[1].Tags, []string{"Работа"}) {
			t.Fatal("lost local tags or choice")
		}
		for _, next := range step.Servers[2:] {
			if len(next.Tags) != 0 {
				t.Fatal("new server inherited tags")
			}
		}
	}
	a, b := back.Servers[0], back.Servers[1]
	if a.ID != one.ID || a.Name != "Edited" || a.WanBindingID != "w1" || a.Disabled || a.Missing || a.SecretRef == "" || b.Missing || !b.Disabled || !back.Servers[3].Missing {
		t.Fatal("incorrect return state")
	}
}

func TestRefreshNoChange(t *testing.T) {
	root := t.TempDir()
	m := NewManager(grants{}, nil)
	m.EnableSubscriptions(store.Vault{Root: filepath.Join(root, "profiles")}, &subscription.Updater{})
	m.sequence = 1
	r, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	p := *r.Profile
	p.Subscriptions = []model.Subscription{{ID: "feed", Name: "Feed", Enabled: true, URLRef: "url"}}
	p.Servers = []model.ProfileServer{}
	p.Rules = []model.Rule{}
	p.DefaultAction = model.RouteAction{Kind: "DIRECT"}
	server := func(id, secret string) model.Server {
		return model.Server{ID: id, SourceID: "feed", Name: id, Type: "hysteria2", Raw: map[string]any{"name": id, "type": "hysteria2", "server": "host.invalid", "port": 443, "password": secret}}
	}
	a, b := server("a", "one"), server("b", "two")
	stage := func(p model.Profile, servers ...model.Server) uint64 {
		t.Helper()
		x := m.stageSubscription(context.Background(), p, "feed", servers, func() bool { return true })
		if x.Error != nil {
			t.Fatal(x.Error.Code)
		}
		return x.Data.(c.Revision).Revision
	}
	if stage(p, a, b) != 2 {
		t.Fatal("first revision")
	}
	first := m.draft
	if stage(*first, b, a) != 2 || m.draft != first || m.sequence != 2 {
		t.Fatal("unchanged reply replaced pending draft")
	}
	m.adoptActive(*first)
	if stage(*first, a, b) != 2 || m.draft != nil || len(m.refresh.pending) != 0 {
		t.Fatal("unchanged active profile acquired a draft")
	}
	changed := server("b", "rotated")
	if stage(*first, a, changed) != 3 || m.draft.Servers[0].SecretRef != first.Servers[0].SecretRef || m.draft.Servers[1].SecretRef == first.Servers[1].SecretRef || len(m.refresh.pending) != 1 {
		t.Fatal("only changed server should get a fresh reference")
	}
	m.pruneProxyDraft(*first)
	entries, err := os.ReadDir(filepath.Join(root, "sources", "proxies"))
	if err != nil || len(entries) != 2 {
		t.Fatal("cancel damaged committed files or leaked new source")
	}
}

func TestPrivateRotationDraft(t *testing.T) {
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	initial := model.Profile{ID: "p", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}, Subscriptions: []model.Subscription{{ID: "office", Name: "Office", URLRef: "url", Enabled: true}}}
	raw, _ := json.Marshal(initial)
	st := new(testProfile)
	if !model.StrictJSON(raw, &st.p) || st.p.Validate() != nil {
		t.Fatal("fixture")
	}
	m := NewManager(grants{refreshMethod: true}, st)
	m.EnableSubscriptions(v, nil)
	run := func(name string, rev uint64, p *model.Profile) c.Reply {
		return m.execute(context.Background(), testSID, name, c.Request{Revision: rev, Profile: p})
	}
	for _, name := range []string{"config.save", "backup.import"} {
		proposed := st.p
		proposed.Servers = []model.ProfileServer{{ID: "x", Name: "X", Type: "vless", SubscriptionID: "office", SecretRef: model.NewID(), Disabled: true}}
		if r := run(name, 1, &proposed); r.Error == nil || r.Error.Code != "invalid_profile" || m.draft != nil {
			t.Fatal("unowned ref accepted", name)
		}
	}
	if r := m.stageSubscription(context.Background(), st.p, "office", []model.Server{{ID: "a", SourceID: "office", Name: "A", Type: "vless", Raw: map[string]any{"type": "vless", "port": 443, "server": "test.invalid", "uuid": "00000000-0000-4000-8000-000000000001"}}}, func() bool { return true }); r.Error != nil {
		t.Fatal(r.Error)
	}
	ref := m.draft.Servers[0].SecretRef
	proposed := *m.draft
	if r := run("config.save", proposed.Revision, &proposed); r.Error != nil {
		t.Fatal(r.Error)
	}
	if r := run("config.rollback", 1, nil); r.Error == nil || r.Error.Code != "conflict" || m.draft == nil || !m.refresh.pending[ref] {
		t.Fatal("rollback superseded pending draft")
	}
	if r := run("config.cancel", m.draft.Revision, nil); r.Error != nil || len(m.refresh.pending) != 0 {
		t.Fatal("cancel failed")
	}
}
