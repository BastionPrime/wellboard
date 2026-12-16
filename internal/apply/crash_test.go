package apply

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/wellboard/wellboard/internal/store"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
)

func TestCrash(t *testing.T) {
	if phase := os.Getenv("WB_CRASH_PHASE"); phase != "" {
		r := &stubRuntime{}
		m := NewSafe(store.Vault{Root: os.Getenv("WB_VAULT")}, r, 0)
		m.checkpoint = func(name string) {
			if name == phase {
				os.Exit(77)
			}
		}
		if phase == "RECOVERY_REQUIRED" {
			r.failInstall = true
		}
		if phase == "DRAFT" {
			m.runtime = reject{r, errors.New("bad candidate")}
		}
		if phase == "COMPENSATED" {
			m.runtime = exitAfterRestore{r}
		}
		s, _ := m.Begin(1, candidate(2), false)
		_ = m.Decide(s.ID, phase == "COMMITTED")
		t.Fatal("missed phase")
	}
	var schema struct {
		Properties struct{ State struct{ Enum []string } }
	}
	var fixtures []Status
	for file, target := range map[string]any{"model/transaction.schema.json": &schema, "fixtures/apply-states.json": &fixtures} {
		b, e := os.ReadFile("../../contracts/" + file)
		if e != nil || json.Unmarshal(b, target) != nil {
			t.Fatal(file, e)
		}
	}
	if len(fixtures) != 10 || len(schema.Properties.State.Enum) != 10 {
		t.Fatal("contract drift")
	}
	for i, phase := range append(schema.Properties.State.Enum, "COMPENSATED") {
		t.Run(phase, func(t *testing.T) {
			if i < len(fixtures) && (fixtures[i].State != phase || (fixtures[i].Deadline != nil) != (phase == "WAITING_CONFIRMATION")) {
				t.Fatal("fixture")
			}
			m, r := baseline(t)
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrash$")
			cmd.Env = append(os.Environ(), "WB_CRASH_PHASE="+phase, "WB_VAULT="+m.vault.Root)
			out, e := cmd.CombinedOutput()
			if e == nil || cmd.ProcessState.ExitCode() != 77 {
				t.Fatalf("%s %v", out, e)
			}
			for n := 0; n < 2; n++ {
				fresh := NewSafe(m.vault, r, 0)
				if err := fresh.Recover(); err != nil {
					t.Fatal(err)
				}
				j, e := m.vault.Read()
				if e != nil || j.Pending || (j.History[0].Revision == 2) != (phase == "COMMITTED") {
					t.Fatal(j, e)
				}
				if phase == "COMPENSATED" && j.History[0].Revision != 4 {
					t.Fatal(j)
				}
				if j.Transaction != "" {
					st := fresh.Status()
					if st.ProfileID != j.History[0].ID || st.BaseRevision != 1 || st.Revision != j.History[0].Revision || st.CompletedAt == nil || st.StartedAt.IsZero() {
						t.Fatal(st)
					}
				}
			}
		})
	}
}

type reject struct {
	*stubRuntime
	cause error
}

func (r reject) Validate(context.Context, Plan) error { return r.cause }
func TestNoSpaceCorrupt(t *testing.T) {
	m, r := baseline(t)
	m.runtime = reject{r, syscall.ENOSPC}
	s, e := m.Begin(1, candidate(2), false)
	if !errors.Is(e, syscall.ENOSPC) || s.State != "DRAFT" || r.installed != "" {
		t.Fatal(s, e)
	}
	path := filepath.Join(m.vault.Root, "journal.json")
	b, _ := os.ReadFile(path)
	var j store.Journal
	json.Unmarshal(b, &j)
	j.History[0].Revision++
	b, _ = json.Marshal(j)
	if os.WriteFile(path, b, 0600) != nil || m.Recover() == nil || !r.safe {
		t.Fatal("corruption")
	}
}

type exitAfterRestore struct{ *stubRuntime }

func (r exitAfterRestore) Health(_ context.Context, p Plan) error {
	var h struct{ Revision uint64 }
	if json.Unmarshal(p.Profile, &h) == nil && h.Revision == 3 {
		os.Exit(77)
	}
	return nil
}
