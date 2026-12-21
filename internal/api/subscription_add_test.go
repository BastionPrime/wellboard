package api

import (
	"context"
	"encoding/json"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/subscription"
	"path/filepath"
	"strings"
	"testing"
)

func TestSubscriptionAdd(t *testing.T) {
	r, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	seed, err := v.BeginURLs(r.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	alpha, err := seed.Put("https://example.invalid/one")
	if err != nil {
		t.Fatal(err)
	}
	beta, err := seed.Put("https://example.invalid/two")
	if err != nil {
		t.Fatal(err)
	}
	if seed.Commit() != nil {
		t.Fatal("seed")
	}
	r.Profile.Subscriptions = []model.Subscription{
		{ID: "sub-a", Name: "Alpha", URLRef: alpha, Enabled: true},
		{ID: "sub-b", Name: "Beta", URLRef: beta, Enabled: false},
	}
	base := r.Profile.Revision
	s := &testProfile{*r.Profile}
	g := grants{addMethod: true, "config.save": true, "config.diff": true, "config.cancel": true}
	m := NewManager(g, s)
	m.EnableSubscriptions(v, &subscription.Updater{})
	call := func(name string, body map[string]any) c.Reply {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		x := m.Call(context.Background(), testSID, name, raw)
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(b), "example.invalid") {
			t.Fatal("leak")
		}
		return x
	}
	add := func(rev uint64, name, url string, enabled bool) c.Reply {
		return call(addMethod, map[string]any{"revision": rev, "name": name, "url": url, "enabled": enabled})
	}
	for _, grant := range []string{addMethod, "config.save"} {
		g[grant] = false
		if x := add(base, "Gamma", "https://example.invalid/sub", true); x.Error == nil || x.Error.Code != "forbidden" {
			t.Fatal(grant)
		}
		g[grant] = true
	}
	for _, bad := range []map[string]any{
		{"revision": base, "name": "Gamma", "url": "http://example.invalid/sub", "enabled": true},
		{"revision": base, "name": "Gamma", "url": "https://user@example.invalid/sub", "enabled": true},
		{"revision": base, "name": "Gamma", "url": "https://example.invalid/sub#fragment", "enabled": true},
		{"revision": base, "name": "", "url": "https://example.invalid/sub", "enabled": true},
		{"revision": base, "name": "Gamma", "url": "https://example.invalid/sub"},
		{"revision": base, "name": "Gamma", "url": "https://example.invalid/sub", "enabled": nil},
		{"revision": base, "name": "Gamma", "url": "https://example.invalid/sub", "enabled": "yes"},
	} {
		if x := call(addMethod, bad); x.Error == nil || x.Error.Code != "invalid" {
			t.Fatal(x)
		}
	}
	if x := add(base, "Gamma", "https://example.invalid/sub", true); x.Data != (c.Revision{Revision: base + 1}) {
		t.Fatal(x)
	}
	for _, url := range []string{"https://example.invalid/one", "https://example.invalid/two", "https://example.invalid/sub"} {
		if x := add(base+1, "Gamma", url, false); x.Error == nil || x.Error.Code != "conflict" {
			t.Fatal(x)
		}
	}
	if x := add(base+1, "Delta", "https://example.invalid/three", false); x.Data != (c.Revision{Revision: base + 2}) {
		t.Fatal(x)
	}
	if x := add(base, "Delta", "https://example.invalid/four", true); x.Error == nil || x.Error.Code != "conflict" {
		t.Fatal(x)
	}
	d := call("config.diff", map[string]any{"revision": base + 2}).Data.(c.Diff)
	if d.Active.Revision != base || len(d.Active.Subscriptions) != 2 {
		t.Fatal("active")
	}
	if d.Draft.Revision != base+2 || len(d.Draft.Subscriptions) != 4 {
		t.Fatal("draft")
	}
	if d.Draft.Subscriptions[0].Name != "Alpha" || !d.Draft.Subscriptions[0].Enabled || d.Draft.Subscriptions[0].URLRef != alpha {
		t.Fatal("alpha lost")
	}
	if d.Draft.Subscriptions[1].Name != "Beta" || d.Draft.Subscriptions[1].Enabled || d.Draft.Subscriptions[1].URLRef != beta {
		t.Fatal("beta lost")
	}
	if d.Draft.Subscriptions[2].Name != "Gamma" || d.Draft.Subscriptions[3].Name != "Delta" || d.Draft.Subscriptions[3].Enabled {
		t.Fatal("order")
	}
	if m.urls.pending == nil || !m.urls.pending.Has(r.Profile.ID, d.Draft.Subscriptions[2].URLRef) || !m.urls.pending.Has(r.Profile.ID, d.Draft.Subscriptions[3].URLRef) {
		t.Fatal("staging")
	}
	again, err := v.BeginURLs(r.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	againHas := func(ref string) bool { return again.Has(r.Profile.ID, ref) }
	if !againHas(alpha) || !againHas(beta) || againHas(d.Draft.Subscriptions[2].URLRef) || againHas(d.Draft.Subscriptions[3].URLRef) {
		t.Fatal("premature")
	}
	if s.p.Revision != base || len(s.p.Subscriptions) != 2 {
		t.Fatal("active mutated")
	}
	if x := call("config.cancel", map[string]any{"revision": base + 2}); x.Data != (c.Revision{Revision: base}) {
		t.Fatal(x)
	}
	if m.urls.pending != nil {
		t.Fatal("pending after cancel")
	}
	after, err := v.BeginURLs(r.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	afterHas := func(ref string) bool { return after.Has(r.Profile.ID, ref) }
	if !afterHas(alpha) || !afterHas(beta) || afterHas(d.Draft.Subscriptions[2].URLRef) || afterHas(d.Draft.Subscriptions[3].URLRef) {
		t.Fatal("cancel persistence")
	}
	if s.p.Revision != base || len(s.p.Subscriptions) != 2 {
		t.Fatal("cancel state")
	}
	if x := add(base, "Gamma", "https://example.invalid/sub", true); x.Data != (c.Revision{Revision: base + 3}) {
		t.Fatal(x)
	}
	next := call("config.diff", map[string]any{"revision": base + 3}).Data.(c.Diff)
	if next.Draft.Revision != base+3 || len(next.Draft.Subscriptions) != 3 || next.Active.Revision != base || len(next.Active.Subscriptions) != 2 {
		t.Fatal("re-add")
	}
	gamma := ""
	live := 0
	for _, sub := range next.Draft.Subscriptions {
		switch sub.Name {
		case "Alpha":
			if !sub.Enabled || sub.URLRef != alpha {
				t.Fatal("alpha")
			}
		case "Beta":
			if sub.Enabled || sub.URLRef != beta {
				t.Fatal("beta")
			}
		default:
			if sub.Name != "Gamma" || !sub.Enabled {
				t.Fatal("gamma")
			}
			gamma = sub.URLRef
		}
		if sub.Enabled {
			live++
		}
	}
	if gamma == "" || gamma == d.Draft.Subscriptions[2].URLRef || live != 2 {
		t.Fatal("enabled")
	}
	if m.urls.pending == nil || !m.urls.pending.Has(r.Profile.ID, gamma) {
		t.Fatal("pending")
	}
	reopened, err := v.BeginURLs(r.Profile.ID)
	if err != nil {
		t.Fatal(err)
	}
	reopenedHas := func(ref string) bool { return reopened.Has(r.Profile.ID, ref) }
	if !reopenedHas(alpha) || !reopenedHas(beta) || reopenedHas(gamma) {
		t.Fatal("premature")
	}
	if s.p.Revision != base || len(s.p.Subscriptions) != 2 {
		t.Fatal("active")
	}
}

func TestSubscriptionReplace(t *testing.T) {
	r, _ := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	p := *r.Profile
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	seed, err := v.BeginURLs(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := seed.Put("https://example.invalid/a")
	b, _ := seed.Put("https://example.invalid/b")
	if seed.Commit() != nil {
		t.Fatal("seed")
	}
	p.Subscriptions = []model.Subscription{{ID: "first", Name: "First", URLRef: a, Enabled: true}, {ID: "second", Name: "Second", URLRef: b, Enabled: true}}
	p.Servers[0].SubscriptionID = "first"
	if p.Validate() != nil {
		t.Fatal("bad fixture")
	}
	state := &testProfile{p}
	g := grants{replaceMethod: true, refreshMethod: true, "config.save": true, "config.cancel": true, "config.diff": true}
	m := NewManager(g, state)
	m.EnableSubscriptions(v, &subscription.Updater{})
	change := func(rev uint64, id, path string) c.Reply {
		raw, _ := json.Marshal(map[string]any{"revision": rev, "id": id, "name": "Updated", "url": "https://example.invalid/" + path, "enabled": false})
		x := m.Call(context.Background(), testSID, replaceMethod, raw)
		out, _ := json.Marshal(x)
		if strings.Contains(string(out), "example.invalid") {
			t.Fatal("URL echoed")
		}
		return x
	}
	for _, grant := range []string{replaceMethod, refreshMethod, "config.save"} {
		g[grant] = false
		if x := change(1, "first", "c"); x.Error == nil || x.Error.Code != "forbidden" {
			t.Fatal(grant)
		}
		g[grant] = true
	}
	for _, id := range []string{"first", "missing", ""} {
		if x := change(1, id, "b"); x.Error == nil || m.draft != nil {
			t.Fatal("accepted duplicate or invalid target")
		}
	}
	if x := change(1, "first", "c"); x.Data != (c.Revision{Revision: 2}) {
		t.Fatal(x.Error)
	}
	first := m.draft.Subscriptions[0]
	if first.ID != "first" || first.Enabled || first.URLRef == a || first.Name != "Updated" || m.draft.Subscriptions[1] != p.Subscriptions[1] || len(m.draft.Subscriptions) != 2 {
		t.Fatal("incorrect edit")
	}
	before := p
	after := *m.draft
	after.Subscriptions = p.Subscriptions
	after.Revision = p.Revision
	left, _ := json.Marshal(before)
	right, _ := json.Marshal(after)
	if string(left) != string(right) || state.p.Subscriptions[0].URLRef != a {
		t.Fatal("changed routes, server or active subscription")
	}
	if x := change(1, "first", "d"); x.Error == nil || x.Error.Code != "conflict" {
		t.Fatal("stale revision accepted")
	}
	if x := change(2, "first", "d"); x.Data != (c.Revision{Revision: 3}) || m.urls.pending.Has(p.ID, first.URLRef) {
		t.Fatal("obsolete staged address retained")
	}
	if x := m.Call(context.Background(), testSID, "config.cancel", []byte(`{"revision":3}`)); x.Error != nil || m.draft != nil || m.urls.pending != nil {
		t.Fatal("cancel failed")
	}
	if x := change(1, "first", "e"); x.Data != (c.Revision{Revision: 4}) {
		t.Fatal("restage failed")
	}
	if m.persistURLs(*m.draft) != nil {
		t.Fatal("persist")
	}
	index, err := v.BeginURLs(p.ID)
	if err != nil || !index.Has(p.ID, a) || !index.Has(p.ID, b) || !index.Has(p.ID, m.draft.Subscriptions[0].URLRef) || index.Has(p.ID, first.URLRef) {
		t.Fatal("history or current reference lost")
	}
}
