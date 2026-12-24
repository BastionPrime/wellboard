package profilecmd

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// The ARM overlay is a test binary, not the profile executable.
func init() {
	if len(os.Args) > 1 && os.Args[1] == trialSupervisorCommand {
		Main("test")
		os.Exit(0)
	}
}

func TestManualTrialCommandHelper(t *testing.T) {
	mode := os.Getenv("WB_TRIAL_COMMAND_TEST")
	if mode == "" {
		return
	}
	dir := os.Getenv("WB_TRIAL_COMMAND_DIR")
	role := func(mode string) *exec.Cmd {
		cmd := exec.Command("/proc/self/exe", "-test.run=^TestManualTrialCommandHelper$")
		cmd.Env = append(os.Environ(), "WB_TRIAL_COMMAND_TEST="+mode)
		return cmd
	}
	switch mode {
	case "owner":
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		defer w.Close()
		cmd := role("supervisor")
		cmd.ExtraFiles = []*os.File{r}
		cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := cmd.Run(); err != nil {
			t.Fatal(err)
		}
	case "supervisor":
		r := os.NewFile(3, "owner")
		defer r.Close()
		cmd := role("blocked")
		if err := superviseTrialGroup(r, cmd, 12*time.Second); err == nil {
			t.Fatal("blocked command succeeded")
		}
	case "blocked":
		lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
			t.Fatal(err)
		}
		child := role("holder")
		child.ExtraFiles = []*os.File{lock}
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		defer child.Process.Kill()
		recovery := role("recovery")
		recovery.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		if err := recovery.Start(); err != nil {
			t.Fatal(err)
		}
		defer recovery.Process.Kill()
		if err := os.WriteFile(filepath.Join(dir, "ready"), []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			t.Fatal(err)
		}
		time.Sleep(15 * time.Second)
	case "holder":
		f := os.NewFile(3, "inherited-lock")
		defer f.Close()
		time.Sleep(15 * time.Second)
	case "recovery":
		f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		for end := time.Now().Add(14 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			err = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
			if err == nil {
				if err := os.WriteFile(filepath.Join(dir, "recovered"), nil, 0600); err != nil {
					t.Fatal(err)
				}
				return
			}
			if err != unix.EWOULDBLOCK {
				t.Fatal(err)
			}
		}
		t.Fatal("recovery did not acquire the lock")
	default:
		t.Fatal("wrong fixture role")
	}
}

func TestManualTrialCommandOwnerDeath(t *testing.T) {
	dir := t.TempDir()
	owner := exec.Command("/proc/self/exe", "-test.run=^TestManualTrialCommandHelper$")
	owner.Env = append(os.Environ(), "WB_TRIAL_COMMAND_TEST=owner", "WB_TRIAL_COMMAND_DIR="+dir)
	if err := owner.Start(); err != nil {
		t.Fatal(err)
	}
	defer owner.Wait()
	defer owner.Process.Kill()
	waitFile := func(name string) []byte {
		t.Helper()
		for end := time.Now().Add(4 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
			data, err := os.ReadFile(filepath.Join(dir, name))
			if err == nil {
				return data
			}
			if !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
		t.Fatalf("timed out waiting for %s", name)
		return nil
	}
	waitFile("ready")
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != unix.EWOULDBLOCK {
		t.Fatalf("lock before owner death: %v", err)
	}
	if err := owner.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitFile("recovered")
}

func TestManualTrialCommandDeadline(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	cmd := exec.Command("/bin/sh", "-c", "exec sleep 15")
	start := time.Now()
	if err := superviseTrialGroup(r, cmd, 100*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) || cmd.ProcessState == nil || time.Since(start) > 3*time.Second {
		t.Fatalf("deadline did not stop and reap the command: %v", err)
	}
}

func TestManualTrialCommandOwnerAlreadyGone(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "exit 0")
	if err := superviseTrialGroup(r, cmd, time.Second); !errors.Is(err, errTrialCommandFailed) || cmd.Process != nil {
		t.Fatalf("closed owner pipe allowed launch: %v", err)
	}
}
