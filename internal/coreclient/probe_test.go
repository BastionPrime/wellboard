package coreclient

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

func TestProbeExits104(t *testing.T) {
	for _, tc := range []string{"ok", "zero", "stale", "in-flight", "mismatch", "offline", "older-core", "duplicate"} {
		t.Run(tc, func(t *testing.T) {
			socket := filepath.Join(t.TempDir(), "core.sock")
			l, e := net.Listen("unix", socket)
			if e != nil {
				t.Fatal(e)
			}
			svc := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				digest := strings.Repeat("a", 64)
				if r.URL.Path == "/v0/probe" && r.Method == "POST" {
					switch tc {
					case "older-core":
						w.WriteHeader(404)
						return
					case "offline":
						w.WriteHeader(503)
						return
					}
					count := "1"
					if tc == "zero" {
						count = "0"
					}
					if tc == "duplicate" {
						count = `0,"tested":1`
					}
					rev := 4
					if tc == "stale" {
						rev = 3
					}
					fmt.Fprintf(w, `{"revision":%d,"sha256":%q,"tested":%s}`, rev, digest, count)
					return
				}
				if r.URL.Path != "/v0/config" || r.Method != "GET" {
					t.Error("unexpected path")
					w.WriteHeader(400)
					return
				}
				pending := "[]"
				if tc == "in-flight" {
					pending = fmt.Sprintf(`[{"revision":5,"sha256":%q}]`, digest)
				}
				if tc == "mismatch" {
					digest = strings.Repeat("b", 64)
				}
				fmt.Fprintf(w, `{"revision":4,"sha256":%q,"in_flight":%s}`, digest, pending)
			})}
			go svc.Serve(l)
			defer svc.Close()
			if err := New(socket).ProbeExits(context.Background(), 4); (err == nil) != (tc == "ok") {
				t.Fatal(err)
			}
		})
	}
}
