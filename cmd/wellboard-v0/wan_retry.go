package main

import (
	"context"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const (
	wanPendingPath  = "/var/run/wellboard-net/wan-pending"
	wanRetryTimeout = 10 * time.Second
)

func scheduleWANRetry(ctx context.Context, marker string, running <-chan struct{}, retry func(context.Context)) <-chan struct{} {
	if running != nil {
		select {
		case <-running:
		default:
			return running
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if info, err := os.Lstat(marker); err != nil || !info.Mode().IsRegular() {
		return nil
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		attempt, cancel := context.WithTimeout(ctx, wanRetryTimeout)
		defer cancel()
		if attempt.Err() == nil {
			retry(attempt)
		}
	}()
	return done
}

func retryWAN(ctx context.Context) {
	// The shell owns the marker and lock, including the normal flock-busy result.
	_ = wanRetryCommand(ctx).Run()
}

func wanRetryCommand(ctx context.Context) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "/usr/share/wellboard/network", "retry-wan")
	// Kill shell children too: they may have inherited the lock fd.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != syscall.ESRCH {
			return err
		}
		return os.ErrProcessDone
	}
	return cmd
}
