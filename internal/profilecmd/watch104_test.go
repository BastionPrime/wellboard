package profilecmd

import (
	"fmt"
	"io"
	"os"
	"strings"
	"testing"
	"time"
)

func TestWatchPID104(t *testing.T) {
	raw := `{"wb-migrate104":{"instances":{"guard":{"running":true,"pid":42,"command":["/etc/.wellboard-recovery104/profile","migrate104-recovery-watch"]}}}}`
	if watchPID104([]byte(raw)) != 42 {
		t.Fatal("guard not recognised")
	}
	for key, bad := range map[string]string{"guard": "unknown", "true": "false", "42": "1", "/profile": "/other", "-watch": "-tick", `"pid":42`: `"pid":42,"pid":43`} {
		if watchPID104([]byte(strings.Replace(raw, key, bad, 1))) != 0 {
			t.Fatal(key)
		}
	}
}

func TestWatchDeadline104(t *testing.T) {
	states := []string{"pending", "due", "recovering", "restored"}
	ticks := 0
	var slept time.Duration
	status := supervise104(func() (string, error) {
		if len(states) == 0 {
			t.Fatal("extra read")
		}
		state := states[0]
		states = states[1:]
		return state, nil
	}, func() bool { ticks++; return ticks == 2 }, func(d time.Duration) { slept += d }, io.Discard)
	if status != 0 || ticks != 2 || slept != 7*time.Second || len(states) != 0 {
		t.Fatal(status, ticks, slept)
	}
}

func TestGuardExecutable104(t *testing.T) {
	raw := []byte(fmt.Sprintf(`{"wb-migrate104":{"instances":{"guard":{"running":true,"pid":%d,"command":["/etc/.wellboard-recovery104/profile","migrate104-recovery-watch"]}}}}`, os.Getpid()))
	if !guardMatches104(raw, "/proc/self/exe") || guardMatches104(raw, "/bin/sh") || guardMatches104(raw, "/nonexistent") {
		t.Fatal("guard executable")
	}
}

func TestWatchConfirmed104(t *testing.T) {
	reads := 0
	rc := supervise104(func() (string, error) {
		reads++
		if reads == 1 {
			return "pending", nil
		}
		return "confirmed", nil
	}, func() bool { t.Fatal("rollback after confirmation"); return false }, func(d time.Duration) {
		if d != 2*time.Second || reads != 1 {
			t.Fatal("extra wait")
		}
	}, io.Discard)
	if rc != 0 || reads != 2 {
		t.Fatal(rc, reads)
	}
}
