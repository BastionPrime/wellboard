package profilecmd

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestInspectTrialRuntime(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "core.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	digest := strings.Repeat("a", 64)
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v0/config" {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"revision":7,"sha256":%q,"in_flight":[]}`, digest)
	})}
	go s.Serve(l)
	defer s.Close()
	current := active104{core: os.Getpid(), manager: os.Getpid() + 1}
	read := func(context.Context) (active104, error) { return current, nil }
	want := current
	want.digest, want.revision = digest, 7
	if got, err := inspectTrialRuntime(ctx, path, read); err != nil || got != want {
		t.Fatalf("got %+v, %v; want %+v", got, err, want)
	}
	calls := 0
	if _, err := inspectTrialRuntime(ctx, path, func(context.Context) (active104, error) {
		calls++
		a := current
		if calls > 1 {
			a.manager++
		}
		return a, nil
	}); !errors.Is(err, errSetupConflict) || calls != 2 {
		t.Fatalf("changed manager: %d snapshots, %v", calls, err)
	}
	current.core++
	if _, err := inspectTrialRuntime(ctx, path, read); !errors.Is(err, errSetupConflict) {
		t.Fatalf("wrong socket peer: %v", err)
	}
}

func TestTrialCoreLockRetention(t *testing.T) {
	for _, mode := range []string{"success", "authorize denied", "canceled in command", "replaced lock"} {
		t.Run(mode, func(t *testing.T) {
			const wb, core, other = "procd_wellboard", "procd_wellboard-core", "procd_nikki"
			dir := t.TempDir()
			locks := serviceLocks104{}
			defer locks.close()
			for _, name := range []string{wb, core, other} {
				if err := locks.acquire(dir, name); err != nil {
					t.Fatal(err)
				}
			}
			outer, inner, nikki := locks[wb], locks[core], locks[other]
			blocked := func(name string) bool {
				t.Helper()
				f, err := os.Open(filepath.Join(dir, name+".lock"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
				if err != nil && err != unix.EWOULDBLOCK {
					t.Fatal(err)
				}
				return err != nil
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			refused := errors.New("authorization refused")
			authorized, ran := false, false
			err := locks.withTrialLocks(ctx, func() error {
				if locks[core] != inner || !blocked(core) || !blocked(wb) || !blocked(other) {
					t.Fatal("authorization lost locks")
				}
				authorized = true
				if mode == "authorize denied" {
					return refused
				}
				return nil
			}, func() error {
				if !authorized || !blocked(core) || !blocked(wb) {
					t.Fatal("incorrect locks or ordering at command launch")
				}
				ran = true
				switch mode {
				case "canceled in command":
					cancel()
					return ctx.Err()
				case "replaced lock":
					if err := os.Rename(inner.Name(), inner.Name()+".old"); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(inner.Name(), nil, 0600); err != nil {
						t.Fatal(err)
					}
				}
				return nil
			})
			want := map[string]error{"authorize denied": refused, "canceled in command": context.Canceled, "replaced lock": errSetupConflict}[mode]
			if !errors.Is(err, want) || !authorized || ran != (mode != "authorize denied") {
				t.Fatalf("authorized=%t, ran=%t, err=%v; want err=%v", authorized, ran, err, want)
			}
			if locks[wb] != outer || locks[other] != nikki || !blocked(wb) || !blocked(other) {
				t.Fatal("unrelated locks changed")
			}
			if mode == "replaced lock" {
				if locks[core] != inner || blocked(core) {
					t.Fatal("accepted replacement lock")
				}
			} else if locks[core] != inner || !blocked(core) {
				t.Fatal("original core lock lost")
			}
		})
	}
}
