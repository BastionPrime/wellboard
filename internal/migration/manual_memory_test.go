package migration

import (
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/sys/unix"
)

const routerMeminfo = `MemTotal:        4024252 kB
MemFree:          115500 kB
MemAvailable:     840144 kB
Cached:           424768 kB
Inactive(file):   561868 kB
Dirty:                20 kB
Writeback:             0 kB
Shmem:              3124 kB
`

func TestManualCacheFits(t *testing.T) {
	const total, free = 4024252 * 1024, 115500 * 1024
	const need = 126128240 + 74*4096 + (96 << 20)
	const bound = free + (561868-20)*512
	if !manualCacheFits(routerMeminfo, total, free, need) || !manualCacheFits(routerMeminfo, total, free, bound) {
		t.Fatal("rejected a clean inactive file cache within both limits")
	}
	if manualCacheFits(routerMeminfo, total, free, bound+1) || manualCacheFits(routerMeminfo, total, free-1, bound) {
		t.Fatal("counted more than half of clean inactive files or used the larger free sample")
	}
	if !manualCacheFits(routerMeminfo, total, 64<<20, need) || manualCacheFits(routerMeminfo, total, (64<<20)-1, need) {
		t.Fatal("immediate reserve boundary in sysinfo")
	}
	if !manualCacheFits(strings.Replace(routerMeminfo, "115500", "65536", 1), total, free, need) {
		t.Fatal("rejected the exact immediate reserve in meminfo")
	}
	for _, tc := range []struct{ name, field, value string }{
		{"missing", "MemAvailable:", "SwapFree:"},
		{"duplicate", "Cached:", "MemFree:"},
		{"wrong unit", "840144 kB", "840144 MB"},
		{"missing unit", "840144 kB", "840144"},
		{"overflow", "840144", "18014398509481984"},
		{"negative", "840144", "-1"},
		{"wrong total", "4024252", "4024251"},
		{"larger than total", "840144", "4024253"},
		{"inconsistent inactive", "561868", "4024252"},
		{"insufficient estimate", "840144", "221772"},
		{"no file credit", "561868", "20"},
		{"dirty", "20 kB", "550000 kB"},
		{"writeback", "Writeback:             0", "Writeback:        550000"},
		{"dirty underflow", "20 kB", "561869 kB"},
		{"writeback underflow", "Writeback:             0", "Writeback:        561849"},
		{"no immediate reserve", "115500", "65535"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(routerMeminfo, tc.field, tc.value, 1)
			if raw == routerMeminfo || manualCacheFits(raw, total, free, need) {
				t.Fatal("accepted unsafe memory report")
			}
		})
	}
	if !manualCacheFits(strings.Replace(routerMeminfo, "840144", "221773", 1), total, free, need) {
		t.Fatal("rejected first adequate KiB")
	}
}

func manualMemoryFixture() fstest.MapFS {
	return fstest.MapFS{
		"proc/1/cgroup":                                             {Data: []byte("0::/\n")},
		"proc/self/cgroup":                                          {Data: []byte("0::/services/console/session\n")},
		"proc/meminfo":                                              {Data: []byte(routerMeminfo)},
		"sys/fs/cgroup/cgroup.controllers":                          {Data: []byte("cpu memory pids\n")},
		"sys/fs/cgroup/services/cgroup.controllers":                 {Data: []byte("memory\n")},
		"sys/fs/cgroup/services/memory.high":                        {Data: []byte("max\n")},
		"sys/fs/cgroup/services/memory.max":                         {Data: []byte("max\n")},
		"sys/fs/cgroup/services/console/cgroup.controllers":         {Data: []byte("\n")},
		"sys/fs/cgroup/services/console/session/cgroup.controllers": {Data: []byte("\n")},
	}
}

func TestManualMemoryLimits(t *testing.T) {
	const parent = "sys/fs/cgroup/services/"
	const leaf = parent + "console/session/"
	fits := func(files fstest.MapFS) bool {
		return manualRouterCacheFits(files, 4024252*1024, 115500*1024, 227094640)
	}
	files := manualMemoryFixture()
	if !fits(files) {
		t.Fatal("unlimited parent with no delegated memory controller")
	}
	files["proc/self/cgroup"].Data = []byte("0::/\n")
	if !fits(files) {
		t.Fatal("unlimited root")
	}
	for _, tc := range []struct{ name, path, value string }{
		{"no metrics", "proc/meminfo", ""},
		{"no init", "proc/1/cgroup", ""},
		{"nested init", "proc/1/cgroup", "0::/guest\n"},
		{"legacy", "proc/self/cgroup", "1:memory:/\n"},
		{"mixed hierarchy", "proc/self/cgroup", "0::/\n1:memory:/\n"},
		{"dot dot", "proc/self/cgroup", "0::/services/..\n"},
		{"absolute", "proc/self/cgroup", "0:://services\n"},
		{"unknown group", "proc/self/cgroup", "0::/absent\n"},
		{"no root controller", "sys/fs/cgroup/cgroup.controllers", "cpu\n"},
		{"hidden parent", "sys/fs/cgroup/memory.max", "max\n"},
		{"limited parent", parent + "memory.max", "104857600\n"},
		{"throttle", parent + "memory.high", "104857600\n"},
		{"missing limit", parent + "memory.max", ""},
		{"malformed", parent + "memory.high", "max 1\n"},
		{"missing leaf", leaf + "cgroup.controllers", ""},
		{"unexpected limit", leaf + "memory.max", "0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := manualMemoryFixture()
			if tc.value == "" {
				delete(files, tc.path)
			} else {
				files[tc.path] = &fstest.MapFile{Data: []byte(tc.value)}
			}
			if fits(files) {
				t.Fatal("unverified memory headroom")
			}
		})
	}
}

func TestManualMemoryFits(t *testing.T) {
	fs := unix.Statfs_t{Type: unix.TMPFS_MAGIC}
	mem := unix.Sysinfo_t{Unit: 4096, Totalram: 1048576, Freeram: 65536}
	const need = 256 << 20
	if !manualMemoryFits("/tmp", true, fs, mem, need) || manualMemoryFits("/tmp", true, fs, mem, need+1) {
		t.Fatal("archive free RAM boundary")
	}
	if manualMemoryFits("/elsewhere", false, fs, mem, need+1) {
		t.Fatal("credited cache outside scratch space")
	}
	mem.Unit = 0
	if manualMemoryFits("/tmp", false, fs, mem, need) {
		t.Fatal("unknown sysinfo unit")
	}
	mem.Unit = 4096
	mem.Freeram = mem.Totalram + 1
	if manualMemoryFits("/tmp", false, fs, mem, need) {
		t.Fatal("inconsistent sysinfo")
	}
}
