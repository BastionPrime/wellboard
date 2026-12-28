package migration

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

const manualRAMReserve = 64 << 20

func manualMemoryFits(dir string, archive bool, dest unix.Statfs_t, mem unix.Sysinfo_t, need uint64) bool {
	unit := uint64(mem.Unit)
	if unit == 0 || uint64(mem.Totalram) > ^uint64(0)/unit || mem.Freeram > mem.Totalram {
		return false
	}
	free := uint64(mem.Freeram) * unit
	if free >= need {
		return true
	}
	// Only the router's temporary verification tree can borrow from file cache.
	if archive || dest.Type != unix.TMPFS_MAGIC || (dir != "/tmp" && (!strings.HasPrefix(dir, "/tmp/") || !privateDir(dir))) {
		return false
	}
	var tmp, proc, groups unix.Statfs_t
	if unix.Statfs("/tmp", &tmp) != nil || tmp.Type != unix.TMPFS_MAGIC || tmp.Fsid != dest.Fsid ||
		unix.Statfs("/proc/meminfo", &proc) != nil || proc.Type != unix.PROC_SUPER_MAGIC ||
		unix.Statfs("/sys/fs/cgroup", &groups) != nil || groups.Type != unix.CGROUP2_SUPER_MAGIC {
		return false
	}
	init, err := os.Readlink("/proc/1/exe")
	if err != nil || init != "/sbin/procd" {
		return false
	}
	return manualRouterCacheFits(os.DirFS("/"), uint64(mem.Totalram)*unit, free, need)
}

func manualRouterCacheFits(root fs.FS, total, free, need uint64) bool {
	if !unlimitedManualMemory(root) {
		return false
	}
	raw, err := fs.ReadFile(root, "proc/meminfo")
	return err == nil && manualCacheFits(string(raw), total, free, need)
}

// MemAvailable already includes reclaimable pages. Never add cache to that estimate.
func manualCacheFits(raw string, total, free, need uint64) bool {
	values := make(map[string]uint64)
	for _, line := range strings.Split(raw, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		key := fields[0]
		switch key {
		case "MemTotal:", "MemFree:", "MemAvailable:", "Inactive(file):", "Dirty:", "Writeback:":
		default:
			continue
		}
		if _, seen := values[key]; seen || len(fields) != 3 || fields[2] != "kB" {
			return false
		}
		kib, err := strconv.ParseUint(fields[1], 10, 54)
		if err != nil || kib*1024 > total {
			return false
		}
		values[key] = kib * 1024
	}
	if len(values) != 6 || values["MemTotal:"] != total || values["MemAvailable:"] < need {
		return false
	}
	inactive, dirty, writing := values["Inactive(file):"], values["Dirty:"], values["Writeback:"]
	if inactive > total-values["MemFree:"] || dirty > inactive || writing > inactive-dirty {
		return false
	}
	immediate := min(free, values["MemFree:"])
	return immediate >= manualRAMReserve && immediate+(inactive-dirty-writing)/2 >= need
}

// Host-wide memory figures do not describe the headroom of a limited cgroup.
func unlimitedManualMemory(root fs.FS) bool {
	init, err := fs.ReadFile(root, "proc/1/cgroup")
	if err != nil || string(init) != "0::/\n" {
		return false
	}
	raw, err := fs.ReadFile(root, "proc/self/cgroup")
	if err != nil {
		return false
	}
	group, ok := strings.CutPrefix(string(raw), "0::/")
	group, end := strings.CutSuffix(group, "\n")
	if !ok || !end || strings.ContainsAny(group, "\r\n:") || (group != "" && (!fs.ValidPath(group) || group == ".")) {
		return false
	}
	const base = "sys/fs/cgroup"
	for dir := filepath.Join(base, group); ; dir = filepath.Dir(dir) {
		controllers, err := fs.ReadFile(root, dir+"/cgroup.controllers")
		if err != nil {
			return false
		}
		memory := slices.Contains(strings.Fields(string(controllers)), "memory")
		for _, name := range []string{"memory.max", "memory.high"} {
			limit, err := fs.ReadFile(root, dir+"/"+name)
			if dir == base || !memory {
				if !errors.Is(err, fs.ErrNotExist) {
					return false
				}
			} else if err != nil || string(limit) != "max\n" {
				return false
			}
		}
		if dir == base {
			return memory
		}
	}
}
