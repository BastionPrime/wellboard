package main

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/wellboard/wellboard/internal/apply"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/telemetry"
)

type connectionGrants map[string]bool

func (g connectionGrants) Allowed(_ context.Context, _ string, method string) bool { return g[method] }

func TestManagerConnectionClose(t *testing.T) {
	const id = "abcdef01-2345-4678-89ab-cdef01234567"
	const payload = `{"id":"` + id + `"}`
	path := filepath.Join(t.TempDir(), "core.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, err := io.ReadAll(r.Body)
		if err != nil || r.Method != "POST" || r.RequestURI != "/v0/connection-close" || string(b) != payload {
			t.Error("unexpected Core operation")
			w.WriteHeader(400)
			return
		}
		switch calls.Add(1) {
		case 1:
			io.WriteString(w, `{"id":"`+id+`","closed":true}`)
		case 2:
			io.WriteString(w, `{"id":"`+id+`","closed":false}`)
		case 3:
			w.WriteHeader(409)
		case 4:
			w.WriteHeader(404)
		case 5:
			w.WriteHeader(405)
		default:
			w.WriteHeader(500)
		}
	})}
	go server.Serve(l)
	defer server.Close()
	v := store.Vault{Root: t.TempDir() + "/profiles"}
	b, err := os.ReadFile("../../contracts/fixtures/acceptance-profile.json")
	if err != nil {
		t.Fatal(err)
	}
	if err = apply.NewSafe(v, mock{}, 0).Bootstrap(apply.Change{Plan: apply.Plan{Profile: b}}, 1); err != nil {
		t.Fatal(err)
	}
	grants := connectionGrants{}
	client := coreclient.New(path)
	m, err := manager(grants, v, apply.Local{Core: client, Network: serverCheckRuntimeNetwork{}}, func(context.Context, model.Profile) (apply.Change, error) { return apply.Change{}, nil }, &telemetry.Pages{Snapshot: client.Connections})
	if err != nil {
		t.Fatal(err)
	}
	call := func(raw string) c.Reply {
		return m.Call(context.Background(), strings.Repeat("1", 32), "connections.close", []byte(raw))
	}
	reject := func(raw, want string) {
		t.Helper()
		r := call(raw)
		if r.Error == nil || r.Error.Code != want || r.Data != nil {
			t.Fatalf("want %s, got %+v", want, r)
		}
	}
	reject(payload, "forbidden")
	grants["connections.list"] = true
	reject(payload, "forbidden")
	grants["connections.close"] = true
	delete(grants, "connections.list")
	reject(payload, "forbidden")
	grants["connections.list"] = true
	for _, bad := range []string{`{}`, `{"id":"all"}`, `{"id":"conn_1"}`, `{"id":"` + id + `","all":true}`, `{"id":"` + id + `","id":"` + id + `"}`} {
		reject(bad, "invalid")
	}
	if calls.Load() != 0 {
		t.Fatal("unauthorized or invalid call reached Core")
	}
	for _, closed := range []bool{true, false} {
		r := call(payload)
		if r.Error != nil || r.Data != (c.Closed{Closed: closed}) {
			t.Fatalf("want closed=%v got %+v", closed, r)
		}
	}
	reject(payload, "conflict")
	reject(payload, "unavailable")
	reject(payload, "unavailable")
	reject(payload, "unavailable")
	delete(grants, "connections.close")
	reject(payload, "forbidden")
	if calls.Load() != 6 {
		t.Fatalf("got %d Core calls", calls.Load())
	}
}
