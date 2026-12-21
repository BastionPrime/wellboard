package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	rulecatalog "github.com/wellboard/wellboard/internal/catalog"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/sources"
	"github.com/wellboard/wellboard/internal/store"
)

func TestRuleSetPublication(t *testing.T) {
	for _, scenario := range []string{"commit", "unchanged", "invalid", "health", "draft", "rotate", "cleanup_retry", "wrong_ref", "cached_rollback", "not_modified", "schedule", "manual_only", "manual_task", "manual_rpc", "pin_drift", "neighbor_drift", "neighbor_stable", "revoked", "revoke_on_resolve"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			dir := filepath.Join(root, "sources")
			cache := filepath.Join(root, "cache")
			for _, path := range []string{dir, cache} {
				if err := os.Mkdir(path, 0700); err != nil {
					t.Fatal(err)
				}
			}
			v := store.Vault{Root: filepath.Join(root, "profiles")}
			oldData := []byte("domain,old.invalid\n")
			ref, err := v.PutRuleSet(oldData)
			if err != nil {
				t.Fatal(err)
			}
			p := model.Profile{ID: "profile", Revision: 1, SchemaVersion: 1, DefaultAction: model.RouteAction{Kind: "BLOCK"}, RuleSources: []model.RuleSource{{ID: "sites", Kind: "domain", Name: "Sites", URLRef: ref}}}
			drift := false
			var revoked atomic.Bool
			neighbor := scenario == "neighbor_drift" || scenario == "neighbor_stable"
			if neighbor {
				other, e := v.PutRuleSet([]byte("domain,neighbor.invalid\n"))
				if e != nil {
					t.Fatal(e)
				}
				p.RuleSources = append(p.RuleSources, model.RuleSource{ID: "neighbor", Kind: "domain", Name: "Neighbor", URLRef: other})
			}
			resolve := func(ctx context.Context, p model.Profile) (apply.Change, error) {
				b, e := os.ReadFile(filepath.Join(dir, p.RuleSources[0].URLRef))
				if e != nil {
					return apply.Change{}, e
				}
				if _, e = rulecatalog.Parse(string(b)); e != nil {
					return apply.Change{}, e
				}
				key := store.Digest(b)
				if drift {
					key = store.Digest([]byte("domain,wrong.invalid\n"))
				}
				raw, e := json.Marshal(p)
				change := apply.Change{Plan: apply.Plan{Profile: raw, Sources: map[string]string{"sites": key}}, Blobs: map[string][]byte{key: b}}
				if neighbor {
					other, err := os.ReadFile(filepath.Join(dir, p.RuleSources[1].URLRef))
					if err != nil {
						return apply.Change{}, err
					}
					if scenario == "neighbor_drift" && p.Revision > 1 {
						other = []byte("domain,changed.invalid\n")
					}
					pin := store.Digest(other)
					change.Sources["neighbor"] = pin
					change.Blobs[pin] = other
				}
				if scenario == "revoke_on_resolve" && p.Revision > 1 {
					revoked.Store(true)
				}
				return change, e
			}
			rt := new(autoRuntime)
			sm := apply.NewSafe(v, rt, 0)
			base, e := resolve(ctx, p)
			if e != nil {
				t.Fatal(e)
			}
			if e = sm.Bootstrap(base, 1); e != nil {
				t.Fatal(e)
			}
			if e = sm.Recover(); e != nil {
				t.Fatal(e)
			}
			a := apply.Adapter[model.Profile, model.ApplyTransaction]{Manager: sm, Resolve: resolve}
			m := NewManager(grants{"config.save": true}, a)
			m.EnableNikki(v)
			var calls atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				if scenario == "revoked" {
					revoked.Store(true)
				}
				if scenario == "not_modified" || scenario == "schedule" {
					if n > 1 {
						if r.Header.Get("If-None-Match") != `"v1"` {
							t.Error("missing validator")
						}
						w.WriteHeader(304)
						return
					}
					w.Header().Set("ETag", `"v1"`)
				}
				if scenario == "draft" {
					current, e := m.store.Active(ctx)
					if e != nil {
						t.Error(e)
						return
					}
					current.RuleSources[0].Name = "Manual edit"
					b, _ := json.Marshal(map[string]any{"profile": current, "revision": 1})
					reply := m.Call(ctx, testSID, "config.save", b)
					if reply.Error != nil {
						t.Error(reply.Error.Code)
					}
				}
				switch scenario {
				case "unchanged":
					fmt.Fprint(w, "payload: [old.invalid]")
				case "invalid":
					fmt.Fprint(w, "payload: []")
				default:
					fmt.Fprintf(w, "payload: [new%d.invalid]", n)
				}
			}))
			defer server.Close()
			loader := sources.Loader{Dir: cache, Transport: server.Client().Transport}
			src := sources.Source{ID: "sites", URL: server.URL + "/rules?key=private-test", Kind: "domain", Format: "yaml", MaxDownload: 4096, MaxExpanded: 4096}
			interval := 60
			if scenario == "manual_only" {
				interval = 0
			}
			if err := v.SaveRuleOrigin(store.RuleOrigin{Profile: p.ID, Source: src.ID, Kind: src.Kind, Ref: ref, URL: src.URL, Interval: interval}); err != nil {
				t.Fatal(err)
			}
			if scenario == "schedule" || scenario == "manual_only" {
				q := ruleQueue{}
				defer q.clear(loader)
				now := time.Unix(1800000000, 0)
				check := func(seconds int, status string, requests int32) {
					t.Helper()
					got := m.runDueRuleSet(ctx, loader, q, now.Add(time.Duration(seconds)*time.Second))
					if got != status || calls.Load() != requests {
						t.Fatalf("at %d: status %s, requests %d", seconds, got, calls.Load())
					}
				}
				check(0, "idle", 0)
				check(59, "idle", 0)
				if scenario == "manual_only" {
					check(600, "idle", 0)
					return
				}
				check(60, "updated", 1)
				check(61, "idle", 1)
				check(119, "idle", 1)
				check(120, "unchanged", 2)
				active, e := a.Active(ctx)
				if e != nil || active.Revision != 2 || active.RuleSources[0].URLRef == ref {
					t.Fatal("refresh not published")
				}
				saved, e := v.RuleOrigin(active.ID, active.RuleSources[0])
				if e != nil || saved.URL != src.URL || saved.Interval != 60 {
					t.Fatal("binding lost")
				}
				m.draft = &active
				check(180, "deferred", 2)
				m.draft = nil
				check(181, "unchanged", 3)
				q.clear(loader)
				check(182, "idle", 3)
				check(241, "idle", 3)
				if _, err := v.RuleOrigin("other", active.RuleSources[0]); err == nil {
					t.Fatal("wrong profile")
				}
				return
			}
			if scenario == "cleanup_retry" {
				m.access = grants{ruleRefreshMethod: true, "config.get": true, "config.save": true, "config.apply": true, "tasks.get": true}
				oldOrigin := filepath.Join(v.Root, "rule-origins", ref)
				for rev := uint64(1); rev <= 6; rev++ {
					if rev == 6 {
						if err := os.Chmod(oldOrigin, 0400); err != nil {
							t.Fatal(err)
						}
					}
					got := m.manualRuleSetWith(ctx, testSID, c.Request{ID: src.ID, Revision: rev}, loader)
					if got.Error != nil || got.Data != (c.Revision{Revision: rev + 1}) {
						t.Fatal("durable publication reported as failed", rev, got.Error)
					}
				}
				verify := func(revision uint64, queued int) {
					t.Helper()
					j, e := v.Read()
					if e != nil || j.Pending || len(j.History) != 6 || j.History[0].Revision != revision || len(j.RuleRetirements) != queued || v.Check(j.History) != nil {
						t.Fatal("invalid history", e)
					}
					for _, snap := range j.History {
						raw, e := v.Profile(snap)
						var current model.Profile
						if e != nil || json.Unmarshal(raw, &current) != nil {
							t.Fatal("lost snapshot")
						}
						if _, e = v.RuleOrigin(current.ID, current.RuleSources[0]); e != nil {
							t.Fatal("removed live binding", e)
						}
					}
				}
				verify(7, 1)
				recovered := apply.NewSafe(v, rt, 0)
				if err := recovered.Recover(); err != nil || recovered.Status().Revision != 7 || recovered.Status().State != "COMMITTED" {
					t.Fatal("cleanup prevented recovery", err)
				}
				verify(7, 1)
				restore, err := recovered.Restore(7, 1, "tester")
				if err != nil {
					t.Fatal(err)
				}
				if err := recovered.Decide(restore.ID, false); err != nil || recovered.Status().State != "ROLLED_BACK" {
					t.Fatal("cleanup prevented rollback", err)
				}
				verify(9, 1)
				if err := os.Chmod(oldOrigin, 0600); err != nil {
					t.Fatal(err)
				}
				if err := recovered.Recover(); err != nil {
					t.Fatal(err)
				}
				verify(9, 0)
				if _, err := os.Stat(oldOrigin); !os.IsNotExist(err) {
					t.Fatal("cleanup never retried")
				}
				return
			}
			if scenario == "manual_task" {
				m.access = grants{ruleRefreshMethod: true, "config.get": true, "config.save": true, "config.apply": true, "tasks.get": true}
				transport := http.DefaultTransport
				http.DefaultTransport = server.Client().Transport
				defer func() { http.DefaultTransport = transport }()
				reply := m.Call(ctx, testSID, ruleRefreshMethod, []byte(`{"id":"sites","revision":1}`))
				if reply.Error != nil {
					t.Fatal(reply.Error)
				}
				task := reply.Data.(c.Task)
				if task.State != "running" || task.Method != ruleRefreshMethod || task.ID == "" {
					t.Fatal("invalid start")
				}
				arg, _ := json.Marshal(map[string]string{"id": task.ID})
				deadline := time.Now().Add(4 * time.Second)
				for task.State == "running" && time.Now().Before(deadline) {
					time.Sleep(10 * time.Millisecond)
					poll := m.Call(ctx, testSID, "tasks.get", arg)
					if poll.Error != nil {
						t.Fatal(poll.Error)
					}
					task = poll.Data.(c.Task)
				}
				if task.State != "done" || task.Result != (c.Revision{Revision: 2}) || task.Error != nil || calls.Load() != 1 {
					t.Fatal("publication", task.State, task.Error, calls.Load())
				}
				response := m.Call(ctx, testSID, "config.get", []byte(`{}`))
				if response.Error != nil {
					t.Fatal(response.Error)
				}
				active := response.Data.(model.Profile)
				if active.Revision != 2 || active.RuleSources[0].URLRef == ref || m.draft != nil {
					t.Fatal("wrong live revision")
				}
				raw, err := json.Marshal([]any{task, response})
				if err != nil || strings.Contains(string(raw), "private-test") || strings.Contains(string(raw), server.URL) {
					t.Fatal("origin exposed")
				}
				j, err := v.Read()
				if err != nil || j.Pending || j.History[0].Initiator != "rpcd" || j.History[0].Sources["sites"] != store.Digest([]byte("domain,new1.invalid\n")) {
					t.Fatal("wrong active pin")
				}
				return
			}
			if scenario == "manual_rpc" || scenario == "revoked" || scenario == "pin_drift" || scenario == "revoke_on_resolve" {
				m.access = ruleTestAccess{&revoked}
				req := c.Request{ID: src.ID, Revision: 1}
				if got := m.manualRuleSetWith(ctx, testSID, c.Request{ID: src.ID, Revision: 5}, loader); got.Error == nil || got.Error.Code != "conflict" || calls.Load() != 0 {
					t.Fatal("wrong revision")
				}
				for _, field := range []string{"config.apply", "config.save", "config.get", "tasks.get", ruleRefreshMethod} {
					g := grants{"config.apply": true, "config.save": true, "config.get": true, "tasks.get": true, ruleRefreshMethod: true}
					delete(g, field)
					m.access = g
					got := m.manualRuleSetWith(ctx, testSID, req, loader)
					if got.Error == nil || got.Error.Code != "forbidden" || calls.Load() != 0 {
						t.Fatal("missing permission", field)
					}
				}
				m.access = ruleTestAccess{&revoked}
				drift = scenario == "pin_drift"
				got := m.manualRuleSetWith(ctx, testSID, req, loader)
				j, e := v.Read()
				if e != nil || j.Pending || v.Check(j.History) != nil || calls.Load() != 1 {
					t.Fatal("journal or calls", e)
				}
				if scenario == "revoke_on_resolve" && (!revoked.Load() || got.Error == nil || got.Error.Code != "forbidden") {
					t.Fatal("access revoked before begin")
				}
				if scenario == "manual_rpc" {
					if got.Error != nil || got.Data.(c.Revision).Revision != 2 || j.History[0].Initiator != "rpcd" || j.History[0].Reason != "ruleset_refresh" {
						t.Fatal("manual commit", got.Error)
					}
				} else if got.Error == nil || j.History[0].Revision != 1 || j.History[0].Sources["sites"] != store.Digest(oldData) {
					t.Fatal("unauthorized or mismatched content published")
				}
				if entries, err := os.ReadDir(cache); err != nil || len(entries) != 0 {
					t.Fatal("manual cache retained")
				}
				return
			}
			rt.fail = scenario == "health"
			if scenario == "wrong_ref" {
				ref = "stale"
			}
			want := map[string]string{"commit": "updated", "unchanged": "unchanged", "invalid": "fetch_failed", "health": "apply_failed", "draft": "deferred", "rotate": "updated", "wrong_ref": "invalid", "neighbor_drift": "apply_failed", "neighbor_stable": "updated"}[scenario]
			attempts := 1
			if scenario == "cached_rollback" || scenario == "not_modified" {
				attempts = 2
				want = "updated"
			}
			if scenario == "rotate" {
				attempts = 8
			}
			var version sources.RuleSetVersion
			for n := 1; n <= attempts; n++ {
				if n == 2 && scenario == "cached_rollback" {
					rt.fail = true
					want = "apply_failed"
				}
				if n == 2 && scenario == "not_modified" {
					want = "unchanged"
				}
				got, status := m.refreshRuleSet(ctx, loader, src, p.ID, ref, version)
				if status != want {
					t.Fatalf("attempt %d: %s, expected %s", n, status, want)
				}
				if n == 2 && (scenario == "cached_rollback" || scenario == "not_modified") {
					if got.Path != version.Path {
						t.Fatal("cache replaced")
					}
					if b, err := os.ReadFile(got.Path); err != nil || string(b) != "payload: [new1.invalid]" {
						t.Fatal("previous cache lost")
					}
				}
				if status == "updated" || status == "unchanged" {
					version = got
				} else if got != version {
					t.Fatal("cache replaced on failure")
				}
				j, e := v.Read()
				if e != nil || j.Pending || v.Check(j.History) != nil {
					t.Fatal("journal", e)
				}
				active, e := a.Active(ctx)
				if e != nil {
					t.Fatal(e)
				}
				if neighbor && (active.RuleSources[1] != p.RuleSources[1] || j.History[0].Sources["neighbor"] != store.Digest([]byte("domain,neighbor.invalid\n"))) {
					t.Fatal("neighbor changed")
				}
				ref = active.RuleSources[0].URLRef
				bound, err := v.RuleOrigin(active.ID, active.RuleSources[0])
				if err != nil || bound.URL != src.URL || bound.Interval != 60 {
					t.Fatal("lost private binding")
				}
				files, err := os.ReadDir(filepath.Join(v.Root, "rule-origins"))
				if err != nil || len(files) != len(j.History) {
					t.Fatal("origin rotation")
				}
				expected := string(oldData)
				rev := uint64(1)
				if status == "updated" {
					expected = fmt.Sprintf("domain,new%d.invalid\n", n)
					rev += uint64(n)
					if j.History[0].Reason != "ruleset_refresh" || j.History[0].Initiator != "scheduler" || j.Result != "COMMITTED" {
						t.Fatal("incorrect transaction")
					}
				}
				if n == 2 && (scenario == "cached_rollback" || scenario == "not_modified") {
					expected = "domain,new1.invalid\n"
					rev = 2
					if scenario == "cached_rollback" {
						rev = 4
						if j.Result != "ROLLED_BACK" {
							t.Fatal("not rolled back")
						}
					}
				}
				if scenario == "health" {
					rev = 3
					if j.Result != "ROLLED_BACK" {
						t.Fatal("no rollback")
					}
				}
				b, e := os.ReadFile(filepath.Join(dir, ref))
				if e != nil || string(b) != expected || store.Digest(b) != j.History[0].Sources["sites"] || active.Revision != rev {
					t.Fatal("wrong active list", e)
				}
				if scenario == "draft" && (m.draft == nil || m.draft.RuleSources[0].Name != "Manual edit") {
					t.Fatal("lost draft")
				}
				if scenario == "wrong_ref" && calls.Load() != 0 {
					t.Fatal("stale source fetched")
				}
				if raw, _ := json.Marshal(j); strings.Contains(string(raw), "private-test") {
					t.Fatal("URL in journal")
				}
				cached, cacheErr := os.ReadDir(cache)
				expectedFiles := 0
				if version.Path != "" {
					expectedFiles = 1
				}
				if cacheErr != nil || len(cached) != expectedFiles {
					t.Fatalf("attempt %d: %d temporary files, expected %d", n, len(cached), expectedFiles)
				}
				entries, e := os.ReadDir(dir)
				expectedSources := len(j.History)
				if neighbor {
					expectedSources++
				}
				if e != nil || len(entries) != expectedSources {
					t.Fatalf("source count %d vs %d", len(entries), expectedSources)
				}
				for _, snap := range j.History {
					raw, e := v.Profile(snap)
					var prior model.Profile
					if e != nil || json.Unmarshal(raw, &prior) != nil {
						t.Fatal("history")
					}
					file, e := os.ReadFile(filepath.Join(dir, prior.RuleSources[0].URLRef))
					if e != nil || store.Digest(file) != snap.Sources["sites"] {
						t.Fatal("lost retained source")
					}
				}
			}
		})
	}
}

