package profilecmd

import (
	"os"
	"path/filepath"
	"testing"
)

func TestManualExecutablesIdleBlocked(t *testing.T) {
	for _, executable := range []string{
		"/usr/bin/wellboard",
		"/usr/bin/wellboard-core",
		"/usr/bin/mihomo",
		"/usr/bin/nikki-mihomo",
		"/usr/libexec/wellboard/profile",
	} {
		for _, suffix := range []string{"", " (deleted)"} {
			t.Run(filepath.Base(executable)+suffix, func(t *testing.T) {
				proc := t.TempDir()
				for _, pid := range []string{"10", "20"} {
					if err := os.Mkdir(filepath.Join(proc, pid), 0700); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink("/tmp/profile", filepath.Join(proc, "10", "exe")); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(executable+suffix, filepath.Join(proc, "20", "exe")); err != nil {
					t.Fatal(err)
				}
				if manualExecutablesIdle(proc) == nil {
					t.Fatal("accepted running executable")
				}
			})
		}
	}
}

func TestManualExecutablesIdleAllowed(t *testing.T) {
	proc := t.TempDir()
	for _, pid := range []string{"10", "20", "30"} {
		if err := os.Mkdir(filepath.Join(proc, pid), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for pid, target := range map[string]string{"10": "/tmp/profile", "20": "/usr/bin/wellboard.bak"} {
		if err := os.Symlink(target, filepath.Join(proc, pid, "exe")); err != nil {
			t.Fatal(err)
		}
	}
	if err := manualExecutablesIdle(proc); err != nil {
		t.Fatal("rejected unrelated or disappeared process", err)
	}
}

func TestManualExecutablesIdleInvalidProc(t *testing.T) {
	t.Run("missing proc", func(t *testing.T) {
		if manualExecutablesIdle(filepath.Join(t.TempDir(), "missing")) == nil {
			t.Fatal("accepted missing proc directory")
		}
	})
	t.Run("regular exe file", func(t *testing.T) {
		proc := t.TempDir()
		pid := filepath.Join(proc, "42")
		if err := os.Mkdir(pid, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(pid, "exe"), []byte("synthetic fixture"), 0600); err != nil {
			t.Fatal(err)
		}
		if manualExecutablesIdle(proc) == nil {
			t.Fatal("accepted a regular file instead of an exe symlink")
		}
	})
}

func TestTrialShellsOnly(t *testing.T) {
	busy := func(pid string) bool { return pid == "4924" || pid == "4541" || pid == "4898" }
	for _, raw := range []string{"4924 4541 4898\n", "4541"} {
		if !trialShellsOnly([]byte(raw), busy) {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{"", " ", "4924 4897 4541", "0", "1", "-1", "04541", "4541/../1", "busybox", "4924 2147483648"} {
		if trialShellsOnly([]byte(raw), busy) {
			t.Fatal(raw)
		}
	}
	if trialShellsOnly([]byte("4541"), nil) {
		t.Fatal("nil verifier")
	}
}
