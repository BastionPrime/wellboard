package profilecmd

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTrialRuntimePin(t *testing.T) {
	for _, tc := range []string{"stale", "gone", "one read", "wrong PID", "failed read", "replaced", "changed ready", "unsafe ready", "wrong mode", "symlink", "hardlink", "shared directory", "renamed directory", "live", "file"} {
		t.Run(tc, func(t *testing.T) {
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := filepath.Join(t.TempDir(), "r")
			ok(os.Mkdir(dir, 0700))
			if !trialRuntimeClear(dir) {
				t.Fatal("empty runtime blocked")
			}
			path, ready := filepath.Join(dir, "core.sock"), filepath.Join(dir, "manager.ready")
			start := func() *net.UnixListener {
				t.Helper()
				l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
				ok(err)
				l.SetUnlinkOnClose(false)
				ok(os.Chmod(path, 0600))
				t.Cleanup(func() { l.Close() })
				return l
			}
			l := start()
			ok(os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600))
			if trialRuntimeClear(dir) {
				t.Fatal("candidate markers ignored")
			}
			switch tc {
			case "unsafe ready":
				ok(os.Chmod(ready, 0644))
			case "wrong mode":
				ok(os.Chmod(path, 0644))
			case "hardlink":
				ok(os.Link(path, path+".link"))
			case "shared directory":
				ok(os.Chmod(dir, 0777))
			case "symlink":
				ok(os.Rename(path, path+".old"))
				ok(os.Symlink(path+".old", path))
			}
			var pin trialRuntimePin
			defer pin.close()
			live := active104{revision: 1, core: 21, manager: os.Getpid()}
			if tc == "wrong PID" {
				live.manager++
			}
			for i := 0; i < 2; i++ {
				if i == 1 && tc == "one read" {
					break
				}
				var problem error
				if i == 1 && tc == "failed read" {
					problem = errSetupConflict
				}
				state, err := pin.inspect(dir, func() (active104, error) { return live, problem })
				if state != live || err != problem {
					t.Fatal("inspection changed stop decision")
				}
			}
			if tc != "live" {
				ok(l.Close())
			}
			switch tc {
			case "gone":
				ok(os.Remove(path))
				ok(os.Remove(ready))
			case "replaced":
				ok(os.Remove(path))
				ok(start().Close())
			case "file":
				ok(os.Remove(path))
				ok(os.WriteFile(path, []byte("foreign"), 0600))
			case "changed ready":
				ok(os.Rename(ready, ready+".prev"))
				ok(os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600))
			case "renamed directory":
				ok(os.Rename(dir, dir+".old"))
				ok(os.Mkdir(dir, 0700))
				ok(start().Close())
				ok(os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600))
			}
			before, _ := os.Lstat(path)
			prior, _ := os.Lstat(ready)
			pin.clean()
			if tc == "gone" || tc == "stale" {
				if !trialRuntimeClear(dir) {
					t.Fatal("own stale runtime not removed")
				}
				return
			}
			if trialRuntimeClear(dir) {
				t.Fatal("ambiguous runtime cleared")
			}
			after, err := os.Lstat(path)
			if tc == "changed ready" {
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatal("original dead socket left")
				}
			} else if err != nil || !os.SameFile(before, after) {
				t.Fatal("removed a live or untrusted entry")
			}
			if current, err := os.Lstat(ready); err != nil || !os.SameFile(prior, current) {
				t.Fatal("removed an untrusted readiness marker")
			}
			if tc == "renamed directory" {
				if _, err := os.Lstat(filepath.Join(dir+".old", "core.sock")); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestManualRunningTrialStop(t *testing.T) {
	for _, mode := range []string{"running", "stopped", "guard", "journal", "foreign", "wrong-sha", "revision", "manager", "pid-change", "config-change", "lost-marker", "failure", "still-running", "off-status", "lost-lock", "changed-marker", "changed-uci"} {
		t.Run(mode, func(t *testing.T) {
			var calls, reads, guards, marks, verifies int
			sha := strings.Repeat("a", 64)
			s := trialStop{
				uci: func(retry bool) error {
					if retry || mode == "changed-uci" {
						return errSetupConflict
					}
					return nil
				},
				check: func() error {
					guards++
					if mode == "guard" && guards == 2 || mode == "lost-lock" && guards == 3 {
						return errSetupConflict
					}
					return nil
				},
				marker: func() error {
					marks++
					if mode == "lost-marker" && marks == 2 || mode == "changed-marker" && marks == 4 {
						return errSetupConflict
					}
					return nil
				},
				stopped: func() error {
					if mode == "stopped" || calls == 1 && mode != "still-running" {
						return nil
					}
					return errSetupConflict
				},
				identity: func(retry bool) (string, error) {
					if retry {
						t.Fatal("unexpected retry")
					}
					if mode == "journal" {
						return "", errSetupConflict
					}
					if mode == "wrong-sha" {
						return strings.Repeat("b", 64), nil
					}
					return sha, nil
				},
				runtime: func() (active104, error) {
					reads++
					a := active104{manager: 5, core: 7, revision: 1, digest: sha}
					switch mode {
					case "foreign":
						return active104{}, errSetupConflict
					case "revision":
						a.revision++
					case "manager":
						a.manager = a.core
					case "pid-change":
						a.core += reads
					case "config-change":
						if reads == 2 {
							a.digest = strings.Repeat("d", 64)
						}
					}
					return a, nil
				},
				disable: func(auth func() error) error {
					if err := auth(); err != nil {
						return err
					}
					calls++
					if mode == "failure" {
						return errSetupConflict
					}
					return nil
				},
				verify: func() error {
					verifies++
					if mode == "off-status" {
						return errSetupConflict
					}
					return nil
				},
			}
			err := s.run()
			if (err == nil) != (mode == "running" || mode == "stopped") {
				t.Fatal(mode, err)
			}
			want := 0
			switch mode {
			case "running", "failure", "still-running", "off-status", "lost-lock", "changed-marker":
				want = 1
			}
			if calls != want || mode == "running" && (verifies != 1 || reads != 2) || mode == "stopped" && reads != 0 {
				t.Fatal(mode, calls, reads, verifies)
			}
		})
	}
}

func TestTrialInterruptedStop(t *testing.T) {
	for _, mode := range []string{"commit", "ended", "foreign", "restarted", "different-core", "lock", "again", "no-commit", "journal", "re-enabled"} {
		t.Run(mode, func(t *testing.T) {
			sha := strings.Repeat("d", 64)
			n, rechecks, verified := 0, 0, false
			s := trialStop{
				uci: func(retry bool) error {
					if retry != (n == 1) {
						t.Fatal("wrong phase")
					}
					if retry && mode == "re-enabled" {
						return errSetupConflict
					}
					return nil
				},
				check: func() error {
					if mode == "lock" && n > 0 {
						return errSetupConflict
					}
					return nil
				},
				marker: func() error {
					if mode == "journal" && n > 0 {
						return errSetupConflict
					}
					return nil
				},
				stopped: func() error {
					if n == 2 || mode == "ended" && n == 1 {
						return nil
					}
					return errSetupConflict
				},
				verify: func() error { verified = true; return nil },
				identity: func(retry bool) (string, error) {
					if retry {
						rechecks++
						if n != 1 {
							t.Fatal("unarmed")
						}
						if mode == "no-commit" {
							return "", errSetupConflict
						}
						if mode == "different-core" {
							return strings.Repeat("e", 64), nil
						}
					}
					return sha, nil
				},
				runtime: func() (active104, error) {
					a := active104{manager: 5, core: 7, revision: 1, digest: sha}
					if n > 0 {
						if mode == "foreign" {
							return active104{}, errSetupConflict
						}
						if mode == "restarted" {
							a.manager++
						}
					}
					return a, nil
				},
				disable: func(auth func() error) error {
					if err := auth(); err != nil {
						return err
					}
					n++
					if n == 1 || mode == "again" {
						return errTrialCommandFailed
					}
					return nil
				},
			}
			err := s.run()
			ok := mode == "commit" || mode == "ended"
			want := 1
			if mode == "commit" || mode == "again" {
				want = 2
			}
			if (err == nil) != ok || verified != ok || n != want || rechecks > 1 || n == 2 && rechecks != 1 {
				t.Fatal(mode, err, n, rechecks, verified)
			}
		})
	}
}

func TestTrialRestoreYieldsBeforeAPK(t *testing.T) {
	ok := func() error { return nil }
	conflict := func() error { return errSetupConflict }
	if beforeTrialRestore(conflict, ok) != errManualBusy {
		t.Fatal("did not yield locks to waiting init")
	}
	if beforeTrialRestore(conflict, conflict) != errSetupConflict {
		t.Fatal("ignored live process")
	}
	if beforeTrialRestore(ok, conflict) != nil {
		t.Fatal("strict verification rejected")
	}
}

func TestTrialRuntimeAfterEarlyRecovery(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "core.sock")
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	l.SetUnlinkOnClose(false)
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, "trial.Ab1234")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(stage); err != nil {
		t.Fatal(err)
	}
	ok := func() error { return nil }
	var pin trialRuntimePin
	defer pin.close()
	s := trialStop{check: ok, stopped: ok, runtime: func() (active104, error) {
		t.Fatal("already-stopped trial attempted live verification")
		return active104{}, errSetupConflict
	}}
	if err := s.run(); err != nil {
		t.Fatal(err)
	}
	pin.clean()
	before, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []bool{false, true} {
		if marker {
			// Linux PIDs are below 2^31-1 regardless of pid_max.
			if err := os.WriteFile(filepath.Join(dir, "manager.ready"), []byte("2147483647"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		prior, _ := os.Lstat(filepath.Join(dir, "manager.ready"))
		if !trialRuntimeClear(dir) {
			t.Fatal("next trial rejects stopped runtime")
		}
		if !confirmTrialRuntime(dir, t.TempDir(), t.TempDir()) {
			t.Fatal("confirmation rejects stopped runtime")
		}
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(before, after) {
			t.Fatal("unverified socket was removed or replaced")
		}
		if marker {
			now, err := os.Lstat(filepath.Join(dir, "manager.ready"))
			if err != nil || !os.SameFile(prior, now) {
				t.Fatal("unverified readiness was removed or replaced")
			}
		}
	}
	// Model the pinned Core's ordinary start: it unlinks the old endpoint
	// immediately before bind. The same guard now rejects the new listener.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fresh, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if trialRuntimeClear(dir) {
		t.Fatal("fresh listener accepted")
	}
}

func TestTrialRuntimeAmbiguous(t *testing.T) {
	for _, mode := range []string{"listener", "bound stream", "datagram", "seqpacket", "wrong mode", "foreign owner", "symlink", "hardlink", "regular", "shared directory", "stage", "stage symlink", "ready only", "live PID", "invalid PID", "ready mode", "ready symlink", "ready hardlink"} {
		t.Run(mode, func(t *testing.T) {
			ok := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			dir := t.TempDir()
			path, ready := filepath.Join(dir, "core.sock"), filepath.Join(dir, "manager.ready")
			kind := unix.SOCK_STREAM
			if mode == "datagram" {
				kind = unix.SOCK_DGRAM
			} else if mode == "seqpacket" {
				kind = unix.SOCK_SEQPACKET
			}
			fd, err := unix.Socket(unix.AF_UNIX, kind|unix.SOCK_CLOEXEC, 0)
			ok(err)
			t.Cleanup(func() {
				if fd >= 0 {
					unix.Close(fd)
				}
			})
			ok(unix.Bind(fd, &unix.SockaddrUnix{Name: path}))
			ok(os.Chmod(path, 0600))
			switch mode {
			case "listener":
				ok(unix.Listen(fd, 1))
			case "bound stream", "datagram", "seqpacket":
			default:
				ok(unix.Close(fd))
				fd = -1
			}
			switch mode {
			case "wrong mode":
				ok(os.Chmod(path, 0644))
			case "foreign owner":
				if os.Geteuid() != 0 {
					t.Skip("requires root in the test container")
				}
				ok(os.Chown(path, 65534, -1))
			case "symlink":
				ok(os.Rename(path, path+".old"))
				ok(os.Symlink(path+".old", path))
			case "hardlink":
				ok(os.Link(path, path+".hard"))
			case "regular":
				ok(os.Remove(path))
				ok(os.WriteFile(path, []byte("foreign"), 0600))
			case "shared directory":
				ok(os.Chmod(dir, 0777))
			case "stage":
				ok(os.Mkdir(filepath.Join(dir, "trial.Ab1234"), 0700))
			case "stage symlink":
				ok(os.Symlink("missing", filepath.Join(dir, "trial.Ab1234")))
			case "ready only":
				ok(os.Remove(path))
				ok(os.WriteFile(ready, []byte("2147483647"), 0600))
			case "live PID":
				ok(os.WriteFile(ready, []byte(strconv.Itoa(os.Getpid())), 0600))
			case "invalid PID":
				ok(os.WriteFile(ready, []byte("0214748364"), 0600))
			case "ready mode":
				ok(os.WriteFile(ready, []byte("2147483647"), 0644))
			case "ready symlink":
				ok(os.Symlink("missing", ready))
			case "ready hardlink":
				ok(os.WriteFile(ready, []byte("2147483647"), 0600))
				ok(os.Link(ready, ready+".hard"))
			}
			before, _ := os.Lstat(path)
			beforeReady, _ := os.Lstat(ready)
			if trialRuntimeClear(dir) {
				t.Fatal("ambiguous runtime admitted")
			}
			after, _ := os.Lstat(path)
			afterReady, _ := os.Lstat(ready)
			if before != nil && !os.SameFile(before, after) || beforeReady != nil && !os.SameFile(beforeReady, afterReady) {
				t.Fatal("ambiguous entry removed or replaced")
			}
		})
	}
}
