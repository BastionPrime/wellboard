package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"sync"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

type serverCheckRuntimeNetwork struct{}

func (serverCheckRuntimeNetwork) Check(context.Context, []byte) error   { return nil }
func (serverCheckRuntimeNetwork) Prepare(context.Context, []byte) error { return nil }
func (serverCheckRuntimeNetwork) Activate(context.Context) error        { return nil }
func (serverCheckRuntimeNetwork) Health(context.Context) error          { return nil }
func (serverCheckRuntimeNetwork) Hold(context.Context) error            { return nil }

func TestServerCheckVerifiedRuntime(t *testing.T) {
	ctx := context.Background()
	marshal := func(v any) []byte {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	change := func(name, source string) apply.Change {
		pin := store.Digest([]byte(source))
		p := model.Profile{ID: "runtime-test", SchemaVersion: 1, Revision: 1,
			DefaultAction: model.RouteAction{Kind: "SERVER", TargetID: "s1"},
			Servers:       []model.ProfileServer{{ID: "s1", Name: name, Type: "ss", SecretRef: "ref"}},
		}
		return apply.Change{Plan: apply.Plan{Profile: marshal(p), Sources: map[string]string{"s1": pin}},
			Blobs: map[string][]byte{pin: []byte(source)}}
	}
	baseline, candidate := change("Baseline", "synthetic baseline pin"), change("Candidate", "synthetic candidate pin")
	lease := "192.0.2.10"
	identity := func(plan apply.Plan) coreclient.ManifestIdentity {
		var p model.Profile
		if !model.StrictJSON(plan.Profile, &p) || p.Validate() != nil {
			t.Fatal("invalid fixture profile")
		}
		return coreclient.ManifestIdentity{Revision: p.Revision, SHA256: store.Digest(marshal(struct {
			Plan  apply.Plan
			Lease string
		}{plan, lease}))}
	}
	var normalized map[string]json.RawMessage
	if err := json.Unmarshal(baseline.Profile, &normalized); err != nil {
		t.Fatal(err)
	}
	initialPlan := apply.Plan{Profile: marshal(normalized), Sources: baseline.Sources}
	initial := identity(initialPlan)

	path := filepath.Join(t.TempDir(), "core.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	var mu sync.Mutex
	active := initial
	var checks []coreclient.ManifestIdentity
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "GET /version":
			w.Write([]byte(`{"version":"test"}`))
		case "GET /v0/config":
			json.NewEncoder(w).Encode(struct {
				coreclient.ManifestIdentity
				InFlight []coreclient.ManifestIdentity `json:"in_flight"`
			}{active, []coreclient.ManifestIdentity{}})
		case "POST /v0/config/check", "PUT /v0/config":
			var want coreclient.ManifestIdentity
			if json.NewDecoder(r.Body).Decode(&want) != nil || want.Revision <= active.Revision || len(want.SHA256) != 64 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if r.Method == http.MethodPut {
				active = want
			}
			w.WriteHeader(http.StatusNoContent)
		case "POST /v0/server-check":
			var req struct {
				coreclient.ManifestIdentity
				ID string `json:"id"`
			}
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.ID != "s1" || req.ManifestIdentity != active {
				t.Error("server-check sent the wrong manifest or server")
				w.WriteHeader(http.StatusConflict)
				return
			}
			checks = append(checks, req.ManifestIdentity)
			json.NewEncoder(w).Encode(struct {
				coreclient.ManifestIdentity
				ID    string `json:"id"`
				Delay int    `json:"delay_ms"`
			}{active, req.ID, 27})
		default:
			t.Error("unexpected Unix controller request")
			w.WriteHeader(http.StatusNotFound)
		}
	})}
	go srv.Serve(l)
	defer srv.Close()

	compiles := 0
	rt := apply.Local{Core: coreclient.New(path), Network: serverCheckRuntimeNetwork{}, Verified: new(apply.VerifiedManifest),
		Compile: func(_ context.Context, plan apply.Plan) ([]byte, []byte, error) {
			compiles++
			return marshal(identity(plan)), []byte(`{}`), nil
		},
		Probe: func(context.Context, apply.Plan) error { return nil },
	}
	sm := apply.NewSafe(store.Vault{Root: t.TempDir()}, rt, 0)
	if err := sm.Bootstrap(baseline, 1); err != nil {
		t.Fatal(err)
	}
	if err := sm.Recover(); err != nil {
		t.Fatal(err)
	}
	f := serverCheck{manager: sm, lookup: rt.Verified.Lookup, probe: rt.Core.CheckServer, slots: make(chan struct{}, 2)}
	check := func(want coreclient.ManifestIdentity) {
		t.Helper()
		before := compiles
		mu.Lock()
		n := len(checks)
		mu.Unlock()
		got, err := f.Run(ctx, "servers.check", c.Request{ID: "s1"})
		if want.Revision == 0 {
			if got != nil || !errors.Is(err, c.ErrConflict) {
				t.Fatalf("pending check: got %v, %v", got, err)
			}
		} else if err != nil || got != (c.Check{DelayMS: 27}) {
			t.Fatalf("verified check: got %v, %v", got, err)
		}
		if compiles != before {
			t.Fatal("server-check compiled again")
		}
		mu.Lock()
		defer mu.Unlock()
		if want.Revision == 0 {
			if len(checks) != n {
				t.Fatal("pending check contacted the server")
			}
		} else if len(checks) != n+1 || checks[n] != want {
			t.Fatal("wrong manifest checked")
		}
	}
	confirmed := func() apply.Plan {
		t.Helper()
		p, err := sm.ConfirmedPlan(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	lease = "192.0.2.11"
	if identity(confirmed()) == initial {
		t.Fatal("fixture did not model DHCP drift")
	}
	check(initial)
	originalPlan := confirmed()
	var changedProfile map[string]json.RawMessage
	if err := json.Unmarshal(originalPlan.Profile, &changedProfile); err != nil {
		t.Fatal(err)
	}
	var changedServers []model.ProfileServer
	if err := json.Unmarshal(changedProfile["servers"], &changedServers); err != nil {
		t.Fatal(err)
	}
	changedServers[0].Name = "Changed"
	changedProfile["servers"] = marshal(changedServers)
	for _, altered := range []apply.Plan{
		{Profile: originalPlan.Profile, Sources: candidate.Sources},
		{Profile: marshal(changedProfile), Sources: originalPlan.Sources},
	} {
		if _, ok := rt.Verified.Lookup(altered); ok {
			t.Fatal("verified manifest reused for a different plan")
		}
	}

	pending, err := sm.Begin(1, candidate, false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if sm.Status().State == "WAITING_CONFIRMATION" {
			_ = sm.Decide(pending.ID, false)
		}
	}()
	if pending.State != "WAITING_CONFIRMATION" || pending.Revision != 2 {
		t.Fatal("candidate not pending")
	}
	check(coreclient.ManifestIdentity{})
	if err := sm.Decide(pending.ID, false); err != nil {
		t.Fatal(err)
	}
	rolledBack := confirmed()
	want := identity(rolledBack)
	if want.Revision != 3 || rolledBack.Sources["s1"] != baseline.Sources["s1"] || sm.Status().State != "ROLLED_BACK" {
		t.Fatal("rollback did not restore the baseline at a new revision")
	}
	normalized["revision"] = marshal(want.Revision)
	if !bytes.Equal(rolledBack.Profile, marshal(normalized)) {
		t.Fatal("rollback did not restore the original profile")
	}
	lease = "192.0.2.12"
	check(want)

	committed, err := sm.Begin(3, candidate, true)
	if err != nil || committed.State != "COMMITTED" || committed.Revision != 4 {
		t.Fatal("automatic apply", committed, err)
	}
	current := confirmed()
	if current.Sources["s1"] != candidate.Sources["s1"] {
		t.Fatal("candidate pin not committed")
	}
	check(identity(current))
	restore, err := sm.Restore(4, 1, "test")
	if err != nil || restore.State != "WAITING_CONFIRMATION" || restore.Revision != 5 {
		t.Fatal("restore", restore, err)
	}
	pending = restore
	check(coreclient.ManifestIdentity{})
	if err := sm.Decide(restore.ID, true); err != nil {
		t.Fatal(err)
	}
	restored := confirmed()
	if restored.Sources["s1"] != baseline.Sources["s1"] {
		t.Fatal("restore lost baseline pin")
	}
	restoreID := identity(restored)
	if restoreID.Revision != 5 {
		t.Fatal("restore revision")
	}
	lease = "192.0.2.13"
	check(restoreID)
}
