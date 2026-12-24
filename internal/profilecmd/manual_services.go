package profilecmd

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// A manually started manager can appear as profile rather than wellboard in pidof.
func manualExecutablesIdle(proc string) error {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return errSetupConflict
	}
	for _, entry := range entries {
		pid, e := strconv.ParseUint(entry.Name(), 10, 32)
		if e != nil || pid == 0 {
			continue
		}
		if !entry.IsDir() {
			return errSetupConflict
		}
		exe, e := os.Readlink(filepath.Join(proc, entry.Name(), "exe"))
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return errSetupConflict
		}
		switch strings.TrimSuffix(exe, " (deleted)") {
		case "/usr/bin/wellboard", "/usr/bin/wellboard-core", "/usr/bin/mihomo", "/usr/bin/nikki-mihomo", "/usr/libexec/wellboard/profile":
			return errSetupConflict
		}
	}
	return nil
}

func trialShellsOnly(raw []byte, busybox func(string) bool) bool {
	pids := strings.Fields(string(raw))
	if len(pids) == 0 || busybox == nil {
		return false
	}
	for _, pid := range pids {
		n, err := strconv.ParseUint(pid, 10, 31)
		if err != nil || n < 2 || strconv.FormatUint(n, 10) != pid || !busybox(pid) {
			return false
		}
	}
	return true
}

func manualProcessesStopped() error { return manualProcessesStoppedUnderLock(false) }

func manualProcessesStoppedUnderLock(underTrialLock bool) error {
	if os.Geteuid() != 0 {
		return errSetupConflict
	}
	if _, err := os.Readlink("/proc/1/exe"); err != nil {
		return errSetupConflict
	}
	if err := stoppedUCIWithTrial104(underTrialLock); err != nil {
		return err
	}
	if err := cleanUCI104(); err != nil {
		return err
	}
	if err := manualExecutablesIdle("/proc"); err != nil {
		return err
	}
	return nil
}

func manualServicesStopped() error {
	if err := manualProcessesStopped(); err != nil {
		return err
	}
	return checkFirewallSystem104(manualFirewallIdle)
}
