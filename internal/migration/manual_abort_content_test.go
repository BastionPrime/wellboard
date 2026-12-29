package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManualAbortContent(t *testing.T) {
	const state = "wellboard/state.json"
	for _, tc := range []struct {
		name, file, data string
		beforePin        bool
		want             error
	}{
		{"file", state, "{\"fixture\":2}\n", false, ErrManualTreeChanged},
		{"config", "config/nikki", "# excluded changed\n", false, ErrManualUCIChanged},
		{"stale tree", state, "{\"fixture\":2}\n", true, ErrManualTreeChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := manualJournal{Root: t.TempDir()}
			fixture, _ := manualTreeFixture(t)
			etc := filepath.Join(j.Root, "etc")
			manualUCIMust(t, os.Rename(fixture, etc))
			tree, err := scanManualTree(etc)
			manualUCIMust(t, err)
			w := manualAbortWindow{stable: func() error { return nil }}
			if !tc.beforePin {
				manualUCIMust(t, w.pin(j, tree))
			}

			path := filepath.Join(etc, tc.file)
			before, err := os.ReadFile(path)
			manualUCIMust(t, err)
			if len(before) != len(tc.data) || string(before) == tc.data {
				t.Fatal("expected different bytes of the same length")
			}
			manualUCIMust(t, os.WriteFile(path, []byte(tc.data), 0600))
			if tc.beforePin {
				err = w.pin(j, tree)
			} else {
				now, e := refreshStamp(path)
				manualUCIMust(t, e)
				if tc.file == state {
					stamp := w.files[path]
					stamp.changed = now.changed
					w.files[path] = stamp
				} else {
					w.uci[0].changed = now.changed
				}
				err = w.check()
			}
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
}
