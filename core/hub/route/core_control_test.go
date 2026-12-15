package route

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sync/atomic"
	"testing"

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
	var dropped atomic.Bool
	server := http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler.ServeHTTP(w, r)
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
	if rev, _, ok := executor.ActiveManifest(); !ok || rev != 13 || !dropped.Load() || len(tunnel.Rules()) != 1 {
		t.Fatal("missing rules or dropped response", rev, dropped.Load())
	}
}
