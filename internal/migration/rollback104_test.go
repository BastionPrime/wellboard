package migration

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestAutoRollback104(t *testing.T) {
	for _, phase := range []string{"preflight", "old-slot", "links", "between-files", "service-failure", "unsafe", "success"} {
		t.Run(phase, func(t *testing.T) {
			etc := legacyBootFixture104(t)
			off := func() error { return nil }
			if phase == "old-slot" {
				if err := SaveWithBoot104(etc, off); err != nil {
					t.Fatal(err)
				}
			}
			calls, rollbacks, installs, resumes := 0, 0, 0, 0
			guard := func() error {
				calls++
				switch phase {
				case "preflight":
					return ErrSnapshot
				case "links":
					if calls == 3 {
						return ErrSnapshot
					}
				case "between-files", "service-failure", "unsafe":
					if calls == 7 {
						if _, err := os.Lstat(filepath.Join(etc, "config", "wellboard")); !os.IsNotExist(err) {
							t.Fatal("first file still present")
						}
						if _, err := os.Lstat(filepath.Join(etc, "config", "nikki")); err != nil {
							t.Fatal(err)
						}
						return ErrSnapshot
					}
				}
				return nil
			}
			restore := func() error {
				rollbacks++
				return rollback104(etc, func() error { installs++; return nil }, off, func() error {
					if phase == "unsafe" {
						return ErrSnapshot
					}
					return nil
				}, func() error {
					resumes++
					if err := checkRestored104(etc); err != nil {
						t.Fatal("premature resume", err)
					}
					if phase == "service-failure" && resumes == 1 {
						return ErrSnapshot
					}
					return nil
				})
			}
			err := saveOrRollback104(etc, guard, restore, nil, nil)
			switch phase {
			case "old-slot", "preflight", "success":
				if (err == nil) != (phase == "success") || rollbacks != 0 {
					t.Fatal("wrong rollback scope", err, rollbacks)
				}
				if phase == "old-slot" {
					if !errors.Is(err, ErrRollbackExists) {
						t.Fatal(err)
					}
					slot := filepath.Join(etc, ".wellboard-uci104")
					if !parked104(etc, slot) {
						t.Fatal("existing boot snapshot modified")
					}
					for _, name := range uciNames104 {
						data, e := os.ReadFile(filepath.Join(slot, name))
						if e != nil || string(data) != name {
							t.Fatal("existing config lost", name, e)
						}
						if _, e := os.Lstat(filepath.Join(etc, "config", name)); !os.IsNotExist(e) {
							t.Fatal("unexpected restore", name, e)
						}
					}
					if err := RestoreWithBoot104(etc, off); err != nil || checkRestored104(etc) != nil {
						t.Fatal("existing snapshot unusable", err)
					}
				}
			case "unsafe":
				if !errors.Is(err, ErrRollbackFailed104) || installs != 0 || resumes != 0 {
					t.Fatal("resumed despite guard", err)
				}
			case "service-failure":
				if !errors.Is(err, ErrRollbackFailed104) || errors.Is(err, ErrReverted104) || resumes != 1 {
					t.Fatal("failed resume accepted", err)
				}
				if err := restore(); err != nil || resumes != 2 || installs != 1 {
					t.Fatal("retry", err, installs, resumes)
				}
			default:
				if !errors.Is(err, ErrReverted104) || rollbacks != 1 || installs != 1 || resumes != 1 || checkRestored104(etc) != nil {
					t.Fatal("rollback failed", err, installs, resumes)
				}
			}
		})
	}
}
