package api

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/nikki"
	"github.com/wellboard/wellboard/internal/store"
)

func TestLuCINikkiMultiSourceImport(t *testing.T) {
	const first = "https://example.invalid/feed?token=syntheticalpha"
	const second = "https://example.invalid/feed?token=syntheticbeta"
	const third = "https://example.invalid/another?token=syntheticgamma"
	const label = "Provider 2"
	req, ok := decodeCall("config.save", catalog["config.save"], loadExamples(t)["config.save"].Request)
	if !ok || req.Profile == nil {
		t.Fatal("invalid profile fixture")
	}
	req.Profile.Subscriptions = model.List[model.Subscription]{}
	s := &testProfile{*req.Profile}
	v := store.Vault{Root: filepath.Join(t.TempDir(), "profiles")}
	g := grants{previewMethod: true, importMethod: true, "config.save": true, "config.diff": true, "config.apply": true, "tasks.get": true}
	m := NewManager(g, s)
	m.EnableNikki(v)
	m.nikki.uci = func(context.Context) ([]nikki.SubscriptionEntry, error) {
		return []nikki.SubscriptionEntry{{URL: first, Name: label}, {URL: second, Name: label}}, errors.New("synthetic malformed neighboring UCI section")
	}
	path := filepath.Join(t.TempDir(), "runtime.yaml")
	if err := os.WriteFile(path, []byte(`proxy-providers:
  duplicate: {type: http, url: "`+first+`"}
  extra: {type: http, url: "`+third+`"}
  broken: {type: http, url: "https://user@example.invalid/feed"}
`), 0600); err != nil {
		t.Fatal(err)
	}
	m.nikki.paths = func() []string { return []string{path} }
	call := func(method string, req c.Request) c.Reply {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		for {
			raw, err := json.Marshal(req)
			if err != nil {
				t.Fatal(err)
			}
			x := m.Call(ctx, testSID, method, raw)
			encoded, err := json.Marshal(x)
			if err != nil {
				t.Fatal(err)
			}
			for _, secret := range []string{"example.invalid", "syntheticalpha", "syntheticbeta", "syntheticgamma"} {
				if strings.Contains(string(encoded), secret) {
					t.Fatal("private subscription data in RPC reply")
				}
			}
			task, ok := x.Data.(c.Task)
			if !ok {
				return x
			}
			if task.State != "running" {
				return c.Reply{Error: task.Error, Data: task.Result}
			}
			select {
			case <-ctx.Done():
				t.Fatal("RPC task timed out")
			case <-time.After(time.Millisecond):
			}
			method, req = "tasks.get", c.Request{ID: task.ID}
		}
	}
	x := call(previewMethod, c.Request{})
	preview, ok := x.Data.(c.NikkiPreview)
	if x.Error != nil || !ok || preview.Unique != 3 || preview.Skipped != 2 || len(preview.Names) != 3 || preview.Names[0] != label || preview.Names[1] != label || preview.Names[2] != "Nikki 3" {
		t.Fatal("wrong multi-source preview")
	}
	if m.draft != nil {
		t.Fatal("preview changed draft")
	}
	g[importMethod] = false
	if x := call(importMethod, c.Request{Revision: req.Profile.Revision, ID: preview.ID}); x.Error == nil || x.Error.Code != "forbidden" {
		t.Fatal("missing import permission accepted")
	}
	g[importMethod] = true
	x = call(importMethod, c.Request{Revision: req.Profile.Revision, ID: preview.ID})
	result, ok := x.Data.(c.NikkiImport)
	if x.Error != nil || !ok || result.Added != 3 || len(s.p.Subscriptions) != 0 {
		t.Fatal("sources not staged independently")
	}
	x = call("config.diff", c.Request{Revision: result.Revision})
	diff, ok := x.Data.(c.Diff)
	if x.Error != nil || !ok || len(diff.Draft.Subscriptions) != 3 {
		t.Fatal("missing draft sources")
	}
	seen := map[string]bool{}
	for i, sub := range diff.Draft.Subscriptions {
		if sub.Name != preview.Names[i] || !sub.Enabled || seen[sub.ID] || seen[sub.URLRef] {
			t.Fatal("lost source identity or name")
		}
		seen[sub.ID], seen[sub.URLRef] = true, true
	}
	if x := call(importMethod, c.Request{Revision: result.Revision, ID: preview.ID}); x.Error != nil || x.Data != (c.NikkiImport{Revision: result.Revision}) {
		t.Fatal("repeat import duplicated sources")
	}
	if x := call("config.apply", c.Request{Revision: result.Revision}); x.Error != nil {
		t.Fatal("apply failed", x.Error.Code)
	}
	if len(s.p.Subscriptions) != 3 {
		t.Fatal("missing applied sources")
	}
	for i, want := range []string{first, second, third} {
		if err := v.WithURL(s.p.ID, s.p.Subscriptions[i].URLRef, func(got string) error {
			if got != want {
				return errors.New("wrong source mapping")
			}
			return nil
		}); err != nil {
			t.Fatal("incorrect persisted URL mapping", i)
		}
	}
}
