package migration

import (
	"bufio"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

const legacyManagerLocal = "127.0.0.1:8090"

type managerListener struct {
	pid         int
	proc, image os.FileInfo
	inode       string
}

func managerTable(r io.Reader, ipv6 bool, sockets map[string]bool, listener *string) bool {
	scan := bufio.NewScanner(r)
	if !scan.Scan() {
		return false
	}
	header := strings.Fields(scan.Text())
	if len(header) < 12 || header[0] != "sl" || header[1] != "local_address" || header[3] != "st" || header[9] != "uid" || header[11] != "inode" {
		return false
	}
	want := netip.MustParseAddrPort(legacyManagerLocal)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) < 10 || len(fields[3]) != 2 {
			return false
		}
		state, err := strconv.ParseUint(fields[3], 16, 8)
		if err != nil {
			return false
		}
		if state != 10 {
			continue
		}
		addr, ok := procSelectorAddr(fields[1])
		if !ok || (len(fields[1]) == 37) != ipv6 || addr.Port() == 0 {
			return false
		}
		if !sockets[fields[9]] && addr.Port() != want.Port() {
			continue
		}
		if ipv6 || addr != want || *listener != "" || fields[7] != "0" || !sockets[fields[9]] || fields[9] == "0" {
			return false
		}
		*listener = fields[9]
	}
	return scan.Err() == nil
}

func managerLocalSocket(pid int) string {
	base := "/proc/" + strconv.Itoa(pid)
	dir := filepath.Join(base, "fd")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 || len(entries) > 65536 {
		return ""
	}
	sockets := map[string]bool{}
	for _, fd := range entries {
		target, err := os.Readlink(filepath.Join(dir, fd.Name()))
		if err != nil {
			return ""
		}
		if raw, ok := strings.CutPrefix(target, "socket:["); ok {
			inode, ok := strings.CutSuffix(raw, "]")
			n, err := strconv.ParseUint(inode, 10, 64)
			if !ok || err != nil || n == 0 || strconv.FormatUint(n, 10) != inode {
				return ""
			}
			sockets[inode] = true
		}
	}
	var listener string
	for _, table := range []string{"tcp", "tcp6"} {
		f, err := os.Open(filepath.Join("/proc/self/net", table))
		if err != nil {
			return ""
		}
		ok := managerTable(f, table == "tcp6", sockets, &listener)
		if f.Close() != nil || !ok {
			return ""
		}
	}
	if !ownsSelectorSocket(pid, listener) {
		return ""
	}
	return listener
}

func pinLocalManager(pid int) *managerListener {
	if pid <= 1 || os.Geteuid() != 0 {
		return nil
	}
	base := "/proc/" + strconv.Itoa(pid)
	proc, err := os.Stat(base)
	if err != nil || !proc.IsDir() || proc.Sys().(*syscall.Stat_t).Uid != 0 {
		return nil
	}
	image, err := os.Lstat("/usr/bin/wellboard")
	if err != nil || !image.Mode().IsRegular() || image.Sys().(*syscall.Stat_t).Uid != 0 || image.Mode().Perm()&0022 != 0 {
		return nil
	}
	p := &managerListener{pid: pid, proc: proc, image: image, inode: managerLocalSocket(pid)}
	if !p.valid() {
		return nil
	}
	return p
}

func (p *managerListener) valid() bool {
	if p == nil || p.inode == "" {
		return false
	}
	base := "/proc/" + strconv.Itoa(p.pid)
	for _, suffix := range []string{"/ns/net", "/ns/pid", "/ns/mnt", "/root"} {
		a, err := os.Stat(base + suffix)
		b, e := os.Stat("/proc/self" + suffix)
		if err != nil || e != nil || !os.SameFile(a, b) {
			return false
		}
	}
	if managerLocalSocket(p.pid) != p.inode || !managerOwnsLog(p.pid, "/etc") {
		return false
	}
	exe, err := os.Stat(base + "/exe")
	proc, e := os.Stat(base)
	return err == nil && e == nil && os.SameFile(p.image, exe) && os.SameFile(p.proc, proc)
}
