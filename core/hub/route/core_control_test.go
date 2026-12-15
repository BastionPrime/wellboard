package route

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/metacubex/http"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/hub/executor"
	"github.com/metacubex/mihomo/tunnel"
)

// The manager and the embedded Core have separate Go modules.
func TestHelperSocket(t *testing.T) {
	bin := os.Getenv("WB_HELPER_TEST_BIN")
	if bin == "" {
		t.Skip("set WB_HELPER_TEST_BIN to go test -c output for cmd/profile-helper")
	}
	dir := t.TempDir()
	old := C.Path.HomeDir()
	C.SetHomeDir(dir)
	defer C.SetHomeDir(old)
	oldMode := tunnel.Mode()
	tunnel.SetMode(tunnel.Rule)
	defer tunnel.SetMode(oldMode)
	l, err := net.Listen("unix", filepath.Join(dir, "core.sock"))
	if err != nil {
		t.Fatal(err)
	}
	handler := router(false, "", "", Cors{}, true)
	var dropped, overtaken atomic.Bool
	var missing, temporary, unavailable atomic.Int32
	var late, mixed atomic.Bool
	oldRead := readArtifact
	defer func() { readArtifact = oldRead }()
	readArtifact = func(path string) ([]byte, error) {
		rev, _, pending, _ := manifestSnapshot()
		if len(pending) == 1 && pending[0].Revision == rev+1 {
			switch rev {
			case 13:
				time.Sleep(7100 * time.Millisecond)
			case 21:
				time.Sleep(9 * time.Second)
			}
		}
		return oldRead(path)
	}
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rev, _, _ := executor.ActiveManifest()
		if r.Method == "PUT" {
			switch rev {
			case 14:
				if missing.Add(1) == 1 {
					panic(http.ErrAbortHandler)
				}
			}
		}
		if r.Method == "GET" && r.URL.Path == "/v0/config" {
			switch rev {
			case 13:
				if _, _, pending, _ := manifestSnapshot(); len(pending) == 1 && pending[0].Revision == 14 {
					overtaken.Store(true)
				}
			case 21:
				if _, _, pending, _ := manifestSnapshot(); len(pending) == 1 && pending[0].Revision == 22 {
					late.Store(true)
				}
			case 25:
				if mixed.CompareAndSwap(false, true) {
					fmt.Fprintf(w, `{"revision":25,"sha256":"%s","in_flight":[]}`, strings.Repeat("0", 64))
					return
				}
				w.WriteHeader(404)
				return
			case 17, 27:
				unavailable.Add(1)
				w.WriteHeader(404)
				return
			case 18:
				if temporary.Add(1) <= 2 {
					panic(http.ErrAbortHandler)
				}
			case 19:
				w.Write([]byte(`{"revision":19}`))
				return
			}
		}
		handler.ServeHTTP(w, r)
		if r.Method == "PUT" && (rev == 17 || rev == 18) {
			panic(http.ErrAbortHandler)
		}
		if r.Method == "PUT" {
			if rev, _, ok := executor.ActiveManifest(); ok && rev == 11 && dropped.CompareAndSwap(false, true) {
				panic(http.ErrAbortHandler)
			}
		}
	})}
	go server.Serve(l)
	defer server.Close()
	cmd := exec.Command(bin, "-test.run=^Test(Extended|CoreRollback)$", "-test.v")
	cmd.Dir = "../../../cmd/profile-helper"
	cmd.Env = append(os.Environ(), "WB_TEST_HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	t.Log(string(out))
	if !late.Load() || !mixed.Load() || !overtaken.Load() || missing.Load() != 2 || temporary.Load() < 3 || unavailable.Load() == 0 {
		t.Fatal("fault injection not exercised", overtaken.Load(), missing.Load(), temporary.Load(), unavailable.Load())
	}
	if rev, _, ok := executor.ActiveManifest(); !ok || rev != 28 || !dropped.Load() || len(tunnel.Rules()) != 1 {
		t.Fatal("missing rules or dropped response", rev, dropped.Load())
	}
}
