package profilecmd

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/wellboard/wellboard/internal/migration"
)

type manualRecoveryLockFixture struct {
	dir, name string
}

func manualRecoveryDirs(t *testing.T) (string, string, []manualRecoveryLockFixture) {
	t.Helper()
	runDir, lockDir := t.TempDir(), t.TempDir()
	for _, dir := range []string{runDir, lockDir} {
		if err := os.Chmod(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	return runDir, lockDir, []manualRecoveryLockFixture{
		{runDir, "wellboard-install"},
		{lockDir, "wellboard-migration104"},
		{lockDir, "procd_wellboard"},
		{lockDir, "procd_wellboard-core"},
		{lockDir, "procd_nikki"},
	}
}

func checkManualRecoveryLocks(t *testing.T, keys []manualRecoveryLockFixture, held bool) {
	t.Helper()
	probe := serviceLocks104{}
	defer probe.close()
	for _, key := range keys {
		if err := probe.acquire(key.dir, key.name); (err != nil) != held {
			t.Errorf("unexpected lock state for %s: held=%t, want %t", key.name, err != nil, held)
		}
	}
}

func TestManualRecoveryLocksCallbacks(t *testing.T) {
	failure := errors.New("synthetic refusal")
	for _, tc := range []struct {
		name string
		want []string
	}{
		{"success", []string{"stopped", "action", "stopped"}},
		{"initial check fails", []string{"stopped"}},
		{"final check fails", []string{"stopped", "action", "stopped"}},
		{"action fails", []string{"stopped", "action"}},
		{"nil stopped", nil},
		{"nil action", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			runDir, lockDir, keys := manualRecoveryDirs(t)
			var calls []string
			stopped := func() error {
				checkManualRecoveryLocks(t, keys, true)
				calls = append(calls, "stopped")
				if tc.name == "initial check fails" || tc.name == "final check fails" && len(calls) == 3 {
					return failure
				}
				return nil
			}
			action := func() error {
				checkManualRecoveryLocks(t, keys, true)
				calls = append(calls, "action")
				if tc.name == "action fails" {
					return failure
				}
				unexpected := func() error { t.Error("recursive entry invoked a callback"); return nil }
				if withManualRecoveryLocks(runDir, lockDir, unexpected, unexpected) == nil {
					t.Error("recursive entry accepted")
				}
				checkManualRecoveryLocks(t, keys, true)
				return nil
			}
			if tc.name == "nil stopped" {
				stopped = nil
			}
			if tc.name == "nil action" {
				action = nil
			}
			err := withManualRecoveryLocks(runDir, lockDir, stopped, action)
			if (err == nil) != (tc.name == "success") {
				t.Errorf("unexpected result: %v", err)
			}
			if tc.name == "action fails" {
				if !errors.Is(err, failure) {
					t.Error("action failure was not returned")
				}
				// A final stopped check is also safe after an action error.
				if slices.Equal(calls, []string{"stopped", "action", "stopped"}) {
					calls = calls[:2]
				}
			}
			if !slices.Equal(calls, tc.want) {
				t.Errorf("wrong callback order: %v", calls)
			}
			checkManualRecoveryLocks(t, keys, false)
		})
	}
}

func TestManualRecoveryLocksBusy(t *testing.T) {
	runDir, lockDir, keys := manualRecoveryDirs(t)
	for _, key := range keys {
		t.Run(key.name, func(t *testing.T) {
			held := serviceLocks104{}
			if err := held.acquire(key.dir, key.name); err != nil {
				t.Fatal(err)
			}
			defer held.close()
			unexpected := func() error { t.Error("callback invoked with a busy lock"); return nil }
			if withManualRecoveryLocks(runDir, lockDir, unexpected, unexpected) == nil {
				t.Fatal("accepted busy lock")
			}
			checkManualRecoveryLocks(t, []manualRecoveryLockFixture{key}, true)
			var free []manualRecoveryLockFixture
			for _, other := range keys {
				if other != key {
					free = append(free, other)
				}
			}
			checkManualRecoveryLocks(t, free, false)
		})
	}
	checkManualRecoveryLocks(t, keys, false)
}

func TestManualRecoveryLocksSymlink(t *testing.T) {
	for _, when := range []string{"before acquisition", "during stopped check", "during action"} {
		t.Run(when, func(t *testing.T) {
			runDir, lockDir, keys := manualRecoveryDirs(t)
			path := filepath.Join(lockDir, "procd_nikki.lock")
			target := filepath.Join(lockDir, "foreign")
			const contents = "synthetic foreign file"
			if err := os.WriteFile(target, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			replace := func(held bool) {
				t.Helper()
				if held {
					if err := os.Rename(path, path+".original"); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			checks, actions := 0, 0
			if when == "before acquisition" {
				replace(false)
			}
			stopped := func() error {
				checks++
				if when == "during stopped check" && checks == 1 {
					replace(true)
				}
				return nil
			}
			action := func() error {
				actions++
				if when == "during action" {
					replace(true)
				}
				return nil
			}
			if withManualRecoveryLocks(runDir, lockDir, stopped, action) == nil {
				t.Fatal("accepted substituted lock symlink")
			}
			if when == "before acquisition" && checks != 0 || when != "during action" && actions != 0 || when == "during action" && actions != 1 {
				t.Fatal("unexpected callbacks after lock substitution")
			}
			if got, err := os.Readlink(path); err != nil || got != target {
				t.Fatal("changed foreign symlink")
			}
			if data, err := os.ReadFile(target); err != nil || string(data) != contents {
				t.Fatal("changed symlink target")
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if when != "before acquisition" {
				if err := os.Rename(path+".original", path); err != nil {
					t.Fatal(err)
				}
			}
			checkManualRecoveryLocks(t, keys, false)
		})
	}
}

func TestManualRecoveryOpenWrt(t *testing.T) {
	if os.Getenv("WB_TEST_OPENWRT_GUARDS") != "1" {
		t.Skip("requires disposable OpenWrt VM")
	}
	if os.Geteuid() != 0 {
		t.Fatal("expected guest root")
	}
	called := false
	err := withManualRecoveryLocks("/var/run", "/var/lock", manualServicesStopped, func() error {
		called = true
		if err := migration.CheckSwapTool104(); err != nil {
			return err
		}
		if err := withManualRecoveryLocks("/var/run", "/var/lock", manualServicesStopped, func() error { return nil }); !errors.Is(err, errManualBusy) {
			t.Fatal("second entry not blocked")
		}
		return nil
	})
	if err != nil || !called {
		t.Fatalf("OpenWrt service guard: called=%t err=%v", called, err)
	}
}
