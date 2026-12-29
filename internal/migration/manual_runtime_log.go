package migration

import (
	"bytes"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

func stopRuntimeFile(etc, name string, entry manualTreeEntry, limit int64) ([]byte, error) {
	if entry.Size <= 0 || entry.Size > limit || entry.Mode != 0600 && entry.Mode != 0644 || !filepath.IsLocal(name) || filepath.Clean(name) != name {
		return nil, ErrSnapshot
	}
	root, err := keepBootOpen(etc, false)
	if err != nil {
		return nil, ErrSnapshot
	}
	defer root.Close()
	path := filepath.Join(etc, name)
	pins := refreshPins{}
	if pins.add(path) != nil {
		return nil, ErrSnapshot
	}
	fd, err := unix.Openat2(int(root.Fd()), name, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_CLOEXEC | unix.O_NOFOLLOW | unix.O_NONBLOCK,
		Resolve: manualSelectorResolve,
	})
	if err != nil {
		return nil, ErrSnapshot
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Mode() != entry.Mode || info.Size() != entry.Size {
		return nil, ErrManualTreeChanged
	}
	st := info.Sys().(*syscall.Stat_t)
	if st.Uid != uint32(os.Geteuid()) || st.Gid != uint32(os.Getegid()) || st.Nlink != 1 ||
		pins[path] != (manualUCIStamp{uint64(st.Dev), uint64(st.Ino), st.Ctim}) {
		return nil, ErrManualTreeChanged
	}
	raw := make([]byte, st.Size)
	if _, err := f.ReadAt(raw, 0); err != nil || store.Digest(raw) != entry.Digest || !pins.valid() || !keepBootSameDir(root, false) {
		clear(raw)
		return nil, ErrManualTreeChanged
	}
	return raw, nil
}

func managerOwnsLog(pid int, etc string) bool {
	if pid <= 1 {
		return false
	}
	base := "/proc/" + strconv.Itoa(pid)
	log, err := os.Lstat(filepath.Join(etc, legacyManagerLog))
	if err != nil || !log.Mode().IsRegular() {
		return false
	}
	bin, err := os.Stat("/usr/bin/wellboard")
	exe, other := os.Stat(base + "/exe")
	if err != nil || other != nil || !os.SameFile(bin, exe) {
		return false
	}
	fds, err := os.ReadDir(base + "/fd")
	if err != nil {
		return false
	}
	for _, fd := range fds {
		if open, err := os.Stat(filepath.Join(base, "fd", fd.Name())); err == nil && os.SameFile(open, log) {
			return true
		}
	}
	return false
}

func restartBody(line []byte) (time.Time, []byte, bool) {
	if len(line) < 21 || len(line) > 8192 || line[19] != ' ' || bytes.IndexAny(line, "\x00\r\n") >= 0 {
		return time.Time{}, nil, false
	}
	stamp, err := time.Parse("2006/01/02 15:04:05", string(line[:19]))
	return stamp, line[20:], err == nil
}

func (r *ManualStopEvidence) inspectRestartLog(raw []byte, saved manualTreeEntry) {
	if saved.Size <= 0 || int64(len(raw)) <= saved.Size || int64(len(raw))-saved.Size > 16<<10 || raw[saved.Size-1] != '\n' || store.Digest(raw[:saved.Size]) != saved.Digest {
		return
	}
	r.LogPrefix = true
	added := raw[saved.Size:]
	if added[len(added)-1] != '\n' {
		return
	}
	lines := bytes.Split(added[:len(added)-1], []byte{'\n'})
	r.LogRecords = len(lines)
	if len(lines) < 2 || len(lines) > 5 || !shutdownLine.Match(added[:len(lines[0])+1]) {
		return
	}
	last, stop, ok := restartBody(lines[0])
	if !ok {
		return
	}
	r.LogShutdown = true
	version := strings.TrimSuffix(string(stop), " shutting down")
	history := raw[:saved.Size-1]
	previous := make([][]byte, len(lines)-1)
	for i := len(previous) - 1; i >= 0; i-- {
		cut := bytes.LastIndexByte(history, '\n')
		if cut < 0 && i != 0 {
			return
		}
		previous[i] = history[cut+1:]
		if cut >= 0 {
			history = history[:cut]
		}
	}
	matched := true
	local := false
	var order string
	for i, line := range lines[1:] {
		now, body, valid := restartBody(line)
		if !valid || now.Before(last) {
			return
		}
		last = now
		_, old, valid := restartBody(previous[i])
		matched = matched && valid && bytes.Equal(body, old)
		switch {
		case bytes.HasPrefix(body, []byte(`nikki: current profile "`)) && bytes.HasSuffix(body, []byte(`" recorded as rollback target`)):
			r.LogProfile = true
			order += "p"
		case bytes.Equal(body, []byte(`auth: enabled, ubus login as "root" via http://127.0.0.1/ubus`)):
			r.LogAuth = true
			order += "a"
		case bytes.Equal(body, []byte("auth: DISABLED (dev mode or --no-auth) — do not expose this port")):
			r.LogAuthDisabled = true
			order += "d"
		case bytes.HasPrefix(body, []byte(version+" listening on ")) && bytes.HasSuffix(body, []byte(" (state=/etc/wellboard templates=/usr/share/wellboard/templates)")):
			r.LogListen = true
			endpoint := strings.TrimSuffix(strings.TrimPrefix(string(body), version+" listening on "), " (state=/etc/wellboard templates=/usr/share/wellboard/templates)")
			endpoint, r.LogDevMode = strings.CutSuffix(endpoint, " (dev mode)")
			local = endpoint == legacyManagerLocal
			host, port, err := net.SplitHostPort(endpoint)
			if err == nil {
				ip, parseErr := netip.ParseAddr(host)
				r.LogNumeric = parseErr == nil
				r.LogLocalIP = ip.IsLoopback()
				r.LogLocalName = host == "localhost"
				r.LogDefaultPort = port == "8090"
				r.LogWildcard = host == "" || ip.IsUnspecified()
			}
			order += "l"
		case bytes.HasPrefix(body, []byte("monitoring: mihomo API ")) && bytes.HasSuffix(body, []byte(" (proxied at /api/mihomo/*), metacubexd at /ui/metacubexd/")):
			r.LogMonitor = true
			order += "m"
		default:
			r.LogUnknown++
			order += "?"
			switch {
			case bytes.HasPrefix(body, []byte("auth:")):
				r.LogAuthOther = true
			case bytes.HasPrefix(body, []byte("wellboard ")):
				r.LogManagerOther = true
			case bytes.HasPrefix(body, []byte("monitoring:")):
				r.LogMonitorOther = true
			case bytes.HasPrefix(body, []byte("warning:")):
				r.LogWarning = true
			case bytes.HasPrefix(body, []byte("nikki:")):
				r.LogNikkiOther = true
			}
		}
	}
	r.LogReplay = matched
	switch order {
	case "al", "alm", "pal", "palm":
		r.LogSequence = matched
	case "dlm":
		r.LogLocalOrder = true
		r.LocalLogReplay = matched && local
	}
}
