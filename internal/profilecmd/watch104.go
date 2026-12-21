package profilecmd

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func supervise104(state func() (string, error), tick func() bool, pause func(time.Duration), log io.Writer) int {
	failures := 0
	for {
		phase, err := state()
		if err != nil {
			fmt.Fprintln(log, "migration journal invalid")
			return 1
		}
		switch phase {
		case "restored", "confirmed":
			return 0
		case "pending":
			pause(2 * time.Second)
			continue
		case "due", "recovering":
		default:
			return 1
		}
		if tick() {
			end, err := state()
			if err == nil && (end == "restored" || end == "confirmed") {
				return 0
			}
		}
		failures++
		if failures == 1 || failures%12 == 0 {
			fmt.Fprintln(log, "migration recovery deferred; checking again")
		}
		pause(5 * time.Second)
	}
}

func (h helper) watch104() int {
	if os.Geteuid() != 0 || migration.VerifyRecovery104() != nil || migration.CheckWatch104() != nil {
		return 1
	}
	lock := serviceLocks104{}
	defer lock.close()
	if lock.acquire("/var/lock", "wb-migrate104-guard") != nil {
		return 1
	}
	rc := supervise104(migration.WatchState104, func() bool {
		return h.runExchange([]string{"migrate104-recovery-tick"}, nil, io.Discard) == 0
	}, time.Sleep, os.Stderr)
	if rc == 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/bin/ubus", "-t", "3", "call", "service", "delete", `{"name":"wb-migrate104","instance":"guard"}`)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		if cmd.Run() != nil {
			return 1
		}
	}
	return rc
}

func watchPID104(raw []byte) int {
	var reply map[string]map[string]json.RawMessage
	if !model.ProcdJSON(raw, &reply) || len(reply) != 1 {
		return 0
	}
	var instances map[string]json.RawMessage
	if json.Unmarshal(reply[migration.WatchService104]["instances"], &instances) != nil || len(instances) != 1 {
		return 0
	}
	var guard struct {
		PID     int      `json:"pid"`
		Running bool     `json:"running"`
		Command []string `json:"command"`
	}
	if json.Unmarshal(instances["guard"], &guard) != nil || !guard.Running || guard.PID <= 1 || len(guard.Command) != 2 || guard.Command[0] != migration.Recovery104+"/profile" || guard.Command[1] != "migrate104-recovery-watch" {
		return 0
	}
	return guard.PID
}

func migrationStartAllowed104(boot bool) bool {
	if os.Geteuid() != 0 || migration.CheckWatch104() != nil {
		return false
	}
	state, err := migration.WatchState104()
	if err == nil && state == "confirmed" {
		return true
	}
	if boot || err != nil || state != "pending" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"wb-migrate104"}`)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	raw, err := cmd.Output()
	if err != nil || !guardMatches104(raw, migration.Recovery104+"/profile") {
		return false
	}
	state, err = migration.WatchState104()
	return err == nil && state == "pending"
}

func guardMatches104(raw []byte, expected string) bool {
	pid := watchPID104(raw)
	if pid <= 1 {
		return false
	}
	exe, e := os.Stat("/proc/" + strconv.Itoa(pid) + "/exe")
	prog, se := os.Stat(expected)
	return e == nil && se == nil && os.SameFile(exe, prog)
}

func startWatch104() error {
	if migration.CheckWatch104() != nil {
		return errSetupConflict
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	run := func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		return cmd.Output()
	}
	if _, err := run("/etc/init.d/"+migration.WatchService104, "start"); err != nil {
		return errSetupConflict
	}
	prev := 0
	for i := 0; i < 20 && ctx.Err() == nil; i++ {
		raw, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"wb-migrate104"}`)
		pid := watchPID104(raw)
		if err == nil && guardMatches104(raw, "/proc/self/exe") {
			if prev == pid {
				return nil
			}
			prev = pid
		} else {
			prev = 0
		}
		time.Sleep(150 * time.Millisecond)
	}
	return errSetupConflict
}
