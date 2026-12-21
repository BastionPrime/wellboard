package apply

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/store"
)

type verifiedNetwork struct{ held bool }

func (*verifiedNetwork) Check(context.Context, []byte) error   { return nil }
func (*verifiedNetwork) Prepare(context.Context, []byte) error { return nil }
func (*verifiedNetwork) Activate(context.Context) error        { return nil }
func (*verifiedNetwork) Health(context.Context) error          { return nil }
func (n *verifiedNetwork) Hold(context.Context) error          { n.held = true; return nil }

func TestVerifiedManifestLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	id := coreclient.ManifestIdentity{Revision: 1, SHA256: store.Digest([]byte("artifact"))}
	body, err := json.Marshal(id)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "core.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/config":
			json.NewEncoder(w).Encode(map[string]any{"revision": id.Revision, "sha256": id.SHA256, "in_flight": []any{}})
		case "/version":
			w.Write([]byte(`{"version":"test"}`))
		default:
			http.NotFound(w, r)
		}
	})}
	go srv.Serve(listener)
	defer srv.Close()
	network := new(verifiedNetwork)
	failure := errors.New("probe failed")
	rt := Local{Verified: new(VerifiedManifest), Network: network, Core: coreclient.New(path),
		Compile: func(context.Context, Plan) ([]byte, []byte, error) { return body, nil, nil },
		Probe:   func(context.Context, Plan) error { return failure }}
	p := candidate(1).Plan
	if err := rt.Health(ctx, p); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if _, ok := rt.Verified.Lookup(p); ok {
		t.Fatal("failed probe published a manifest")
	}
	rt.Probe = func(context.Context, Plan) error { cancel(); return nil }
	if err := rt.Health(ctx, p); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, ok := rt.Verified.Lookup(p); ok {
		t.Fatal("cancelled probe published a manifest")
	}
	rt.Probe = func(context.Context, Plan) error { return nil }
	ctx = context.Background()
	if err := rt.Health(ctx, p); err != nil {
		t.Fatal(err)
	}
	p.Sources["geo"] = "changed"
	if _, ok := rt.Verified.Lookup(p); ok {
		t.Fatal("mutated pin matched")
	}
	original := candidate(1).Plan
	if got, ok := rt.Verified.Lookup(original); !ok || got != id {
		t.Fatal("pin map was not isolated")
	}
	if err := rt.SafeMode(ctx); err != nil || !network.held {
		t.Fatal("hold failed", err)
	}
	if _, ok := rt.Verified.Lookup(original); ok {
		t.Fatal("safe mode kept manifest")
	}
}
