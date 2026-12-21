package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/sources"
	"github.com/wellboard/wellboard/internal/store"
)

func TestRuleSetScheduleInvalidatesCacheAfterRestore(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	dir := filepath.Join(root, "sources")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	vault := store.Vault{Root: filepath.Join(root, "profiles")}
	dataA := []byte("domain,a.invalid\n")
	refA, err := vault.PutRuleSet(dataA)
	if err != nil {
		t.Fatal(err)
	}
	p := model.Profile{
		ID: "profile", Revision: 1, SchemaVersion: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"},
		RuleSources: []model.RuleSource{{ID: "sites", Kind: "domain", Name: "Sites", URLRef: refA}},
	}
	resolve := func(_ context.Context, p model.Profile) (apply.Change, error) {
		src := p.RuleSources[0]
		data, err := os.ReadFile(filepath.Join(dir, src.URLRef))
		if err != nil {
			return apply.Change{}, err
		}
		raw, err := json.Marshal(p)
		key := store.Digest(data)
		return apply.Change{Plan: apply.Plan{Profile: raw, Sources: map[string]string{src.ID: key}}, Blobs: map[string][]byte{key: data}}, err
	}
	safe := apply.NewSafe(vault, new(autoRuntime), 0)
	initial, err := resolve(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if err := safe.Bootstrap(initial, p.Revision); err != nil {
		t.Fatal(err)
	}
	if err := safe.Recover(); err != nil {
		t.Fatal(err)
	}
	adapter := apply.Adapter[model.Profile, model.ApplyTransaction]{Manager: safe, Resolve: resolve}
	m := NewManager(grants{}, adapter)
	m.EnableNikki(vault)

	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		validator := r.Header.Get("If-None-Match")
		switch n {
		case 1:
			if validator != "" {
				t.Error("initial request was conditional")
			}
			w.Header().Set("ETag", `"b"`)
			fmt.Fprint(w, "payload: [b.invalid]")
		case 2:
			if validator != `"b"` {
				t.Error("scheduler lost its own committed validator")
			}
			w.WriteHeader(http.StatusNotModified)
		case 3:
			if validator != "" || r.Header.Get("If-Modified-Since") != "" {
				t.Error("request after restore used stale validators")
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"a"`)
			fmt.Fprint(w, "payload: [a.invalid]")
		default:
			t.Errorf("unexpected request %d", n)
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	origin := store.RuleOrigin{Profile: p.ID, Source: "sites", Kind: "domain", Ref: refA, URL: srv.URL + "/list", Interval: 60}
	if err := vault.SaveRuleOrigin(origin); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(root, "cache")
	if err := os.Mkdir(cache, 0700); err != nil {
		t.Fatal(err)
	}
	loader := sources.Loader{Dir: cache, Transport: srv.Client().Transport}
	q := ruleQueue{}
	defer q.clear(loader)
	now := time.Unix(1800000000, 0)
	tick := func(elapsed time.Duration, want string, calls int32) {
		t.Helper()
		if got := m.runDueRuleSet(ctx, loader, q, now.Add(elapsed)); got != want || requests.Load() != calls {
			t.Fatalf("at %s: got %s with %d requests, want %s with %d", elapsed, got, requests.Load(), want, calls)
		}
	}
	tick(0, "idle", 0)
	tick(time.Minute, "updated", 1)
	active, err := adapter.Active(ctx)
	if err != nil || active.Revision != 2 || active.RuleSources[0].URLRef == refA {
		t.Fatalf("B did not become active: %v", err)
	}
	cached, err := os.ReadDir(loader.Dir)
	if err != nil || len(cached) != 1 {
		t.Fatalf("expected one cached B file: %v, %v", cached, err)
	}
	cacheB := filepath.Join(loader.Dir, cached[0].Name())
	tick(2*time.Minute, "unchanged", 2)

	restore, err := safe.Restore(active.Revision, 1, "manager")
	if err != nil || restore.State != "WAITING_CONFIRMATION" {
		t.Fatalf("restore: state %s, error %v", restore.State, err)
	}
	if err := safe.Decide(restore.ID, true); err != nil {
		t.Fatal(err)
	}
	checkRestored := func() {
		t.Helper()
		current, err := adapter.Active(ctx)
		if err != nil || current.Revision != 3 || current.RuleSources[0].URLRef != refA {
			t.Fatalf("expected restored A at revision 3: %v", err)
		}
		journal, err := vault.Read()
		if err != nil || journal.Pending || journal.History[0].Reason != "restore" || journal.History[0].Sources["sites"] != store.Digest(dataA) {
			t.Fatalf("expected confirmed restore of A: %v", err)
		}
	}
	checkRestored()
	tick(3*time.Minute, "unchanged", 3)
	checkRestored()
	if _, err := os.Stat(cacheB); !os.IsNotExist(err) {
		t.Fatalf("stale cache B was not retired: %v", err)
	}
}
