package profilecmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestInstalledReturnConsent(t *testing.T) {
	id := strings.Repeat("d", 32)
	gw := "192.168.1.1"
	for _, args := range [][]string{nil, {id}, {id, gw}, {id, gw, "--force"}, {id, gw, manualKeepConsent + id}, {id, gw, manualTrialConsent + id}, {id, gw, manualReturnConsent + strings.Repeat("e", 32)}, {id, gw, manualReturnConsent + id, "x"}, {id, "8.8.8.8", manualReturnConsent + id}, {"a", gw, manualReturnConsent + "a"}} {
		var out bytes.Buffer
		rc := manualReturnInstalledCLI(args, &out, func(context.Context, string, netip.Addr) error { t.Fatal("bad consent accepted"); return nil })
		var got map[string]any
		if rc != 1 || json.Unmarshal(out.Bytes(), &got) != nil || len(got) != 3 || got["error"] != "invalid" || got["install_authorized"] != false || got["return_verified"] != false {
			t.Fatal(rc, out.String())
		}
	}
	for _, tc := range []struct {
		err  error
		code string
	}{{nil, ""}, {errManualInternet, "connectivity_unverified"}, {errManualBusy, "busy"}, {migration.ErrSnapshotPublished, "return_state_uncertain"}, {errors.New("private-path"), "return_unverified"}} {
		var out bytes.Buffer
		calls := 0
		rc := manualReturnInstalledCLI([]string{id, gw, manualReturnConsent + id}, &out, func(ctx context.Context, got string, addr netip.Addr) error {
			deadline, ok := ctx.Deadline()
			if !ok || time.Until(deadline) <= manualRecoveryLimit || got != id || addr.String() != gw {
				t.Fatal("wrong return context")
			}
			calls++
			return tc.err
		})
		var result map[string]any
		success := tc.err == nil
		if calls != 1 || (rc == 0) != success || json.Unmarshal(out.Bytes(), &result) != nil || len(result) != 3 || result["install_authorized"] != false || result["return_verified"] != success || (result["backup_id"] == id) != success || !success && result["error"] != tc.code || strings.Contains(out.String(), "private-path") {
			t.Fatal(rc, out.String())
		}
	}
	for _, command := range []string{manualReturnInstalledCommand, watchReturnCommand} {
		if rc, handled := ManualRecoveryCommand([]string{command, id, gw}, &bytes.Buffer{}); !handled || rc != 1 {
			t.Fatal(command, rc)
		}
	}
}

func TestInstalledReturnAwaiting(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		status, probe            error
		late, confirmed, success bool
	}{
		{"verified", errManualAwaitingProbes, nil, false, true, true},
		{"unverified", errManualAwaitingProbes, errManualInternet, false, true, false},
		{"wrong command", errManualInstalled, nil, false, false, false},
		{"wrong exit", nil, nil, false, false, false},
		{"timeout", context.DeadlineExceeded, nil, false, false, false},
		{"mixed exit", errors.Join(errManualAwaitingProbes, errManualBusy), nil, false, false, false},
		{"late", errManualAwaitingProbes, nil, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			var waited, confirmed bool
			err := finishInstalledReturn(ctx, func(c context.Context) error {
				if c != ctx {
					t.Fatal("detached parent wait")
				}
				waited = true
				if tc.late {
					cancel()
				}
				return tc.status
			}, func(c context.Context) error {
				if !waited || confirmed {
					t.Fatal("probes out of order")
				}
				confirmed = true
				if deadline, ok := c.Deadline(); !ok || time.Until(deadline) > 3*time.Minute {
					t.Fatal("probe deadline")
				}
				return tc.probe
			})
			if !waited || confirmed != tc.confirmed || (err == nil) != tc.success {
				t.Fatal(waited, confirmed, err)
			}
		})
	}
}

func TestFinishColdReturn(t *testing.T) {
	for _, mode := range []string{"guard", "disabled", "changed uci", "wrong marker", "daemon appeared", "command failed", "wrong result", "off failed", "late marker"} {
		t.Run(mode, func(t *testing.T) {
			calls, idleCalls, marks := 0, 0, 0
			committed := mode == "disabled"
			idle := func() error {
				idleCalls++
				if mode == "daemon appeared" && idleCalls > 1 {
					return errSetupConflict
				}
				return nil
			}
			marker := func() error {
				marks++
				if mode == "wrong marker" || mode == "late marker" && calls > 0 {
					return errSetupConflict
				}
				return nil
			}
			check := func(disabled bool) error {
				if disabled != committed || mode == "changed uci" {
					return errSetupConflict
				}
				return nil
			}
			disable := func(auth func() error) error {
				if err := auth(); err != nil {
					return err
				}
				calls++
				if mode == "command failed" {
					return errSetupConflict
				}
				committed = mode != "wrong result"
				return nil
			}
			off := func() error {
				if !committed || mode == "off failed" {
					return errSetupConflict
				}
				return nil
			}
			err := finishColdReturn(idle, marker, check, disable, off)
			ok := mode == "guard" || mode == "disabled"
			if ok != (err == nil) || calls > 1 || ok && (calls != 1 || marks < 3) || (mode == "daemon appeared" || mode == "wrong marker" || mode == "changed uci") && calls != 0 {
				t.Fatal(mode, calls, marks, err)
			}
		})
	}
}

