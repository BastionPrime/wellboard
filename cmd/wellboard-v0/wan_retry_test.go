package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestScheduleWANRetryRequiresRegularMarker(t *testing.T) {
	dir := t.TempDir()
	regular := filepath.Join(dir, "regular")
	if err := os.WriteFile(regular, []byte("not command arguments"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "symlink")
	if err := os.Symlink(regular, link); err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{filepath.Join(dir, "missing"), dir, link} {
		if done := scheduleWANRetry(context.Background(), marker, nil, func(context.Context) {}); done != nil {
			t.Errorf("unexpected retry for %s", marker)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if done := scheduleWANRetry(ctx, regular, nil, func(context.Context) {}); done != nil {
		t.Error("scheduled retry with canceled context")
	}
}

func TestScheduleWANRetrySingleFlightAndCancellation(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "wan-pending")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan context.Context, 1)
	done := scheduleWANRetry(ctx, marker, nil, func(attempt context.Context) {
		started <- attempt
		<-attempt.Done()
	})
	if done == nil {
		t.Fatal("regular marker did not schedule retry")
	}
	select {
	case attempt := <-started:
		deadline, ok := attempt.Deadline()
		if !ok || time.Until(deadline) > wanRetryTimeout {
			t.Fatal("retry deadline missing or too long")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not start")
	}
	if next := scheduleWANRetry(ctx, marker, done, func(context.Context) {}); next != done {
		t.Fatal("scheduled concurrent retry")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("retry did not stop after cancellation")
	}
	if _, err := os.Lstat(marker); err != nil {
		t.Fatalf("Go changed the marker: %v", err)
	}
	if next := scheduleWANRetry(context.Background(), marker, done, func(context.Context) {}); next == nil || next == done {
		t.Fatal("persistent marker did not schedule a new attempt on the next tick")
	} else {
		select {
		case <-next:
		case <-time.After(2 * time.Second):
			t.Fatal("second retry did not finish")
		}
	}
}

func TestWANRetryCommandUsesFixedArguments(t *testing.T) {
	cmd := wanRetryCommand(context.Background())
	const path = "/usr/share/wellboard/network"
	if cmd.Path != path || !slices.Equal(cmd.Args, []string{path, "retry-wan"}) || cmd.Stdin != nil {
		t.Fatalf("unexpected helper: %q %q", cmd.Path, cmd.Args)
	}
}
