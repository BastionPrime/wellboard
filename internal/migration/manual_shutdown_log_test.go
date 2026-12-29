package migration

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const legacyLogStart = "2026/12/29 01:00:00 wellboard dev listening on a test socket\n"
const legacyLogStop = "2026/12/29 01:02:03 wellboard 1.0.4 shutting down\n"

func TestManualShutdownAppend(t *testing.T) {
	entry := func(text string, perm os.FileMode) manualTreeEntry {
		return manualTreeEntry{Mode: perm, Size: int64(len(text)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(text)))}
	}
	const good = legacyLogStart + legacyLogStop
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"single shutdown", good, true},
		{"dev version", legacyLogStart + "2026/12/29 01:02:03 wellboard dev shutting down\n", true},
		{"no growth", legacyLogStart, false},
		{"truncated", legacyLogStart[:12], false},
		{"rewritten prefix", "x" + good[1:], false},
		{"two records", good + legacyLogStop, false},
		{"unterminated", strings.TrimSuffix(good, "\n"), false},
		{"non-shutdown line", legacyLogStart + "2026/12/29 01:02:03 wellboard dev starting up\n", false},
		{"invalid date", strings.Replace(good, "12/29 01:02", "02/30 01:02", 1), false},
		{"invalid clock", strings.Replace(good, "01:02:03", "29:00:00", 1), false},
		{"control character", strings.Replace(good, "1.0.4", "1\x00.04", 1), false},
		{"oversized", legacyLogStart + strings.Repeat("a", 129), false},
		{"extra payload", good + "payload", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			etc, _ := manualTreeFixture(t)
			path := filepath.Join(etc, legacyManagerLog)
			manualUCIMust(t, os.WriteFile(path, []byte(tc.text), 0600))
			if got := manualShutdownAppend(etc, entry(legacyLogStart, 0600), entry(tc.text, 0600)); got != tc.ok {
				t.Fatalf("accepted=%t, want %t", got, tc.ok)
			}
		})
	}
	for _, name := range []string{"mode change", "writable", "symlink", "hardlink", "parent symlink", "missing", "late write", "foreign digest", "wrong length", "missing in archive", "empty archive"} {
		t.Run(name, func(t *testing.T) {
			etc, _ := manualTreeFixture(t)
			path := filepath.Join(etc, legacyManagerLog)
			manualUCIMust(t, os.WriteFile(path, []byte(good), 0600))
			before, after := entry(legacyLogStart, 0600), entry(good, 0600)
			switch name {
			case "mode change":
				manualUCIMust(t, os.Chmod(path, 0644))
				after.Mode = 0644
			case "writable":
				manualUCIMust(t, os.Chmod(path, 0664))
				before.Mode, after.Mode = 0664, 0664
			case "symlink":
				manualUCIMust(t, os.Rename(path, path+".orig"))
				manualUCIMust(t, os.Symlink(path+".orig", path))
			case "hardlink":
				manualUCIMust(t, os.Link(path, path+".extra"))
			case "parent symlink":
				parent := filepath.Dir(path)
				manualUCIMust(t, os.Rename(parent, parent+".orig"))
				manualUCIMust(t, os.Symlink(parent+".orig", parent))
			case "missing":
				manualUCIMust(t, os.Remove(path))
			case "late write":
				manualUCIMust(t, os.WriteFile(path, []byte(strings.Replace(good, "1.0.4", "1.0.5", 1)), 0600))
			case "foreign digest":
				after.Digest = before.Digest
			case "wrong length":
				after.Size++
			case "missing in archive":
				before = manualTreeEntry{}
			case "empty archive":
				before = entry("", 0600)
			}
			if manualShutdownAppend(etc, before, after) {
				t.Fatal("accepted invalid log transition")
			}
		})
	}
}

func TestManualShutdownPair(t *testing.T) {
	etc, _ := manualTreeFixture(t)
	archive, key := t.TempDir(), t.TempDir()
	for _, d := range []string{archive, key} {
		manualUCIMust(t, os.Chmod(d, 0700))
	}
	log := filepath.Join(etc, legacyManagerLog)
	cache := filepath.Join(etc, "nikki/run/cache.db")
	manualUCIMust(t, os.WriteFile(log, []byte(legacyLogStart), 0644))
	manualUCIMust(t, os.Chmod(log, 0644))
	manualUCIMust(t, os.WriteFile(cache, []byte("old"), 0600))
	_, err := runManualUCI(etc, archive, key, true)
	manualUCIMust(t, err)
	plan := fixtureServicePlan(t, key)
	_, err = runManualPair(etc, archive, key, true)
	manualUCIMust(t, err)
	fileBytes := func(path string) []byte {
		t.Helper()
		b, e := os.ReadFile(path)
		manualUCIMust(t, e)
		return b
	}
	sealed := map[string][]byte{}
	for _, name := range []string{"data.wbk", "uci.wbk"} {
		sealed[name] = fileBytes(filepath.Join(archive, name))
	}
	check := func(name string, resume *ManualServicePlan, want error) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			result, e := checkManualPair(etc, archive, key, false, resume)
			if want == nil {
				if e != nil || !result.RestoreVerified || result.InstallAuthorized {
					t.Fatalf("expected verified read-only result: %v", e)
				}
			} else if !errors.Is(e, want) || result != (ManualPairReport{}) {
				t.Fatalf("got %v, want %v", e, want)
			}
		})
	}
	check("unchanged", &plan, nil)
	if got, e := checkManualPair(etc, archive, key, true, &plan); !errors.Is(e, ErrSnapshot) || got != (ManualPairReport{}) {
		t.Fatal("resume must never create a backup")
	}
	f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	manualUCIMust(t, err)
	_, err = f.WriteString(legacyLogStop)
	manualUCIMust(t, errors.Join(err, f.Close()))
	check("preflight stays strict", nil, ErrManualTreeChanged)
	check("invalid plan", &ManualServicePlan{}, ErrSnapshot)
	noManager := plan
	noManager.WellBoard = false
	check("manager was not running", &noManager, ErrManualTreeChanged)
	check("cancel after shutdown", &plan, nil)
	manualUCIMust(t, os.WriteFile(cache, []byte("new"), 0600))
	check("shutdown and cache flush", &plan, nil)
	check("unrecorded cache owner", &ManualServicePlan{Recorded: true, WellBoard: true}, ErrManualTreeChanged)
	check("preflight still refuses both", nil, ErrManualTreeChanged)
	for _, name := range []string{"wellboard/state.json", "wellboard/subscriptions/fixture.txt", "nikki/run/config.yaml", "nikki/scripts/fixture.sh", "config/nikki"} {
		path := filepath.Join(etc, name)
		original := fileBytes(path)
		manualUCIMust(t, os.WriteFile(path, []byte("tamper\n"), 0600))
		want := ErrManualTreeChanged
		if name == "config/nikki" {
			want = ErrManualUCIChanged
		}
		check("changed "+name, &plan, want)
		manualUCIMust(t, os.WriteFile(path, original, 0600))
	}
	check("unchanged after checks", &plan, nil)
	if string(fileBytes(log)) != legacyLogStart+legacyLogStop || string(fileBytes(cache)) != "new" {
		t.Fatal("verification rewrote live data")
	}
	for name, data := range sealed {
		if !bytes.Equal(fileBytes(filepath.Join(archive, name)), data) {
			t.Fatalf("verification rewrote %s", name)
		}
	}
}
