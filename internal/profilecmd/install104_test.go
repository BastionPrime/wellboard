package profilecmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
)

func TestActivation104(t *testing.T) {
	for _, scenario := range []string{"ok", "expired", "links", "refresh", "apply", "start", "confirm", "confirm-lost", "sync-failed", "bad-journal", "rollback-failed", "rollback-unverified"} {
		t.Run(scenario, func(t *testing.T) {
			state := "pending"
			var trace []string
			step := func(name string) func() error {
				return func() error {
					trace = append(trace, name)
					if name == scenario {
						return errSetupConflict
					}
					if name == "start" && strings.HasPrefix(scenario, "rollback-") {
						return errSetupConflict
					}
					if name == "confirm" {
						if scenario == "bad-journal" {
							state = "corrupt"
							return errSetupConflict
						}
						if state == "confirmed" {
							if scenario == "sync-failed" {
								return migration.ErrSnapshotPublished
							}
							return nil
						}
						state = "confirmed"
						if scenario == "confirm-lost" || scenario == "sync-failed" {
							return migration.ErrSnapshotPublished
						}
					}
					return nil
				}
			}
			a := activation104{state: func() (string, error) {
				if state == "corrupt" {
					return "", errSetupConflict
				}
				return state, nil
			}, guard: func() error {
				if scenario == "expired" {
					state = "due"
					return errSetupConflict
				}
				return nil
			}, links: step("links"), refresh: step("refresh"), apply: step("apply"), start: step("start"), confirm: step("confirm"), rollback: func() error {
				if state == "confirmed" {
					t.Fatal("rollback after confirmation")
				}
				trace = append(trace, "rollback")
				if scenario == "rollback-failed" {
					return errSetupConflict
				}
				if scenario != "rollback-unverified" {
					state = "restored"
				}
				return nil
			}}
			err := a.finish()
			got := strings.Join(trace, " ")
			switch scenario {
			case "ok", "confirm-lost", "sync-failed":
				if scenario == "sync-failed" {
					if !errors.Is(err, migration.ErrSnapshotPublished) {
						t.Fatal(err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if got != "links refresh apply start confirm confirm" || state != "confirmed" {
					t.Fatal(got, state)
				}
			case "bad-journal", "rollback-failed", "rollback-unverified":
				if !errors.Is(err, migration.ErrRollbackFailed104) {
					t.Fatal(got, err)
				}
			default:
				if !errors.Is(err, migration.ErrReverted104) || state != "restored" {
					t.Fatal(got, err)
				}
				if scenario == "expired" && got != "rollback" || scenario != "expired" && !strings.HasSuffix(got, scenario+" rollback") {
					t.Fatal(got)
				}
			}
		})
	}
}

func TestActivationResult104(t *testing.T) {
	const valid = `{"subscriptions":2,"servers":3,"groups":2,"routes":4,"template_files":0,"groups_for_review":1}`
	want := migration.Inventory104{Subscriptions: 2, Servers: 3, Groups: 2, Routes: 4, GroupsForReview: 1}
	got, err := activationResult104("confirmed", nil, []byte(valid+"\n"))
	if err != nil || got != want {
		t.Fatalf("report: %+v %v", got, err)
	}
	for _, tc := range []struct {
		name, phase, reply string
		runErr, want       error
	}{
		{"lost", "confirmed", valid, errSetupConflict, migration.ErrSnapshotPublished},
		{"empty", "confirmed", "", nil, migration.ErrSnapshotPublished},
		{"null", "confirmed", "null", nil, migration.ErrSnapshotPublished},
		{"partial", "confirmed", `{"subscriptions":2}`, nil, migration.ErrSnapshotPublished},
		{"unknown", "confirmed", `{"error":"failure"}`, nil, migration.ErrSnapshotPublished},
		{"duplicate", "confirmed", strings.Replace(valid, `"servers":3`, `"servers":4,"servers":3`, 1), nil, migration.ErrSnapshotPublished},
		{"negative", "confirmed", strings.Replace(valid, `"servers":3`, `"servers":-1`, 1), nil, migration.ErrSnapshotPublished},
		{"invalid-review", "confirmed", strings.Replace(valid, `"groups_for_review":1`, `"groups_for_review":3`, 1), nil, migration.ErrSnapshotPublished},
		{"restored", "restored", valid, nil, migration.ErrReverted104},
		{"pending", "pending", valid, nil, migration.ErrRollbackFailed104},
		{"recovering", "recovering", valid, errSetupConflict, migration.ErrRollbackFailed104},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := activationResult104(tc.phase, tc.runErr, []byte(tc.reply))
			if !errors.Is(err, tc.want) || got != (migration.Inventory104{}) {
				t.Fatal(got, err)
			}
		})
	}
}

func TestTrialCommandTimeout(t *testing.T) {
	dir := t.TempDir()
	err := trialCommand104(350*time.Millisecond, "/bin/sh", "-c", `setsid /bin/sh -c 'echo armed >"$1/armed";sleep 1;echo recovered >"$1/recovered"' rollback "$1" &
 (echo ready >"$1/ready";sleep 1;echo late >"$1/late") & wait`, "trial", dir)
	if err == nil {
		t.Fatal("timeout not reported")
	}
	if _, err := os.Stat(filepath.Join(dir, "ready")); err != nil {
		t.Fatal("child never started")
	}
	if _, err := os.Stat(filepath.Join(dir, "armed")); err != nil {
		t.Fatal("independent worker never started")
	}
	time.Sleep(time.Second)
	if _, err := os.Stat(filepath.Join(dir, "recovered")); err != nil {
		t.Fatal("independent worker lost")
	}
	if _, err := os.Stat(filepath.Join(dir, "late")); !os.IsNotExist(err) {
		t.Fatal("child continued after timeout")
	}
}
