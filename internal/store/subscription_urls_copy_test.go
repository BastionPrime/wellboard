package store_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
)

func TestCopySubscriptionURLsTo(t *testing.T) {
	const profile = "copy-fixture"
	const unselected = "https://unselected.invalid/feed"
	const existing = "https://existing.invalid/feed"
	for _, name := range []string{"selected refs only", "nonempty destination", "duplicate ref", "missing ref"} {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			if err := os.Chmod(parent, 0700); err != nil {
				t.Fatal("could not make vault parent private")
			}
			source := store.Vault{Root: filepath.Join(parent, "source")}
			dest := store.Vault{Root: filepath.Join(parent, "destination")}
			d := draft(t, source, profile)
			a, b, skip := putURL(t, d, first), putURL(t, d, second), putURL(t, d, unselected)
			if err := d.Commit(); err != nil {
				t.Fatal("could not commit source fixture")
			}
			subs := []model.Subscription{{ID: "sub-a", URLRef: a}, {ID: "sub-b", URLRef: b}}
			missing := strings.Repeat("0", 32)
			if missing == a || missing == b || missing == skip {
				missing = strings.Repeat("1", 32)
				if missing == a || missing == b || missing == skip {
					t.Fatal("missing-ref fixture collided with source refs")
				}
			}
			var keep string
			switch name {
			case "nonempty destination":
				d := draft(t, dest, profile)
				keep = putURL(t, d, existing)
				if err := d.Commit(); err != nil {
					t.Fatal("could not commit destination fixture")
				}
			case "duplicate ref":
				subs[1].URLRef = a
			case "missing ref":
				subs[1].URLRef = missing
			}
			checkURL := func(v store.Vault, ref, want string) {
				t.Helper()
				matched := false
				if err := v.WithURL(profile, ref, func(raw string) error { matched = raw == want; return nil }); err != nil || !matched {
					t.Fatal("URL did not resolve under its original reference")
				}
			}
			assertAbsent := func(d *store.URLDraft, refs ...string) {
				t.Helper()
				for _, ref := range refs {
					if d.Has(profile, ref) {
						t.Fatal("unexpected URL reference in destination")
					}
				}
			}
			err := source.CopySubscriptionURLsTo(dest, profile, subs)
			if name == "selected refs only" {
				if err != nil {
					t.Fatal("copy of selected references failed")
				}
				checkURL(dest, a, first)
				checkURL(dest, b, second)
				assertAbsent(draft(t, dest, profile), skip)
			} else {
				if err == nil {
					t.Fatal("invalid copy succeeded")
				}
				assertAbsent(draft(t, dest, profile), a, b, skip, missing)
				if keep != "" {
					checkURL(dest, keep, existing)
				}
			}
			checkURL(source, a, first)
			checkURL(source, b, second)
			checkURL(source, skip, unselected)
		})
	}
}
