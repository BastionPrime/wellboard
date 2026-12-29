package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const legacyManagerLog = "wellboard/wellboard.log"

var shutdownLine = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} wellboard [A-Za-z0-9][A-Za-z0-9._+-]{0,63} shutting down\n$`)

// The legacy Manager appends one line on SIGTERM, after its last live snapshot.
func manualShutdownAppend(etc string, saved, live manualTreeEntry) bool {
	return captureShutdownLine(etc, saved, live, nil)
}

func validShutdownLine(line string) bool {
	if len(line) > 128 || !shutdownLine.MatchString(line) {
		return false
	}
	_, err := time.Parse("2006/01/02 15:04:05", line[:19])
	return err == nil
}

func captureShutdownLine(etc string, saved, live manualTreeEntry, capture *manualShutdown) bool {
	if saved.Mode != live.Mode || (live.Mode != 0600 && live.Mode != 0644) ||
		saved.Size <= 0 || live.Size > manualTreeBytes || live.Size <= saved.Size || live.Size-saved.Size > 128 {
		return false
	}
	root, err := keepBootOpen(etc, false)
	if err != nil {
		return false
	}
	defer root.Close()
	parent := filepath.Join(etc, "wellboard")
	if !privateDir(parent) {
		return false
	}
	pins := refreshPins{}
	path := filepath.Join(etc, legacyManagerLog)
	if pins.add(parent) != nil || pins.add(path) != nil {
		return false
	}
	fd, err := unix.Openat2(int(root.Fd()), legacyManagerLog, &unix.OpenHow{
		Flags:   unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC,
		Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH,
	})
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(fd), path)
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode() != live.Mode || st.Size() != live.Size {
		return false
	}
	s := st.Sys().(*syscall.Stat_t)
	if s.Nlink != 1 || s.Uid != uint32(os.Geteuid()) || s.Gid != uint32(os.Getegid()) ||
		pins[path] != (manualUCIStamp{uint64(s.Dev), uint64(s.Ino), s.Ctim}) {
		return false
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, saved.Size); err != nil || hex.EncodeToString(h.Sum(nil)) != saved.Digest {
		return false
	}
	var last [1]byte
	if _, err := f.ReadAt(last[:], saved.Size-1); err != nil || last[0] != '\n' {
		return false
	}
	line, err := io.ReadAll(io.LimitReader(f, live.Size-saved.Size+1))
	defer clear(line)
	if err != nil || int64(len(line)) != live.Size-saved.Size || !validShutdownLine(string(line)) {
		return false
	}
	h.Write(line)
	if hex.EncodeToString(h.Sum(nil)) != live.Digest || !pins.valid() || !keepBootSameDir(root, false) {
		return false
	}
	if capture != nil {
		capture.Before, capture.After, capture.Line = saved, live, string(line)
	}
	return true
}
