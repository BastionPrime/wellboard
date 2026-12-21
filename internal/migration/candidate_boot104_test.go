package migration

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func candidateBootFixture104(t *testing.T) (string, string, string) {
	t.Helper()
	etc := legacyBootFixture104(t)
	if err := SaveWithBoot104(etc, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	live := filepath.Join(etc, "rc.d")
	held := filepath.Join(etc, ".wellboard-uci104", "candidate-boot")
	for _, key := range []string{"S18wellboard", "S99wellboard-core", "K88wellboard-core", "K89wellboard", "S19firewall"} {
		if err := os.Symlink("../init.d/"+key[3:], filepath.Join(live, key)); err != nil {
			t.Fatal(err)
		}
	}
	return etc, live, held
}

func TestCandidateBootResume104(t *testing.T) {
	for cut := 0; cut < 4; cut++ {
		t.Run(fmt.Sprintf("before-link-%d", cut+1), func(t *testing.T) {
			etc, live, held := candidateBootFixture104(t)
			calls := 0
			err := parkCandidateBoot104(etc, func() error {
				calls++
				if calls == cut+1 {
					return ErrSnapshot
				}
				return nil
			})
			if err == nil || calls != cut+1 {
				t.Fatal("wrong interruption point", err, calls)
			}
			if n, err := candidateBootState104(etc); err != nil || n != cut {
				t.Fatal("partial transfer not recognised", n, err)
			}
			for pass := 0; pass < 2; pass++ {
				if err := parkCandidateBoot104(etc, func() error { return nil }); err != nil {
					t.Fatal(err)
				}
				if n, err := candidateBootState104(etc); err != nil || n != 4 {
					t.Fatal("transfer incomplete", n, err)
				}
				for _, key := range candidateBootOrder104 {
					if target, err := os.Readlink(filepath.Join(held, key)); err != nil || target != "../init.d/"+key[3:] {
						t.Fatal(key, target, err)
					}
					if _, err := os.Lstat(filepath.Join(live, key)); !os.IsNotExist(err) {
						t.Fatal("live candidate", key, err)
					}
				}
			}
			if err := RestoreWithBoot104(etc, func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			if err := checkRestored104(etc); err != nil {
				t.Fatal(err)
			}
			if target, err := os.Readlink(filepath.Join(live, "S19firewall")); err != nil || target != "../init.d/firewall" {
				t.Fatal("unrelated link changed")
			}
		})
	}
}

func TestCandidateBootConflict104(t *testing.T) {
	for _, kind := range []string{"missing", "duplicate", "out-of-order", "wrong-target", "regular", "foreign-alias", "old-snapshot", "linked-slot"} {
		t.Run(kind, func(t *testing.T) {
			etc, live, held := candidateBootFixture104(t)
			key := "K89wellboard"
			src := filepath.Join(live, key)
			dst := filepath.Join(held, key)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			switch kind {
			case "missing":
				must(os.Remove(src))
			case "duplicate":
				must(os.Mkdir(held, 0700))
				must(os.Symlink("../init.d/wellboard", dst))
			case "out-of-order":
				must(os.Mkdir(held, 0700))
				must(os.Rename(src, dst))
			case "wrong-target":
				must(os.Remove(src))
				must(os.Symlink("../init.d/firewall", src))
			case "regular":
				must(os.Remove(src))
				must(os.WriteFile(src, []byte("keep"), 0600))
			case "foreign-alias":
				must(os.Symlink("../init.d/wellboard", filepath.Join(live, "S92other")))
			case "old-snapshot":
				must(os.Remove(filepath.Join(etc, ".wellboard-uci104", "boot", "S99nikki")))
			case "linked-slot":
				must(os.Symlink(t.TempDir(), held))
			}
			if err := parkCandidateBoot104(etc, func() error { t.Fatal("started moving an invalid set"); return nil }); err == nil {
				t.Fatal("conflict accepted")
			}
			if v, err := os.Readlink(filepath.Join(live, "S18wellboard")); err != nil || v != "../init.d/wellboard" {
				t.Fatal("partial mutation")
			}
			if kind == "regular" {
				if b, err := os.ReadFile(src); err != nil || string(b) != "keep" {
					t.Fatal("foreign file changed")
				}
			}
		})
	}
}

func TestEnableCandidateBoot104(t *testing.T) {
	for cut := 1; cut <= 7; cut++ {
		t.Run(fmt.Sprintf("cut-%d", cut), func(t *testing.T) {
			etc := legacyBootFixture104(t)
			ok := func() error { return nil }
			if err := SaveWithBoot104(etc, ok); err != nil {
				t.Fatal(err)
			}
			calls := 0
			err := enableCandidateBoot104(etc, func() error {
				calls++
				if calls == cut {
					return ErrSnapshot
				}
				return nil
			})
			if (err == nil) != (cut == 7) {
				t.Fatal(cut, calls, err)
			}
			got, err := candidateBootState104(etc)
			want := 6 - cut
			if cut == 1 {
				want = -1
			}
			if cut == 7 {
				want = 0
			}
			if err != nil || got != want {
				t.Fatal("unrecognised intermediate state", got, want, err)
			}
			if cut == 7 {
				if err := enableCandidateBoot104(etc, ok); err != nil {
					t.Fatal("retry", err)
				}
			}
			if err := parkCandidateBoot104(etc, ok); err != nil {
				t.Fatal("park", err)
			}
			if err := RestoreWithBoot104(etc, ok); err != nil {
				t.Fatal("restore", err)
			}
			if err := checkRestored104(etc); err != nil {
				t.Fatal(err)
			}
		})
	}
}
