package api

import (
	"context"
	"encoding/json"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestNikkiPreview(t *testing.T) {
	const method = "subscriptions.preview_nikki"
	dir := t.TempDir()
	paths := []string{}
	for name, data := range map[string]string{
		"a.yaml":   `proxy-providers: {private_label: {url: "https://example.invalid/a?token=hidden"}}`,
		"b.yaml":   `proxy-providers: {duplicate: {url: "https://example.invalid/a?token=hidden"}, b: {url: "https://example.invalid/b"}}`,
		"bad.yaml": "private: [",
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	g := grants{"config.get": true, "config.save": true, "subscriptions.refresh": true}
	m := NewManager(g, nil)
	calls := 0
	m.EnableNikki(store.Vault{Root: dir})
	m.nikki.uci = nil
	m.nikki.paths = func() []string { calls++; return paths }
	call := func(body string) string {
		b, err := json.Marshal(m.Call(context.Background(), testSID, method, []byte(body)))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if call(`{}`) != `{"error":{"code":"forbidden"}}` {
		t.Fatal("missing import grant accepted")
	}
	g[method] = true
	for _, body := range []string{`{"paths":[]}`, `{"id":"other"}`, `{"url":"hidden"}`} {
		if call(body) != `{"error":{"code":"invalid"}}` {
			t.Fatal("unexpected argument accepted")
		}
	}
	if calls != 0 {
		t.Fatal("discovery ran before validation")
	}
	if !regexp.MustCompile(`^\{"data":\{"id":"[0-9a-f]{64}","unique":2,"skipped":1,"names":\["Nikki 1","Nikki 2"\]\}\}$`).MatchString(call(`{}`)) || calls != 1 || m.draft != nil {
		t.Fatal("unsafe or incorrect preview")
	}
}

func TestNikkiImportDraft(t *testing.T) {
	r, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	seed, err := v.BeginURLs(r.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	old, err := seed.Put("https://old.invalid/sub")
	if err != nil || seed.Commit() != nil {
		t.Fatal("seed")
	}
	prior := model.Subscription{ID: "prior", Name: "Previous", URLRef: old, AutoMinutes: 45}
	r.Profile.Subscriptions = []model.Subscription{prior}
	s := &testProfile{*r.Profile}
	g := grants{previewMethod: true, importMethod: true, "config.save": true, "config.apply": true, "config.diff": true, "config.cancel": true, "tasks.get": true, "backup.export": true}
	m := NewManager(g, s)
	m.EnableNikki(v)
	path := filepath.Join(t.TempDir(), "test.yaml")
	write := func(b string) {
		if os.WriteFile(path, []byte(`proxy-providers: {a: {url: "https://a.invalid/canary"}, duplicate: {url: "https://a.invalid/canary"}, b: {url: "https://`+b+`.invalid/sub"}}`), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	write("b")
	name := "Public UCI name"
	m.nikki.uci = func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{
			{URL: "https://old.invalid/sub", Name: "Do not overwrite"},
			{URL: "https://a.invalid/canary", Name: name},
		}, nil
	}
	m.nikki.paths = func() []string { return []string{path} }
	call := func(name string, req c.Request) c.Reply {
		for i := 0; i < 1000; i++ {
			raw, _ := json.Marshal(req)
			x := m.Call(context.Background(), testSID, name, raw)
			b, _ := json.Marshal(x)
			if strings.Contains(string(b), ".invalid") || strings.Contains(string(b), "canary") {
				t.Fatal("leak")
			}
			task, ok := x.Data.(c.Task)
			if !ok {
				return x
			}
			if task.State != "running" {
				return c.Reply{Error: task.Error, Data: task.Result}
			}
			time.Sleep(time.Millisecond)
			name = "tasks.get"
			req = c.Request{ID: task.ID}
		}
		t.Fatal("timeout")
		return c.Reply{}
	}
	id := call(previewMethod, c.Request{}).Data.(c.NikkiPreview).ID
	imp := func(rev uint64) c.Reply { return call(importMethod, c.Request{Revision: rev, ID: id}) }
	for _, grant := range []string{importMethod, previewMethod, "config.save"} {
		g[grant] = false
		if x := imp(1); x.Error == nil || x.Error.Code != "forbidden" {
			t.Fatal(grant)
		}
		g[grant] = true
	}
	write("changed")
	if x := imp(1); x.Error == nil || x.Error.Code != "conflict" {
		t.Fatal("changed set")
	}
	write("b")
	name = "Renamed UCI source"
	if x := imp(1); x.Error == nil || x.Error.Code != "conflict" || m.draft != nil {
		t.Fatal("changed UCI name must invalidate preview")
	}
	name = "Public UCI name"
	r.Profile.Servers[0].Name = "Prior edit"
	if call("config.save", r).Error != nil {
		t.Fatal("save")
	}
	if x := imp(1); x.Error == nil || x.Error.Code != "conflict" {
		t.Fatal("stale")
	}
	if imp(2).Data != (c.NikkiImport{Revision: 3, Added: 2}) || imp(3).Data != (c.NikkiImport{Revision: 3}) {
		t.Fatal("import or repeat")
	}
	p := call("config.diff", c.Request{Revision: 3}).Data.(c.Diff).Draft
	if len(p.Subscriptions) != 3 || p.Servers[0].Name != "Prior edit" || len(s.p.Subscriptions) != 1 {
		t.Fatal("merge")
	}
	if p.Subscriptions[0] != prior || p.Subscriptions[1].Name != name || p.Subscriptions[1].AutoMinutes != 0 ||
		p.Subscriptions[2].Name != "Nikki 3" || p.Subscriptions[2].AutoMinutes != 0 {
		t.Fatal("incorrect imported metadata or existing subscription changed")
	}
	if call("config.cancel", c.Request{Revision: 3}).Error != nil || m.urls.pending != nil {
		t.Fatal("cancel")
	}
	check, e := v.BeginURLs(p.ID)
	if e != nil || !check.Has(p.ID, old) || check.Has(p.ID, p.Subscriptions[1].URLRef) {
		t.Fatal("cancel persistence")
	}
	if imp(1).Data != (c.NikkiImport{Revision: 4, Added: 2}) {
		t.Fatal("retry")
	}
	edited := *m.draft
	removed := edited.Subscriptions[2].URLRef
	edited.Subscriptions = edited.Subscriptions[:2]
	edited.Subscriptions[1].Name = "Updated"
	save := c.Request{Profile: &edited, Revision: 4}
	if x := call("config.save", save); x.Error == nil || x.Error.Code != "forbidden" {
		t.Fatal("subscription ACL")
	}
	g["subscriptions.refresh"] = true
	if call("config.save", save).Error != nil || m.urls.pending == nil || !m.urls.pending.Has(p.ID, edited.Subscriptions[1].URLRef) || m.urls.pending.Has(p.ID, removed) {
		t.Fatal("draft URL retention")
	}
	if imp(5).Data != (c.NikkiImport{Revision: 6, Added: 1}) {
		t.Fatal("import remaining")
	}
	m.store = failedCommit{s}
	if x := call("config.apply", c.Request{Revision: 6}); x.Error == nil || m.draft == nil || s.p.Revision != 1 {
		t.Fatal("failed apply")
	}
	m.store = s
	if x := call("config.apply", c.Request{Revision: 6}); x.Error != nil {
		t.Fatal("apply")
	}
	reopened, e := (store.Vault{Root: v.Root}).BeginURLs(p.ID)
	if e != nil || len(s.p.Subscriptions) != 3 || reopened.Has(p.ID, removed) {
		t.Fatal("reopen")
	}
	for _, sub := range s.p.Subscriptions {
		if !reopened.Has(p.ID, sub.URLRef) {
			t.Fatal("missing ref")
		}
	}
	if call("backup.export", c.Request{}).Error != nil || imp(6).Data != (c.NikkiImport{Revision: 6}) {
		t.Fatal("export/repeat")
	}
	bad := s.p
	bad.Subscriptions = append(model.List[model.Subscription]{}, s.p.Subscriptions...)
	bad.Subscriptions[0].URLRef = "unbound"
	bad.Revision = 7
	m.draft = &bad
	if x := call("config.apply", c.Request{Revision: 7}); x.Error == nil || s.p.Revision != 6 {
		t.Fatal("unbound publication")
	}
}

type failedCommit struct{ *testProfile }

func (f failedCommit) Commit(context.Context, uint64, model.Profile) (model.ApplyTransaction, error) {
	return model.ApplyTransaction{}, c.ErrConflict
}

type nikkiRuntime struct{}

func (nikkiRuntime) Validate(context.Context, apply.Plan) error { return nil }
func (nikkiRuntime) Install(context.Context, apply.Plan) error  { return nil }
func (nikkiRuntime) Health(context.Context, apply.Plan) error   { return nil }
func (nikkiRuntime) SafeMode(context.Context) error             { return nil }

func TestNikkiAfterRestart(t *testing.T) {
	dir := t.TempDir()
	v := store.Vault{Root: filepath.Join(dir, "profiles")}
	req, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	raw, _ := json.Marshal(req.Profile)
	if err := apply.NewSafe(v, nikkiRuntime{}, 0).Bootstrap(apply.Change{Plan: apply.Plan{Profile: raw}}, 1); err != nil {
		t.Fatal(err)
	}
	paths := []string{filepath.Join(dir, "a.yaml"), filepath.Join(dir, "b.yaml")}
	for i, y := range []string{`proxy-providers: {a: {url: "https://a.invalid/one"}}`, `proxy-providers: {a: {url: "https://a.invalid/one"}, b: {url: "https://b.invalid/two"}}`} {
		if os.WriteFile(paths[i], []byte(y), 0600) != nil {
			t.Fatal("fixture")
		}
	}
	g := grants{previewMethod: true, importMethod: true, "config.get": true, "config.save": true, "config.apply": true, "config.cancel": true, "config.confirm": true, "tasks.get": true}
	boot := func() *Manager {
		sm := apply.NewSafe(store.Vault{Root: v.Root}, nikkiRuntime{}, 0)
		if err := sm.Recover(); err != nil {
			t.Fatal(err)
		}
		adapter := apply.Adapter[model.Profile, model.ApplyTransaction]{Manager: sm, Resolve: func(context.Context, model.Profile) (apply.Change, error) { return apply.Change{}, nil }}
		m := NewManager(g, adapter)
		m.EnableNikki(v)
		m.nikki.uci = nil
		m.nikki.paths = func() []string { return paths }
		if err := m.Register("config.confirm", sm); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := boot()
	call := func(name string, req c.Request) any {
		for i := 0; i < 1000; i++ {
			raw, _ := json.Marshal(req)
			x := m.Call(context.Background(), testSID, name, raw)
			if x.Error != nil {
				t.Fatal(name, x.Error.Code)
			}
			task, ok := x.Data.(c.Task)
			if !ok {
				return x.Data
			}
			if task.Error != nil {
				t.Fatal(task.Error.Code)
			}
			if task.State == "done" {
				return task.Result
			}
			time.Sleep(time.Millisecond)
			name = "tasks.get"
			req = c.Request{ID: task.ID}
		}
		t.Fatal("timeout")
		return nil
	}
	imp := func(rev uint64) any {
		pre := call(previewMethod, c.Request{}).(c.NikkiPreview)
		if pre.Unique != 2 {
			t.Fatal("preview")
		}
		return call(importMethod, c.Request{Revision: rev, ID: pre.ID})
	}
	imp(1)
	call("config.cancel", c.Request{Revision: 2})
	imp(1)
	tx := call("config.apply", c.Request{Revision: 3}).(c.Transaction)
	call("config.confirm", c.Request{ID: tx.ID})
	m = boot()
	p := call("config.get", c.Request{}).(model.Profile)
	if p.Revision != 2 || len(p.Subscriptions) != 2 {
		t.Fatal("active")
	}
	for i, sub := range p.Subscriptions {
		if v.WithURL(p.ID, sub.URLRef, func(raw string) error {
			if raw != []string{"https://a.invalid/one", "https://b.invalid/two"}[i] {
				t.Fatal("binding")
			}
			return nil
		}) != nil {
			t.Fatal("missing binding", i)
		}
	}
	// The status poll uses the same adapter as the import.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			_, _ = m.store.Active(ctx)
		}
	}()
	for i := 0; i < 30; i++ {
		b, _ := json.Marshal(c.Reply{Data: imp(2)})
		if string(b) != `{"data":{"revision":2,"added":0}}` || m.draft != nil {
			t.Fatal("repeat")
		}
	}
}

func TestNikkiMixedDiscovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "run.yaml")
	const yaml = `proxy-providers: {private_overlap: {url: "https://z.invalid/uci"}, private_late: {url: "https://y.invalid/yaml"}, private_early: {url: "https://a.invalid/yaml"}, private_duplicate: {url: "https://a.invalid/yaml"}}`
	if err := os.WriteFile(path, []byte(yaml), 0600); err != nil {
		t.Fatal(err)
	}
	uci := []nikki.SubscriptionEntry{
		{URL: "https://z.invalid/uci", Name: "Public UCI name"},
		{URL: "https://b.invalid/uci"},
		{URL: "https://z.invalid/uci", Name: "Duplicate UCI name"},
	}
	n := nikkiImport{
		paths: func() []string { return []string{path} },
		key:   "fixture",
		uci:   func(context.Context) ([]nikki.SubscriptionEntry, error) { return uci, nil },
	}
	ctx := context.Background()
	entries, skips, err := n.scan(ctx)
	var urls []string
	for _, entry := range entries {
		urls = append(urls, entry.URL)
	}
	if err != nil || skips != 0 || !slices.Equal(urls, []string{"https://z.invalid/uci", "https://b.invalid/uci", "https://a.invalid/yaml", "https://y.invalid/yaml"}) {
		t.Fatal("expected UCI order followed by sorted, deduplicated YAML-only URLs")
	}
	first := n.preview(ctx, testSID)
	preview, ok := first.Data.(c.NikkiPreview)
	raw, _ := json.Marshal(first)
	if !ok || preview.Unique != 4 || preview.Skipped != 0 ||
		!slices.Equal(preview.Names, []string{"Public UCI name", "Nikki 2", "Nikki 3", "Nikki 4"}) ||
		strings.Contains(string(raw), ".invalid") || strings.Contains(string(raw), "private_") {
		t.Fatal("mixed preview must preserve public UCI names and redact URLs and YAML labels")
	}
	uci[1].URL = "https://b.invalid/changed"
	if n.preview(ctx, testSID).Data.(c.NikkiPreview).ID == preview.ID {
		t.Fatal("changed UCI source must invalidate preview")
	}
}