func TestColdReturnNetwork(t *testing.T) {
	const table = "table inet wellboard {\n\tcomment \"wellboard:network:v1\"\n}\n"
	const plan = "{\"contract\":{\"revision\":1}}\n"
	for _, mode := range []string{"empty", "guard", "foreign", "stale", "no snapshot", "no table", "unexpected phase", "symlink", "changed plan", "nikki", "duplicate", "extra state", "stale rule", "stale route", "route error", "no firewall"} {
		t.Run(mode, func(t *testing.T) {
			base := t.TempDir()
			dir := filepath.Join(base, "wellboard-net")
			tables := "table inet fw4\n"
			if mode == "no firewall" {
				tables = ""
			}
			if mode != "empty" {
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if mode != "no table" {
					tables += "table inet wellboard\n"
				}
				if mode == "nikki" {
					tables += "table inet nikki\n"
				}
				if mode == "duplicate" {
					tables += "table ip wellboard\n"
				}
				for name, data := range map[string]string{"current": plan, "phase": "guard\n", "snapshot": table} {
					if mode == "no snapshot" && name == "snapshot" {
						continue
					}
					if mode == "unexpected phase" && name == "phase" {
						data = "active\n"
					}
					if mode == "stale" && name == "snapshot" {
						data += "more"
					}
					if mode == "foreign" && name == "snapshot" {
						data = "foreign\n"
					}
					if mode == "changed plan" && name == "current" {
						data = "{}\n"
					}
					if mode == "symlink" && name == "current" {
						if err := os.Symlink("snapshot", filepath.Join(dir, name)); err != nil {
							t.Fatal(err)
						}
						continue
					}
					if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
						t.Fatal(err)
					}
				}
				if mode == "extra state" {
					if err := os.WriteFile(filepath.Join(dir, "applied"), []byte("active"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			run := func(path string, args ...string) ([]byte, error) {
				if path == "/sbin/ip" && len(args) >= 4 && (args[0] == "-4" || args[0] == "-6") && args[1] == "-N" {
					if mode == "route error" && args[2] == "route" {
						return nil, errSetupConflict
					}
					if mode == "stale rule" && args[0] == "-4" && args[2] == "rule" {
						return []byte("100: from all lookup 196 proto 196\n"), nil
					}
					if mode == "stale route" && args[0] == "-6" && args[2] == "route" {
						return []byte("local default dev lo table 196 proto 196 metric 1024\n"), nil
					}
					return []byte("default dev wan proto 16\n"), nil
				}
				if path == "/usr/sbin/nft" && strings.Join(args, " ") == "list tables" {
					return []byte(tables), nil
				}
				if path == "/usr/sbin/nft" && strings.Join(args, " ") == "-t -s -nn list table inet wellboard" {
					if mode == "foreign" {
						return []byte("foreign\n"), nil
					}
					return []byte(table), nil
				}
				if path == "/usr/bin/jq" && len(args) > 0 && args[len(args)-1] == "/etc/wellboard/network.json" {
					return []byte(plan), nil
				}
				t.Fatal(path, args)
				return nil, errSetupConflict
			}
			if err := coldReturnNetwork(dir, run); (err == nil) != (mode == "empty" || mode == "guard") {
				t.Fatal(mode, err)
			}
		})
	}
}

func TestInstalledReturnHandshake(t *testing.T) {
	id := strings.Repeat("d", 32)
	for _, sent := range []string{"", id[:28], strings.Repeat("e", 32), id} {
		parent, child := net.Pipe()
		done := make(chan error, 1)
		called := false
		go func() {
			done <- acceptInstalledReturn(child, id, func() error { called = true; return errManualAwaitingProbes })
		}()
		if sent == id {
			if err := manualWatchReady(parent, id); err != nil {
				t.Fatal(err)
			}
		} else if sent != "" {
			if _, err := parent.Write([]byte(sent)); err != nil {
				t.Fatal(err)
			}
		}
		parent.Close()
		select {
		case err := <-done:
			if (sent == id) != called || (err == errManualAwaitingProbes) != called {
				t.Fatal(sent, called, err)
			}
		case <-time.After(6 * time.Second):
			t.Fatal("hung return")
		}
	}
}
