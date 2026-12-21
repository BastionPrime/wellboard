package coreclient

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestCheckServer(t *testing.T) {
	for _, mode := range []string{"ok", "unknown", "wrong_id", "inflight", "changed", "invalid_delay", "oversized_delay", "duplicate", "extra", "stale", "unexpected_status", "redirect", "unavailable"} {
		t.Run(mode, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "core.sock")
			l, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			want := ManifestIdentity{Revision: 3, SHA256: strings.Repeat("a", 64)}
			var checks, reads atomic.Int32
			server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v0/config" && r.Method == "GET" {
					read := reads.Add(1)
					live := snapshot{ManifestIdentity: want, InFlight: []ManifestIdentity{}}
					if mode == "changed" && read == 2 {
						live.SHA256 = strings.Repeat("b", 64)
					}
					if mode == "inflight" {
						live.InFlight = append(live.InFlight, want)
					}
					if mode == "unknown" {
						live.Revision = 0
					}
					json.NewEncoder(w).Encode(live)
					return
				}
				if r.URL.Path != "/v0/server-check" || r.Method != "POST" || r.URL.RawQuery != "" {
					t.Error("unexpected request")
					w.WriteHeader(400)
					return
				}
				checks.Add(1)
				var req struct {
					ManifestIdentity
					ID string `json:"id"`
				}
				d := json.NewDecoder(r.Body)
				d.DisallowUnknownFields()
				if d.Decode(&req) != nil || req.ManifestIdentity != want || req.ID != "s1" {
					t.Error("bad identity")
					w.WriteHeader(400)
					return
				}
				delay, extra := "27", ""
				switch mode {
				case "wrong_id":
					req.ID = "s2"
				case "invalid_delay":
					delay = "0"
				case "oversized_delay":
					delay = "5001"
				case "duplicate":
					extra = `,"id":"s1"`
				case "extra":
					extra = `,"unused":true`
				case "stale":
					req.Revision++
				case "unexpected_status":
					w.WriteHeader(201)
				case "redirect":
					http.Redirect(w, r, "/follow", 302)
					return
				case "unavailable":
					w.WriteHeader(503)
					return
				}
				fmt.Fprintf(w, `{"id":%q,"revision":%d,"sha256":%q,"delay_ms":%s%s}`, req.ID, req.Revision, req.SHA256, delay, extra)
			})}
			go server.Serve(l)
			defer server.Close()
			delay, err := New(path).CheckServer(context.Background(), "s1", want)
			if mode == "ok" {
				if err != nil || delay != 27 || reads.Load() != 2 {
					t.Fatal(delay, err)
				}
			} else if err == nil || delay != 0 {
				t.Fatal("accepted", mode, delay)
			}
			count := int32(1)
			if mode == "inflight" || mode == "unknown" {
				count = 0
			}
			if checks.Load() != count {
				t.Fatal("unexpected number of checks", checks.Load())
			}
		})
	}
}
