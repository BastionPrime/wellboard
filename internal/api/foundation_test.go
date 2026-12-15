package api

import (
	"context"
	"encoding/json"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

const testSID = "0123456789abcdef0123456789abcdef"

type grants map[string]bool

func (g grants) Allowed(_ context.Context, sid, method string) bool { return g[method] }

type testProfile struct{ p model.Profile }

func (s *testProfile) Active(context.Context) (model.Profile, error) { return s.p, nil }
func (s *testProfile) Commit(_ context.Context, rev uint64, p model.Profile) (model.ApplyTransaction, error) {
	if rev != s.p.Revision {
		return model.ApplyTransaction{}, c.ErrConflict
	}
	s.p = p
	return model.ApplyTransaction{Revision: p.Revision}, nil
}
func (s *testProfile) Rollback(context.Context, uint64) (model.ApplyTransaction, error) {
	return model.ApplyTransaction{}, c.ErrConflict
}

type example struct {
	Request  json.RawMessage
	Response json.RawMessage
}

func loadExamples(t *testing.T) map[string]example {
	b, e := os.ReadFile("../../contracts/v0/fixtures.json")
	if e != nil {
		t.Fatal(e)
	}
	var ex map[string]example
	if e = json.Unmarshal(b, &ex); e != nil {
		t.Fatal(e)
	}
	return ex
}
func TestV0Contracts(t *testing.T) {
	ex := loadExamples(t)
	if len(ex) != len(catalog) {
		t.Fatal("catalog drift")
	}
	b, e := os.ReadFile("../../openwrt/files/usr/share/rpcd/acl.d/wellboard.json")
	if e != nil {
		t.Fatal(e)
	}
	var acl map[string]map[string]json.RawMessage
	if e = json.Unmarshal(b, &acl); e != nil {
		t.Fatal(e)
	}
	for name, spec := range catalog {
		t.Run(name, func(t *testing.T) {
			if _, ok := decodeCall(name, spec, ex[name].Request); !ok {
				t.Fatal("invalid fixture")
			}
			var rights struct{ Ubus map[string][]string }
			role := acl["wellboard-"+spec.Role]
			if json.Unmarshal(role["read"], &rights) != nil && json.Unmarshal(role["write"], &rights) != nil || !slices.Contains(rights.Ubus["wellboard"], name) {
				t.Fatal("ACL mismatch")
			}
			m := NewManager(grants{}, nil)
			if result := m.Call(context.Background(), testSID, name, ex[name].Request); result.Error == nil || result.Error.Code != "forbidden" {
				t.Fatal(result)
			}
		})
	}
}
func TestSessionAccessUnit(t *testing.T) {
	g := grants{"config.get": true}
	m := NewManager(g, nil)
	ctx := context.Background()
	for _, sid := range []string{"", strings.Repeat("0", 32), "bad"} {
		if m.Call(ctx, sid, "config.get", []byte(`{}`)).Error.Code != "forbidden" {
			t.Fatal("anonymous")
		}
	}
	if m.Call(ctx, testSID, "config.apply", []byte(`{"revision":1}`)).Error.Code != "forbidden" {
		t.Fatal("read can apply")
	}
	delete(g, "config.get")
	if m.Call(ctx, testSID, "config.get", []byte(`{}`)).Error.Code != "forbidden" {
		t.Fatal("expired")
	}
}
func TestV0Revision(t *testing.T) {
	ex := loadExamples(t)
	req, _ := decodeCall("config.save", catalog["config.save"], ex["config.save"].Request)
	s := &testProfile{*req.Profile}
	g := grants{"config.save": true, "config.diff": true, "config.apply": true, "tasks.get": true}
	m := NewManager(g, s)
	call := func(name string) c.Reply { return m.Call(context.Background(), testSID, name, ex[name].Request) }
	if x := call("config.save"); x.Data != (c.Revision{Revision: 2}) {
		t.Fatal(x)
	}
	if x := call("config.save"); x.Error == nil || x.Error.Code != "conflict" {
		t.Fatal(x)
	}
	if x := call("config.diff"); x.Error != nil || x.Data.(c.Diff).Active.Revision != 1 {
		t.Fatal(x)
	}
	id := call("config.apply").Data.(c.Task).ID
	b, _ := json.Marshal(c.Request{ID: id})
	if m.Call(context.Background(), strings.Repeat("a", 32), "tasks.get", b).Error.Code != "forbidden" {
		t.Fatal("wrong owner")
	}
	for i := 0; i < 100; i++ {
		v := m.Call(context.Background(), testSID, "tasks.get", b).Data.(c.Task)
		if v.State == "done" {
			if s.p.Revision != 2 {
				t.Fatal("not committed")
			}
			delete(g, "config.apply")
			if m.Call(context.Background(), testSID, "tasks.get", b).Error.Code != "forbidden" {
				t.Fatal("revoked grant")
			}
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("apply timed out")
}
func TestV0Limits(t *testing.T) {
	m := NewManager(grants{"config.save": true, "status": true}, nil)
	for _, v := range []string{`{"revision":1,"profile":null}`, `{"revision":1,"revision":1}`, `{"unexpected":true}`, strings.Repeat("[", 18) + strings.Repeat("]", 18), `{} {}`} {
		if x := m.Call(context.Background(), testSID, "config.save", []byte(v)); x.Error.Code != "invalid" {
			t.Fatal(x)
		}
	}
	if m.Call(context.Background(), testSID, "status", make([]byte, 4097)).Error.Code != "too_large" {
		t.Fatal("unbounded")
	}
}