type ruleTestAccess struct{ revoked *atomic.Bool }

func (a ruleTestAccess) Allowed(_ context.Context, _ string, method string) bool {
	return method != "config.apply" || !a.revoked.Load()
}

func TestManualRuleTask(t *testing.T) {
	m, _, _ := scheduledFixture(t)
	m.access = grants{ruleRefreshMethod: true, "config.get": true, "config.save": true, "config.apply": true, "tasks.get": true}
	ctx := context.Background()
	for _, raw := range []string{`{"id":"sites"}`, `{"id":"sites","revision":1,"url":"https://invalid.invalid"}`} {
		if got := m.Call(ctx, testSID, ruleRefreshMethod, []byte(raw)); got.Error == nil || got.Error.Code != "invalid" {
			t.Fatal("accepted invalid request")
		}
	}
	result := m.Call(ctx, testSID, ruleRefreshMethod, []byte(`{"id":"sites","revision":2}`))
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	task := result.Data.(c.Task)
	arg, _ := json.Marshal(map[string]string{"id": task.ID})
	if got := m.Call(ctx, strings.Repeat("a", 32), "tasks.get", arg); got.Error == nil || got.Error.Code != "forbidden" {
		t.Fatal("task not bound to session")
	}
	for i := 0; i < 100; i++ {
		res := m.Call(ctx, testSID, "tasks.get", arg)
		if res.Error != nil {
			t.Fatal(res.Error)
		}
		task = res.Data.(c.Task)
		if task.State != "running" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if task.State != "failed" || task.Error == nil || task.Error.Code != "conflict" {
		t.Fatal(task.State, task.Error)
	}
}
