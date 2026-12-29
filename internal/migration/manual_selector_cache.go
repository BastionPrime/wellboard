package migration

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	bolt "github.com/metacubex/bbolt"
	"golang.org/x/sys/unix"
)

const (
	manualSelectorCacheName = "cache.db"
	manualSelectorCacheMax  = 16 << 20
	manualSelectorCacheWait = 100 * time.Millisecond
	manualSelectorResolve   = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_XDEV
)

func readManualSelectorCache(root string, names []string) (map[string]string, error) {
	return inspectSelectorCopy(root, names, nil)
}

func inspectSelectorCopy(root string, names []string, inspect func(*bolt.Tx) error) (map[string]string, error) {
	if filepath.Clean(root) != root || filepath.Base(root) != "restored" || strings.HasPrefix(root, "/etc/") || !privateDir(root) {
		return nil, ErrNikkiRules104
	}
	const dirFlags = unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	rootFD, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{Flags: dirFlags, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, ErrNikkiRules104
	}
	defer unix.Close(rootFD)
	rootOK := func() bool {
		return privateDir(root) && manualSelectorDirMatches(rootFD, unix.AT_FDCWD, root, true)
	}
	result := make(map[string]string)
	parent := rootFD
	path := root
	checks := []func() bool{rootOK}
	dirsOK := func() bool {
		for _, check := range checks {
			if !check() {
				return false
			}
		}
		return true
	}
	if !rootOK() {
		return nil, ErrNikkiRules104
	}
	for _, name := range []string{"nikki", "run"} {
		fd, err := unix.Openat2(parent, name, &unix.OpenHow{Flags: dirFlags, Resolve: manualSelectorResolve})
		if err != nil {
			if err == unix.ENOENT && dirsOK() && manualSelectorAbsent(parent, name) {
				return result, nil
			}
			return nil, ErrNikkiRules104
		}
		defer unix.Close(fd)
		dirPath, parentFD := filepath.Join(path, name), parent
		check := func() bool {
			return bootDir104(dirPath) && manualSelectorDirMatches(fd, parentFD, name, false)
		}
		if !check() {
			return nil, ErrNikkiRules104
		}
		checks = append(checks, check)
		parent, path = fd, dirPath
	}

	// O_PATH allows inspection without opening a device, FIFO or socket for I/O.
	fd, err := unix.Openat2(parent, manualSelectorCacheName, &unix.OpenHow{
		Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: manualSelectorResolve,
	})
	if err != nil {
		if err == unix.ENOENT && dirsOK() && manualSelectorAbsent(parent, manualSelectorCacheName) {
			return result, nil
		}
		return nil, ErrNikkiRules104
	}
	defer unix.Close(fd)
	var initial unix.Stat_t
	if unix.Fstat(fd, &initial) != nil || initial.Mode&unix.S_IFMT != unix.S_IFREG || initial.Nlink != 1 ||
		initial.Uid != 0 || initial.Mode&0022 != 0 || initial.Size <= 0 || initial.Size > manualSelectorCacheMax {
		return nil, ErrNikkiRules104
	}
	unchanged := func() bool {
		var current unix.Stat_t
		return dirsOK() && unix.Fstatat(parent, manualSelectorCacheName, &current, unix.AT_SYMLINK_NOFOLLOW) == nil &&
			manualSelectorSameFile(initial, current)
	}
	if !unchanged() {
		return nil, ErrNikkiRules104
	}
	return readSelectorSnapshot(fd, initial, unchanged, names, inspect)
}

func manualSelectorAbsent(parent int, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(parent, name, &st, unix.AT_SYMLINK_NOFOLLOW) == unix.ENOENT
}

func manualSelectorDirMatches(fd, parent int, name string, private bool) bool {
	var held, entry unix.Stat_t
	return unix.Fstat(fd, &held) == nil && held.Mode&unix.S_IFMT == unix.S_IFDIR &&
		held.Uid == uint32(os.Geteuid()) && held.Mode&0022 == 0 && (!private || held.Mode&0777 == 0700) &&
		unix.Fstatat(parent, name, &entry, unix.AT_SYMLINK_NOFOLLOW) == nil && held.Dev == entry.Dev &&
		held.Ino == entry.Ino && held.Mode == entry.Mode && held.Uid == entry.Uid
}

func manualSelectorSameFile(a, b unix.Stat_t) bool {
	return a.Dev == b.Dev && a.Ino == b.Ino && a.Mode == b.Mode && a.Nlink == b.Nlink &&
		a.Uid == b.Uid && a.Size == b.Size && a.Mtim == b.Mtim && a.Ctim == b.Ctim
}

func readManualSelectorBolt(fd int, initial unix.Stat_t, unchanged func() bool, names []string) (map[string]string, error) {
	return readSelectorSnapshot(fd, initial, unchanged, names, nil)
}

func readSelectorSnapshot(fd int, initial unix.Stat_t, unchanged func() bool, names []string, inspect func(*bolt.Tx) error) (result map[string]string, err error) {
	// bbolt maps the file; concurrent truncation can fault even on a read-only fd.
	previous := debug.SetPanicOnFault(true)
	defer debug.SetPanicOnFault(previous)
	var openedFile *os.File
	defer func() {
		if recover() != nil {
			if openedFile != nil {
				openedFile.Close()
			}
			result, err = nil, ErrNikkiRules104
		}
	}()

	path := "/proc/self/fd/" + strconv.Itoa(fd)
	db, openErr := bolt.Open(path, 0, &bolt.Options{
		ReadOnly: true,
		Timeout:  manualSelectorCacheWait,
		OpenFile: func(_ string, _ int, _ os.FileMode) (*os.File, error) {
			f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK|unix.O_NOATIME, 0)
			if err != nil {
				return nil, ErrNikkiRules104
			}
			var opened unix.Stat_t
			if unix.Fstat(int(f.Fd()), &opened) != nil || !manualSelectorSameFile(initial, opened) {
				f.Close()
				return nil, ErrNikkiRules104
			}
			openedFile = f
			return f, nil
		},
	})
	if openErr != nil {
		return nil, ErrNikkiRules104
	}
	defer func() {
		if db.Close() != nil {
			result, err = nil, ErrNikkiRules104
		}
	}()
	choices := make(map[string]string)
	if !unchanged() || db.View(func(tx *bolt.Tx) error {
		if inspect != nil {
			return inspect(tx)
		}
		bucketName := []byte("selected")
		selected := tx.Bucket(bucketName)
		if selected == nil {
			key, _ := tx.Cursor().Seek(bucketName)
			if bytes.Equal(key, bucketName) {
				return ErrNikkiRules104
			}
			return nil
		}
		for _, name := range names {
			key := []byte(name)
			if value := selected.Get(key); value != nil {
				if len(value) == 0 {
					return ErrNikkiRules104
				}
				choices[name] = string(value)
			} else if selected.Bucket(key) != nil {
				return ErrNikkiRules104
			}
		}
		return nil
	}) != nil || !unchanged() {
		return nil, ErrNikkiRules104
	}
	return choices, nil
}
