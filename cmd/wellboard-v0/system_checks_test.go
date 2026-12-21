package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/api"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
)

type checkACL struct{ allowed, tasks atomic.Bool }

func (a *checkACL) Allowed(_ context.Context, _ string, method string) bool {
	return method == "tasks.get" && a.tasks.Load() || method == "diagnostics.run" && a.allowed.Load()
}

type testDiagnosticNetwork struct {
	err  error
	rows []c.WANChannel
}

func (n *testDiagnosticNetwork) VerifyActive(_ context.Context, id string, rev uint64, _ bool) error {
	if id != "private-name" || rev != 1 {
		return errors.New("wrong profile")
	}
	return n.err
}
func (n *testDiagnosticNetwork) Channels(_ context.Context, _ string, _ uint64) []c.WANChannel {
	return n.rows
}
func checkFixture(t *testing.T) *systemChecks {
	t.Helper()
	p := model.Profile{ID: "private-name", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "s1"}, Servers: []model.ProfileServer{{ID: "s1", Name: "private-server", Type: "ss", SecretRef: "private-ref"}}}
	raw, err := json.Marshal(p)
	if err != nil || !model.StrictJSON(raw, &p) || p.Validate() != nil {
		t.Fatal("bad fixture")
	}
	id := coreclient.ManifestIdentity{Revision: 1, SHA256: strings.Repeat("a", 64)}
	return &systemChecks{
		plan:          func(context.Context) (apply.Plan, error) { return apply.Plan{Profile: raw}, nil },
		lookup:        func(apply.Plan) (coreclient.ManifestIdentity, bool) { return id, true },
		live:          func(context.Context) (coreclient.ManifestIdentity, error) { return id, nil },
		network:       &testDiagnosticNetwork{rows: []c.WANChannel{{Network: "private-wan", Link: "up", Route: "matched", Tracking: "online"}}},
		subscriptions: func(model.Profile) []c.SubscriptionCheck { return nil }, diskDir: t.TempDir(), slot: make(chan struct{}, 1),
	}
}
func TestDiagnosticsRPC(t *testing.T) {
	acl := new(checkACL)
	m := api.NewManager(acl, nil)
	mod := checkFixture(t)
	if err := m.Register("diagnostics.run", mod); err != nil {
		t.Fatal(err)
	}
	sid := strings.Repeat("a", 32)
	ctx := context.Background()
	call := func(payload string) c.Reply { return m.Call(ctx, sid, "diagnostics.run", []byte(payload)) }
	if r := call("{}"); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal(r)
	}
	acl.tasks.Store(true)
	if r := call("{}"); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal("task read alone must not authorize diagnostics")
	}
	acl.tasks.Store(false)
	acl.allowed.Store(true)
	if r := call("{}"); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal("no task read grant")
	}
	acl.tasks.Store(true)
	if r := call(`{"url":"https://invalid.example"}`); r.Error == nil || r.Error.Code != "invalid" {
		t.Fatal(r)
	}
	r := call("{}")
	task, ok := r.Data.(c.Task)
	if !ok {
		t.Fatal(r)
	}
	q, _ := json.Marshal(c.Request{ID: task.ID})
	read := func(id string) c.Reply { return m.Call(ctx, id, "tasks.get", q) }
	for i := 0; i < 1000 && task.State == "running"; i++ {
		time.Sleep(time.Millisecond)
		task = read(sid).Data.(c.Task)
	}
	d, ok := task.Result.(c.Diagnostics)
	if task.State != "done" || !ok || d.Revision != 1 || !d.Healthy || len(d.Checks) != 7 || d.AvailableDiskKiB == nil || d.AvailableMemoryKiB == nil {
		t.Fatalf("unexpected result: %+v", task)
	}
	b, _ := json.Marshal(task)
	if bytes.Contains(b, []byte("private-")) || bytes.Contains(b, []byte(strings.Repeat("a", 64))) {
		t.Fatal("private data in task")
	}
	if r := read(strings.Repeat("b", 32)); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal("another user read task")
	}
	acl.allowed.Store(false)
	if r := read(sid); r.Error == nil || r.Error.Code != "forbidden" {
		t.Fatal("result visible after revocation")
	}
}
func TestDiagnosticsFailure(t *testing.T) {
	for _, tc := range []struct {
		id, state string
		mutate    func(*systemChecks)
	}{
		{"network", "failed", func(s *systemChecks) { s.network.(*testDiagnosticNetwork).err = errors.New("private-error") }},
		{"core", "failed", func(s *systemChecks) {
			s.live = func(context.Context) (coreclient.ManifestIdentity, error) {
				return coreclient.ManifestIdentity{Revision: 1, SHA256: strings.Repeat("b", 64)}, nil
			}
		}},
		{"core", "unknown", func(s *systemChecks) {
			s.lookup = func(apply.Plan) (coreclient.ManifestIdentity, bool) { return coreclient.ManifestIdentity{}, false }
		}},
		{"wan", "unknown", func(s *systemChecks) { s.network.(*testDiagnosticNetwork).rows = nil }},
		{"wan", "failed", func(s *systemChecks) {
			n := s.network.(*testDiagnosticNetwork)
			n.rows = append(n.rows, c.WANChannel{Link: "down"})
		}},
		{"disk", "unknown", func(s *systemChecks) { s.diskDir += "/absent" }},
	} {
		t.Run(tc.id+tc.state, func(t *testing.T) {
			s := checkFixture(t)
			tc.mutate(s)
			r, err := s.Run(context.Background(), "diagnostics.run", c.Request{})
			if err != nil {
				t.Fatal(err)
			}
			d := r.(c.Diagnostics)
			if d.Healthy {
				t.Fatal("false success")
			}
			for _, c := range d.Checks {
				if c.ID == tc.id && c.State == tc.state {
					return
				}
			}
			t.Fatal(d)
		})
	}
	s := checkFixture(t)
	before := s.plan
	calls := 0
	s.plan = func(ctx context.Context) (apply.Plan, error) {
		calls++
		p, e := before(ctx)
		if calls > 1 {
			p.Sources = map[string]string{"s1": "changed"}
		}
		return p, e
	}
	if r, err := s.Run(context.Background(), "diagnostics.run", c.Request{}); r != nil || !errors.Is(err, c.ErrConflict) {
		t.Fatal("accepted stale report")
	}
}
func TestDiagnosticsLiveDrift(t *testing.T) {
	for _, mode := range []string{"core", "network", "wan"} {
		t.Run(mode, func(t *testing.T) {
			s := checkFixture(t)
			network := s.network.(*testDiagnosticNetwork)
			live := s.live
			reads := 0
			s.live = func(ctx context.Context) (coreclient.ManifestIdentity, error) {
				reads++
				switch mode {
				case "core":
					if reads == 2 {
						return coreclient.ManifestIdentity{}, errors.New("offline")
					}
				case "network":
					network.err = errors.New("drift")
				case "wan":
					network.rows = []c.WANChannel{{Link: "down"}}
				}
				return live(ctx)
			}
			if r, err := s.Run(context.Background(), "diagnostics.run", c.Request{}); r != nil || !errors.Is(err, c.ErrConflict) {
				t.Fatal("accepted stale", mode, r, err)
			}
		})
	}
}
func TestDiagnosticEvidence(t *testing.T) {
	p := model.Profile{Subscriptions: []model.Subscription{{ID: "sub", Enabled: true, AutoMinutes: 10}}}
	rows := []c.SubscriptionCheck{{ID: "sub", Attempt: 1, Success: 1, Result: "unchanged", Next: 601}}
	if subscriptionState(p, rows, 2) != "ok" || subscriptionState(p, rows, 601) != "unknown" || subscriptionState(p, nil, 10) != "unknown" {
		t.Fatal("stale or absent evidence")
	}
	p.Subscriptions[0].ExpiresAt = 2
	if subscriptionState(p, rows, 3) != "failed" {
		t.Fatal("expired subscription")
	}
	zero := uint64(0)
	if resourceState(&zero) != "failed" || resourceState(nil) != "unknown" {
		t.Fatal("empty disk")
	}
	if wanState([]c.WANChannel{{Link: "up", Route: "matched", Tracking: "unknown"}}) != "unknown" {
		t.Fatal("no tracking")
	}
}
