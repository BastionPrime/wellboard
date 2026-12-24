package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestResumeInitialNetwork(t *testing.T) {
	for _, mode := range []string{"empty", "exact", "different", "busy", "lost", "changed-before-prepare", "changed-before-activate", "changed-after-activate"} {
		t.Run(mode, func(t *testing.T) {
			sock := filepath.Join(t.TempDir(), "core.sock")
			l, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			id := coreclient.ManifestIdentity{Revision: 1, SHA256: store.Digest([]byte("profile"))}
			raw, err := json.Marshal(id)
			if err != nil {
				t.Fatal(err)
			}
			var calls atomic.Int32
			server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					t.Error("replayed core manifest")
					w.WriteHeader(422)
					return
				}
				if r.URL.Path == "/version" {
					w.Write([]byte(`{"version":"test"}`))
					return
				}
				if r.URL.Path != "/v0/config" {
					t.Error("unexpected request")
					w.WriteHeader(500)
					return
				}
				n := calls.Add(1)
				actual := id
				pending := []coreclient.ManifestIdentity{}
				switch mode {
				case "empty":
					w.WriteHeader(404)
					return
				case "busy":
					pending = append(pending, id)
				case "lost":
					w.WriteHeader(503)
					return
				}
				if mode == "different" || mode == "changed-before-prepare" && n == 2 || mode == "changed-before-activate" && n == 3 || mode == "changed-after-activate" && n == 4 {
					actual.SHA256 = store.Digest([]byte("other"))
				}
				json.NewEncoder(w).Encode(struct {
					coreclient.ManifestIdentity
					InFlight []coreclient.ManifestIdentity `json:"in_flight"`
				}{actual, pending})
			})}
			go server.Serve(l)
			defer server.Close()
			network := &scopedNetwork{}
			rt := apply.Local{Core: coreclient.New(sock), Network: network, Compile: func(context.Context, apply.Plan) ([]byte, []byte, error) { return raw, []byte(`{}`), nil }}
			resumed, err := resumeInitialNetwork(context.Background(), rt, apply.Plan{}, 1)
			if resumed != (mode == "exact") || (err == nil) != (mode == "empty" || mode == "exact") {
				t.Fatal(resumed, err)
			}
			if mode == "lost" {
				var httpErr *coreclient.HTTPError
				if !errors.As(err, &httpErr) || httpErr.StatusCode != 503 {
					t.Fatal("lost read error")
				}
			}
			wantPrepare := mode == "exact" || mode == "changed-before-activate" || mode == "changed-after-activate"
			wantActivate := mode == "exact" || mode == "changed-after-activate"
			if (network.prepare == 1) != wantPrepare || (network.activate == 1) != wantActivate {
				t.Fatal(network.prepare, network.activate)
			}
		})
	}
}

func TestInitialManagerRestart(t *testing.T) {
	for _, mode := range []string{"first", "accepted", "during-validation", "accepted-before-check", "rejected", "missing-baseline", "foreign", "failed-activate"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			put := func(name, body string) string {
				t.Helper()
				path := filepath.Join(dir, name)
				if err := os.WriteFile(path, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
				return path
			}
			put("ip", "#!/bin/sh\n[ \"$*\" = '-4 -N rule show pref 110' ]\n")
			t.Setenv("PATH", dir)
			oldHelper := helper
			defer func() { helper = oldHelper }()
			helper = put("resolver", `#!/bin/sh
[ "$1" = resolve ] || exit 1
printf '%s\n' '{"sources":{}}'
`)
			profile := model.Profile{ID: "initial", SchemaVersion: 1, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
			raw, err := json.Marshal(profile)
			if err != nil {
				t.Fatal(err)
			}
			t.Setenv("WB_BASELINE", filepath.Join(dir, "baseline.json"))
			if mode != "missing-baseline" {
				put("baseline.json", string(raw))
			}
			id := coreclient.ManifestIdentity{Revision: 1, SHA256: store.Digest(raw)}
			manifest, err := json.Marshal(id)
			if err != nil {
				t.Fatal(err)
			}
			sock := filepath.Join(dir, "core.sock")
			l, err := net.Listen("unix", sock)
			if err != nil {
				t.Fatal(err)
			}
			var checks, puts atomic.Int32
			var active atomic.Bool
			active.Store(mode != "first" && mode != "during-validation" && mode != "accepted-before-check" && mode != "rejected")
			srv := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /version":
					w.Write([]byte(`{"version":"test"}`))
				case "GET /v0/config":
					if !active.Load() {
						w.WriteHeader(404)
						return
					}
					got := id
					if mode == "foreign" {
						got.SHA256 = store.Digest([]byte("other"))
					}
					json.NewEncoder(w).Encode(struct {
						coreclient.ManifestIdentity
						InFlight []coreclient.ManifestIdentity `json:"in_flight"`
					}{got, []coreclient.ManifestIdentity{}})
				case "POST /v0/config/check":
					checks.Add(1)
					if mode == "accepted-before-check" {
						active.Store(true)
					}
					if mode == "rejected" {
						w.WriteHeader(422)
						return
					}
					if active.Load() {
						w.WriteHeader(422)
						return
					}
					if mode == "during-validation" {
						active.Store(true)
					}
					w.WriteHeader(204)
				case "PUT /v0/config":
					puts.Add(1)
					if active.Swap(true) {
						w.WriteHeader(422)
						return
					}
					w.WriteHeader(204)
				default:
					t.Error("unexpected request")
					w.WriteHeader(500)
				}
			})}
			go srv.Serve(l)
			defer srv.Close()
			v := store.Vault{Root: t.TempDir()}
			held := false
			n := &initialNetwork{scopedNetwork: scopedNetwork{dhcpNetwork: dhcpNetwork{held: &held}}, fail: mode == "failed-activate"}
			rt := apply.Local{Core: coreclient.New(sock), Network: n, Compile: func(context.Context, apply.Plan) ([]byte, []byte, error) { return manifest, []byte(`{}`), nil }, Probe: func(context.Context, apply.Plan) error { return nil }}
			err = startWithProof(v, rt, proveDHCP)
			wantOK := mode == "first" || mode == "accepted" || mode == "during-validation" || mode == "accepted-before-check"
			journal, readErr := v.Read()
			if (err == nil) != wantOK || held == wantOK {
				t.Fatalf("start=%v held=%v", err, held)
			}
			if wantOK {
				if readErr != nil || journal.Pending || journal.Result != "COMMITTED" || len(journal.History) != 1 || journal.History[0].Revision != 1 || n.activate != 1 || n.prepare != 1 {
					t.Fatalf("wrong bootstrap: %v", readErr)
				}
			} else if !errors.Is(readErr, os.ErrNotExist) {
				t.Fatal("journal published on failure")
			}
			if (mode == "first" && puts.Load() != 1) || (mode != "first" && puts.Load() != 0) {
				t.Fatalf("unexpected submissions %d", puts.Load())
			}
			if mode == "accepted" && checks.Load() != 0 {
				t.Fatal("revalidated an active manifest as a new candidate")
			}
		})
	}
}

type initialNetwork struct {
	scopedNetwork
	fail bool
}

func (n *initialNetwork) Activate(ctx context.Context) error {
	if n.fail {
		return context.DeadlineExceeded
	}
	return n.scopedNetwork.Activate(ctx)
}
