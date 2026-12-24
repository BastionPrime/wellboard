package apply

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/wellboard/wellboard/internal/store"
)

type stubRuntime struct {
	installed                     string
	failHealth, failInstall, safe bool
}

func (r *stubRuntime) Validate(context.Context, Plan) error { return nil }
func (r *stubRuntime) Install(_ context.Context, p Plan) error {
	if r.failInstall {
		return errors.New("install")
	}
	r.installed = string(p.Profile)
	return nil
}

func (r *stubRuntime) Health(context.Context, Plan) error {
	if r.failHealth {
		r.failHealth = false
		return errors.New("health")
	}
	return nil
}

func (r *stubRuntime) SafeMode(context.Context) error { r.safe = true; return nil }
func candidate(i int) Change {
	b := []byte("shared")
	key := store.Digest(b)
	return Change{Plan: Plan{[]byte(fmt.Sprintf(`{"schema_version":1,"id":"p%d"}`, i)), map[string]string{"geo": key}}, Blobs: map[string][]byte{key: b}}
}

func baseline(t *testing.T) (*SafeManager, *stubRuntime) {
	t.Helper()
	r := new(stubRuntime)
	m := NewSafe(store.Vault{Root: t.TempDir()}, r, 0)
	if err := m.Bootstrap(candidate(1), 1); err != nil {
		t.Fatal(err)
	}
	return m, r
}

func TestBootstrapContextCancelled(t *testing.T) {
	v := store.Vault{Root: t.TempDir()}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := NewSafe(v, new(stubRuntime), 0).BootstrapContext(ctx, candidate(1), 1)
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	files, err := os.ReadDir(v.Root)
	if err != nil || len(files) != 0 {
		t.Fatal("cancelled bootstrap changed vault")
	}
}

func TestSafeTimeout(t *testing.T) {
	m, r := baseline(t)
	m.window = 100 * time.Millisecond
	s, e := m.Begin(1, candidate(2), false)
	if e != nil || s.State != "WAITING_CONFIRMATION" {
		t.Fatal(s, e)
	}
	if _, e = m.Begin(1, candidate(3), false); !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	end := time.Now().Add(2 * time.Second)
	for time.Now().Before(end) && m.Status().State != "ROLLED_BACK" {
		time.Sleep(time.Millisecond)
	}
	if m.Status().State != "ROLLED_BACK" || !strings.Contains(r.installed, "p1") {
		t.Fatal(m.Status())
	}
	if m.Decide(s.ID, true) == nil {
		t.Fatal("expired")
	}
}

func TestSafeRestart(t *testing.T) {
	m, r := baseline(t)
	if _, e := m.Begin(1, candidate(2), false); e != nil {
		t.Fatal(e)
	}
	m.timer.Stop()
	m = NewSafe(m.vault, r, 0)
	if err := m.Recover(); err != nil || !strings.Contains(r.installed, "p1") {
		t.Fatal(err, r.installed)
	}
	j, e := m.vault.Read()
	if e != nil || j.Pending || j.History[0].Revision != 3 {
		t.Fatal(j, e)
	}
}

func TestSafeFailure(t *testing.T) {
	m, r := baseline(t)
	r.failHealth = true
	if s, e := m.Begin(1, candidate(2), true); e == nil || s.State != "ROLLED_BACK" {
		t.Fatal(s, e)
	}
	r.failInstall = true
	if s, e := m.Begin(3, candidate(2), true); e == nil || s.State != "RECOVERY_REQUIRED" || !r.safe {
		t.Fatal(s, e)
	}
	r.failInstall = false
	if err := m.Recover(); err != nil {
		t.Fatal(err)
	}
}

func TestSafeHistory(t *testing.T) {
	m, r := baseline(t)
	for i := 2; i <= 8; i++ {
		if _, e := m.Begin(uint64(i-1), candidate(i), true); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := m.Begin(1, candidate(9), true); !errors.Is(e, ErrRevision) {
		t.Fatal(e)
	}
	items, e := os.ReadDir(m.vault.Root)
	if e != nil || len(items) != 8 {
		t.Fatal(items, e)
	}
	for i := 1; i <= 5; i++ {
		s, e := m.Restore(uint64(8+2*(i-1)), i, "tester")
		if e != nil || !strings.Contains(r.installed, fmt.Sprintf("p%d", 8-i)) {
			t.Fatal(e, r.installed)
		}
		if e = m.Decide(s.ID, i == 5); e != nil {
			t.Fatal(e)
		}
	}
	j, e := m.vault.Read()
	if e != nil || j.History[0].Revision != 17 || j.History[0].ID != "p3" {
		t.Fatal(j, e)
	}
	if e = os.WriteFile(filepath.Join(m.vault.Root, j.History[0].Sources["geo"]), []byte("corrupt"), 0600); e != nil {
		t.Fatal(e)
	}
	if m.Recover() == nil || !r.safe {
		t.Fatal("corruption ignored")
	}
}

func TestSafeCorruptCandidate(t *testing.T) {
	m, r := baseline(t)
	s, e := m.Begin(1, candidate(2), false)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(m.vault.Root, m.pending.Digest)); e != nil {
		t.Fatal(e)
	}
	if m.Decide(s.ID, true) == nil || m.Status().State != "ROLLED_BACK" || !strings.Contains(r.installed, "p1") {
		t.Fatal("committed missing candidate")
	}
}
