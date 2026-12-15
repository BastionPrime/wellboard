package route

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/metacubex/http"
	C "github.com/metacubex/mihomo/constant"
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
	server := http.Server{Handler: router(false, "", "", Cors{}, true)}
	go server.Serve(l)
	defer server.Close()
	cmd := exec.Command(bin, "-test.run=^TestExtended$", "-test.v")
	cmd.Dir = "../../../cmd/profile-helper"
	cmd.Env = append(os.Environ(), "WB_TEST_HOME="+dir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	if len(tunnel.Rules()) != 1 {
		t.Fatal("missing rules")
	}
}
