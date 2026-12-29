package migration

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManualRefreshDirectoryContent(t *testing.T) {
	for _, kind := range []string{"slot", "scratch", "archive", "keys", "mode"} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			control := filepath.Join(base, "control")
			manualUCIMust(t, os.Mkdir(control, 0700))
			lock, err := os.Open(control)
			manualUCIMust(t, err)
			defer lock.Close()
			r := manualRefresh{control: lock, files: refreshPins{}}
			id := strings.Repeat("a", 32)
			slot, scratch := manualInstallDirs(control, id)
			archive := filepath.Join(base, "wb-archive-"+id)
			keys := filepath.Join(base, "wb-keys-"+id)
			for _, dir := range []string{slot, scratch, archive, keys} {
				manualUCIMust(t, os.Mkdir(dir, 0700))
			}
			for _, path := range []string{filepath.Join(archive, "data.wbk"), filepath.Join(archive, "uci.wbk"), filepath.Join(keys, "services.wbk"), filepath.Join(keys, "uci.key")} {
				manualUCIMust(t, write104(path, []byte("fixture")))
			}
			manualUCIMust(t, r.pinEmpty(id))
			manualUCIMust(t, r.pinPair(id))
			if !r.validFiles() {
				t.Fatal("rejected original directories")
			}
			dir := map[string]string{"slot": slot, "scratch": scratch, "keys": keys, "archive": archive, "mode": slot}[kind]
			foreign := filepath.Join(dir, "foreign")
			if kind == "mode" {
				manualUCIMust(t, os.Chmod(dir, 0755))
			} else {
				manualUCIMust(t, write104(foreign, []byte("occupied")))
			}
			stamp := r.files[dir]
			now, err := refreshStamp(dir)
			manualUCIMust(t, err)
			stamp.changed = now.changed
			r.files[dir] = stamp
			if !r.files.valid() {
				t.Fatal("fixture did not reproduce matching timestamps")
			}
			if r.validFiles() {
				t.Fatal("directory drift with equal timestamps accepted")
			}
			if r.validFiles() {
				t.Fatal("failed check replaced the original directory pin")
			}
			if kind != "mode" {
				if data, err := os.ReadFile(foreign); err != nil || string(data) != "occupied" {
					t.Fatal("foreign file changed")
				}
			}
		})
	}
}

func TestManualRefreshLiveContent(t *testing.T) {
	for _, kind := range []string{"cache", "uci", "new file"} {
		t.Run(kind, func(t *testing.T) {
			etc, _ := manualTreeFixture(t)
			cache := filepath.Join(etc, "nikki/run/cache.db")
			manualUCIMust(t, write104(cache, []byte("old")))
			config := filepath.Join(etc, "config")
			stamps, err := manualUCIStamps(config)
			manualUCIMust(t, err)
			var r manualRefresh
			manualUCIMust(t, r.pinLive(etc, stamps))
			manualUCIMust(t, r.sources.checkSources())
			want := ErrManualTreeChanged
			switch kind {
			case "uci":
				manualUCIMust(t, os.WriteFile(filepath.Join(config, "nikki"), []byte("# excluded changed\n"), 0644))
				now, e := manualUCIStamps(config)
				manualUCIMust(t, e)
				r.sources.uci[0].changed = now[0].changed
				want = ErrManualUCIChanged
			case "cache":
				manualUCIMust(t, os.WriteFile(cache, []byte("new"), 0600))
				manualUCIMust(t, r.sources.files.add(cache))
			case "new file":
				dir := filepath.Join(etc, "nikki/run")
				manualUCIMust(t, write104(filepath.Join(dir, "extra"), []byte("new")))
				manualUCIMust(t, r.sources.files.add(dir))
			}
			if err := r.sources.checkSources(); !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}
