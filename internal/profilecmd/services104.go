package profilecmd

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
)

func instancePID104(name string, raw []byte) (int, error) {
	if idleService104(name, raw) {
		return 0, nil
	}
	var services map[string]map[string]json.RawMessage
	if !model.ProcdJSON(raw, &services) || len(services) != 1 {
		return 0, errSetupConflict
	}
	var instances map[string]json.RawMessage
	if json.Unmarshal(services[name]["instances"], &instances) != nil || len(instances) != 1 {
		return 0, errSetupConflict
	}
	var instance struct {
		Running bool     `json:"running"`
		PID     int      `json:"pid"`
		Command []string `json:"command"`
	}
	if json.Unmarshal(instances[name], &instance) != nil || !instance.Running || instance.PID <= 1 {
		return 0, errSetupConflict
	}
	cmd := instance.Command
	switch name {
	case "wellboard":
		if len(cmd) == 0 || cmd[0] != "/usr/bin/wellboard" {
			return 0, errSetupConflict
		}
	case "nikki":
		if len(cmd) != 3 || cmd[0] != "/bin/sh" || cmd[1] != "-c" || !strings.HasPrefix(cmd[2], "/usr/bin/mihomo -d ") {
			return 0, errSetupConflict
		}
	default:
		return 0, errSetupConflict
	}
	return instance.PID, nil
}

func serviceMatches104(name string, pid int, processes string, parent func(int) int) (int, error) {
	fields := strings.Fields(processes)
	if pid == 0 && len(fields) == 0 {
		return 0, nil
	}
	if pid <= 1 || len(fields) != 1 {
		return 0, errSetupConflict
	}
	actual, err := strconv.Atoi(fields[0])
	if err != nil || actual <= 1 {
		return 0, errSetupConflict
	}
	if actual != pid && (name != "nikki" || parent(actual) != pid) {
		return 0, errSetupConflict
	}
	return actual, nil
}

func parentPID104(pid int) int {
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
	if err != nil {
		return -1
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "PPid:"); ok {
			ppid, err := strconv.Atoi(strings.TrimSpace(value))
			if err == nil {
				return ppid
			}
		}
	}
	return -1
}

func runningServices104() (migration.ServicePIDs104, error) {
	return runningServicesContext104(context.Background())
}

func runningServicesContext104(parent context.Context) (migration.ServicePIDs104, error) {
	if err := parent.Err(); err != nil {
		return migration.ServicePIDs104{}, err
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	run := func(path string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, path, args...)
		cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
		return cmd.Output()
	}
	var result migration.ServicePIDs104
	for _, name := range []string{"wellboard-core", "wellboard", "nikki"} {
		raw, err := run("/bin/ubus", "-t", "2", "call", "service", "list", `{"name":"`+name+`"}`)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err != nil {
			return result, errSetupConflict
		}
		pid, err := instancePID104(name, raw)
		if err != nil {
			return result, err
		}
		names := []string{name}
		if name == "nikki" {
			names = []string{"mihomo", "nikki-mihomo"}
		}
		out, err := run("/bin/pidof", names...)
		if ctx.Err() != nil {
			return result, ctx.Err()
		}
		if err != nil {
			exit, ok := err.(*exec.ExitError)
			if !ok || exit.ExitCode() != 1 || len(out) != 0 {
				return result, errSetupConflict
			}
		} else if len(strings.Fields(string(out))) == 0 {
			return result, errSetupConflict
		}
		actual, err := serviceMatches104(name, pid, string(out), parentPID104)
		if err != nil {
			return result, err
		}
		switch name {
		case "wellboard":
			result.WellBoard = actual
		case "nikki":
			result.Nikki = actual
			result.NikkiSupervisor = pid
			if actual != 0 {
				result.NikkiPolicy, err = inspectNikki104(run, &result.NikkiLAN)
				if ctx.Err() != nil {
					return result, ctx.Err()
				}
				if err != nil {
					return result, err
				}
			}
		}
	}
	return result, ctx.Err()
}
