package hwid

import (
	"errors"
	"os"
	"sync"
	"syscall"
	"testing"
)

func TestConcurrentFirstLoad(t *testing.T) {
	const n = 16
	dir := t.TempDir()
	ids := make([]*Identity, n)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			m := NewManager(dir, true)
			m.MAC = "02:00:00:00:00:01"
			<-start
			id, err := m.Load()
			if err != nil {
				t.Error("first load failed")
				return
			}
			ids[i] = id
		}(i)
	}
	close(start)
	wg.Wait()
	stored, err := NewManager(dir, true).Load()
	if err != nil {
		t.Fatal("cannot reload identity")
	}
	for _, id := range ids {
		if id == nil || id.HWID != stored.HWID || id.Salt != stored.Salt {
			t.Fatal("concurrent first loads returned different device identities")
		}
	}
}

func TestContendedIdentityLock(t *testing.T) {
	m := NewManager(t.TempDir(), true)
	m.MAC = "02:00:00:00:00:01"
	dir, err := os.Open(m.Dir)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if err = syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err = m.Load(); !errors.Is(err, syscall.EWOULDBLOCK) {
		t.Fatal("expected bounded lock failure")
	}
	if _, err = os.Stat(m.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("identity created while locked")
	}
}
