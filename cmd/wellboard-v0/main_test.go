package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/netclient"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"sort"
	"testing"
	"time"
)

type mock struct{}

func (mock) Allowed(context.Context, string, string) bool { return true }
func (mock) Validate(context.Context, apply.Plan) error   { return nil }
func (mock) Install(context.Context, apply.Plan) error    { return nil }
func (mock) Health(context.Context, apply.Plan) error     { return nil }
func (mock) SafeMode(context.Context) error               { return nil }
func TestLifecycle(t *testing.T) {
	v := store.Vault{Root: t.TempDir() + "/profiles"}
	b, e := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if e != nil {
		t.Fatal(e)
	}
	u, e := v.BeginURLs("acceptance")
	if e != nil {
		t.Fatal(e)
	}
	ref, e := u.Put("https://lifecycle.invalid/sub")
	if e != nil || u.Commit() != nil {
		t.Fatal("fixture URL")
	}
	b = bytes.ReplaceAll(b, []byte(`"source1"`), []byte(`"`+ref+`"`))
	if e = apply.NewSafe(v, mock{}, 0).Bootstrap(apply.Change{Plan: apply.Plan{Profile: b}}, 1); e != nil {
		t.Fatal(e)
	}
	m, e := manager(mock{}, v, mock{}, func(context.Context, model.Profile) (apply.Change, error) { return apply.Change{}, nil }, nil)
	if e != nil {
		t.Fatal(e)
	}
	call := func(name string, r c.Request) any {
		for i := 0; i < 1000; i++ {
			raw, _ := json.Marshal(r)
			rep := m.Call(context.Background(), "0123456789abcdef0123456789abcdef", name, raw)
			if rep.Error != nil {
				t.Fatal(name, rep.Error)
			}
			task, ok := rep.Data.(c.Task)
			if !ok {
				return rep.Data
			}
			if task.Error != nil {
				t.Fatal(task.Error)
			}
			if task.State == "done" {
				return task.Result
			}
			name = "tasks.get"
			r = c.Request{ID: task.ID}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("timeout")
		return nil
	}
	initial := call("config.transaction", c.Request{}).(c.Transaction)
	if initial.State != "COMMITTED" || initial.Revision != 1 || initial.BaseRevision != 1 {
		t.Fatal("bootstrap status")
	}
	p := call("config.get", c.Request{}).(model.Profile)
	d := call("config.save", c.Request{Profile: &p, Revision: 1}).(c.Draft)
	p.Revision = d.Revision
	d = call("config.save", c.Request{Profile: &p, Revision: p.Revision}).(c.Draft)
	tx := call("config.apply", c.Request{Revision: d.Revision}).(c.Transaction)
	if tx.State != "WAITING_CONFIRMATION" || d.Revision != 3 || tx.Revision != 2 {
		t.Fatal("draft and candidate revisions")
	}
	if x := m.Call(context.Background(), "0123456789abcdef0123456789abcdef", "config.cancel", []byte(`{"revision":3}`)); x.Error == nil || x.Error.Code != "busy" {
		t.Fatal("cancel during confirmation")
	}

	if tx.Deadline == "" || call("config.transaction", c.Request{}).(c.Transaction) != tx || call("config.confirm", c.Request{ID: tx.ID}).(c.Transaction).State != "COMMITTED" {
		t.Fatal(tx)
	}
	tx = call("config.rollback", c.Request{Revision: 2}).(c.Transaction)
	if call("config.abort", c.Request{ID: tx.ID}).(c.Transaction).State != "ROLLED_BACK" {
		t.Fatal(tx)
	}
	samples := make([]time.Duration, 200)
	for i := range samples {
		start := time.Now()
		if call("status", c.Request{}).(c.Status).Revision != 4 {
			t.Fatal("revision")
		}
		samples[i] = time.Since(start)
	}
	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })
	t.Log("status p95", samples[189])
	if samples[189] > 250*time.Millisecond {
		t.Fatal("slow")
	}
}

func TestUnsupportedManager(t *testing.T) {
	root := os.Getenv("WB_TEST_HOME")
	if root == "" {
		t.Skip("run via TestHelperSocket")
	}
	old := helper
	helper = os.Getenv("WB_PROFILE_BIN")
	defer func() { helper = old }()
	rt := apply.Local{Core: coreclient.New(root + "/core.sock"), Network: netclient.Client{}, Compile: compile, Probe: probe}
	if err := rt.Core.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	m, err := manager(mock{}, store.Vault{Root: os.Getenv("WB_TEST_VAULT")}, rt, resolve, nil)
	if err != nil {
		t.Fatal(err)
	}
	call := func(name string, r c.Request) c.Reply {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		rep := m.Call(context.Background(), "0123456789abcdef0123456789abcdef", name, b)
		for i := 0; i < 1000; i++ {
			task, ok := rep.Data.(c.Task)
			if !ok {
				return rep
			}
			if task.State != "running" {
				return c.Reply{Error: task.Error, Data: task.Result}
			}
			time.Sleep(time.Millisecond)
			b, _ = json.Marshal(c.Request{ID: task.ID})
			rep = m.Call(context.Background(), "0123456789abcdef0123456789abcdef", "tasks.get", b)
		}
		t.Fatal("timeout")
		return c.Reply{}
	}
	p := call("config.get", c.Request{}).Data.(model.Profile)
	p.Servers = []model.ProfileServer{{ID: "edge", Name: "S", Type: "unknown"}}
	p.DefaultAction = model.RouteAction{Kind: "SERVER", TargetID: "edge"}
	check := func(rep c.Reply) {
		t.Helper()
		if rep.Data != nil || rep.Error == nil || rep.Error.Code != "invalid_profile" || rep.Error.Message != c.ErrUnsupportedProtocol.Error() {
			t.Fatal(rep.Error, rep.Data)
		}
	}
	check(call("config.validate", c.Request{Profile: &p}))
	d := call("config.save", c.Request{Profile: &p, Revision: p.Revision}).Data.(c.Draft)
	check(call("config.apply", c.Request{Revision: d.Revision}))
}

func TestStartupDiagnostic(t *testing.T) {
	secret := errors.New("https://example.invalid/private?token=not-for-logs")
	for _, tc := range []struct {
		err  error
		want string
	}{
		{secret, "manager unavailable: stage=manager network=none reason=failed"},
		{errors.Join(&startupError{"profile", errMesh}, errStartupHold, context.DeadlineExceeded), "manager unavailable: stage=profile network=none reason=timeout safe-mode=failed"},
		{&startupError{"reconcile", errors.Join(coreclient.ErrManifestUnavailable, &coreclient.HTTPError{StatusCode: 503})}, "manager unavailable: stage=reconcile network=none reason=core-http-503"},
		{&startupError{"install", errors.Join(secret, context.DeadlineExceeded)}, "manager unavailable: stage=install network=none reason=timeout"},
		{&startupError{"validate", errors.Join(secret, &coreclient.HTTPError{StatusCode: 422})}, "manager unavailable: stage=validate network=none reason=core-http-422"},
	} {
		if got := startupDiagnostic(tc.err); got != tc.want {
			t.Fatal("wrong diagnostic category or unredacted details")
		}
	}
}
