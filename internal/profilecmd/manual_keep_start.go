package profilecmd

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/wellboard/wellboard/internal/migration"
	"golang.org/x/sys/unix"
)

const (
	keepPendingName = migration.ManualStartupPending
	keepPendingSize = int64(4*sha256.Size + len("  original\n  expected\n"))
)

// The caller holds the existing locks from open through close, including its
// final guard before disarm. The locks serialize pathname checks and unlinks.
type manualKeepStart struct {
	ctx                                     context.Context
	readUCI                                 func(context.Context) ([sha256.Size]byte, error)
	syncPending                             func() error
	runtime, etc                            *os.File
	stage, wb                               *os.File
	committing, pending, original, expected keepStartFile
	expectedSHA                             [sha256.Size]byte
	disarmed, removed, closed               bool
}

type keepStartFile struct {
	file *os.File
	stat unix.Stat_t
}

func openManualKeepStart(ctx context.Context, token string) (*manualKeepStart, error) {
	return openManualKeepStartAt(ctx, token, trialRuntimeDir, "/etc", readKeepStartUCI)
}

func openManualKeepStartAt(ctx context.Context, token, root, etc string, readUCI func(context.Context) ([sha256.Size]byte, error)) (*manualKeepStart, error) {
	if ctx == nil || readUCI == nil || ctx.Err() != nil || acceptTrial(root, token) != nil {
		return nil, errSetupConflict
	}
	s := &manualKeepStart{ctx: ctx, readUCI: readUCI}
	if err := s.open(root, etc, token); err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *manualKeepStart) open(root, etc, token string) error {
	const dirFlags = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW
	var err error
	if s.runtime, err = os.OpenFile(root, dirFlags, 0); err != nil {
		return errSetupConflict
	}
	name, err := keepStartStage(s.runtime)
	if err != nil {
		return err
	}
	if s.stage = keepStartOpenAt(s.runtime, name, dirFlags); s.stage == nil {
		return errSetupConflict
	}
	var st unix.Stat_t
	if unix.Fstat(int(s.stage.Fd()), &st) != nil || st.Mode&07777 != 0700 || st.Uid != uint32(os.Geteuid()) {
		return errSetupConflict
	}
	if s.etc, err = os.OpenFile(etc, dirFlags, 0); err != nil {
		return errSetupConflict
	}
	if s.wb = keepStartOpenAt(s.etc, "wellboard", dirFlags); s.wb == nil {
		return errSetupConflict
	}
	s.syncPending = s.etc.Sync

	if !s.committing.open(s.stage, "committing", int64(len(token))) || !s.pending.open(s.etc, keepPendingName, keepPendingSize) ||
		!s.original.open(s.stage, "original", 10<<20) || !s.expected.open(s.stage, "expected", 10<<20) {
		return errSetupConflict
	}
	marker, err := s.committing.read()
	if err != nil || string(marker) != token {
		return errSetupConflict
	}
	originalSHA, err := s.original.digest()
	if err != nil {
		return err
	}
	if s.expectedSHA, err = s.expected.digest(); err != nil {
		return err
	}
	pending, err := s.pending.read()
	if err != nil || string(pending) != fmt.Sprintf("%x  original\n%x  expected\n", originalSHA, s.expectedSHA) {
		return errSetupConflict
	}
	return s.check()
}

func keepStartOpenAt(dir *os.File, name string, flags int) *os.File {
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil
	}
	return os.NewFile(uintptr(fd), name)
}

func keepStartStage(dir *os.File) (string, error) {
	// Use a fresh directory offset on every scan.
	scan := keepStartOpenAt(dir, ".", unix.O_RDONLY|unix.O_DIRECTORY)
	if scan == nil {
		return "", errSetupConflict
	}
	defer scan.Close()
	names, err := scan.Readdirnames(-1)
	if err != nil {
		return "", errSetupConflict
	}
	var stage string
	for _, name := range names {
		if ok, _ := filepath.Match("trial.??????", name); ok {
			if stage != "" || !trialStageName.MatchString(name) {
				return "", errSetupConflict
			}
			stage = name
		}
	}
	if stage == "" {
		return "", errSetupConflict
	}
	return stage, nil
}

func (f *keepStartFile) open(dir *os.File, name string, limit int64) bool {
	f.file = keepStartOpenAt(dir, name, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK)
	return f.file != nil && unix.Fstat(int(f.file.Fd()), &f.stat) == nil &&
		f.stat.Mode == unix.S_IFREG|0600 && f.stat.Uid == uint32(os.Geteuid()) && f.stat.Nlink == 1 &&
		f.stat.Size > 0 && f.stat.Size <= limit
}

func (f keepStartFile) read() ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(f.file, f.stat.Size+1))
	if err != nil || int64(len(raw)) != f.stat.Size {
		return nil, errSetupConflict
	}
	return raw, nil
}

func (f keepStartFile) digest() ([sha256.Size]byte, error) {
	var digest [sha256.Size]byte
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(f.file, f.stat.Size+1))
	if err != nil || n != f.stat.Size {
		return digest, errSetupConflict
	}
	copy(digest[:], hash.Sum(nil))
	return digest, nil
}

func (f keepStartFile) matches(dir *os.File) bool {
	var entry unix.Stat_t
	return unix.Fstatat(int(dir.Fd()), f.file.Name(), &entry, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		entry.Dev == f.stat.Dev && entry.Ino == f.stat.Ino && entry.Ctim == f.stat.Ctim && entry.Mtim == f.stat.Mtim &&
		entry.Mode == f.stat.Mode && entry.Uid == f.stat.Uid && entry.Nlink == f.stat.Nlink && entry.Size == f.stat.Size
}

func keepStartDirMatches(dir *os.File, parentFD int) bool {
	var held, entry unix.Stat_t
	return unix.Fstat(int(dir.Fd()), &held) == nil &&
		unix.Fstatat(parentFD, dir.Name(), &entry, unix.AT_SYMLINK_NOFOLLOW) == nil &&
		entry.Dev == held.Dev && entry.Ino == held.Ino && entry.Mode&unix.S_IFMT == unix.S_IFDIR
}

func keepStartAbsent(dir *os.File, name string) bool {
	var st unix.Stat_t
	return unix.Fstatat(int(dir.Fd()), name, &st, unix.AT_SYMLINK_NOFOLLOW) == unix.ENOENT
}

func (s *manualKeepStart) verify() error {
	if err := s.ctx.Err(); err != nil {
		return err
	}
	digest, err := s.readUCI(s.ctx)
	if err != nil || digest != s.expectedSHA {
		return errSetupConflict
	}
	name, err := keepStartStage(s.runtime)
	if err != nil || name != s.stage.Name() || !keepStartDirMatches(s.runtime, unix.AT_FDCWD) ||
		!keepStartDirMatches(s.stage, int(s.runtime.Fd())) || !keepStartDirMatches(s.etc, unix.AT_FDCWD) ||
		!keepStartDirMatches(s.wb, int(s.etc.Fd())) || !keepStartAbsent(s.wb, ".startup-pending") ||
		!keepStartAbsent(s.stage, "armed") || !s.original.matches(s.stage) || !s.expected.matches(s.stage) {
		return errSetupConflict
	}
	var stage unix.Stat_t
	if unix.Fstat(int(s.stage.Fd()), &stage) != nil || stage.Mode&07777 != 0700 || stage.Uid != uint32(os.Geteuid()) {
		return errSetupConflict
	}
	if s.disarmed {
		if unix.Fstat(int(s.committing.file.Fd()), &stage) != nil || stage.Nlink != 0 ||
			!keepStartAbsent(s.stage, "committing") || !s.pending.matches(s.etc) {
			return errSetupConflict
		}
	} else if !s.pending.matches(s.etc) || !s.committing.matches(s.stage) {
		return errSetupConflict
	}
	return s.ctx.Err()
}

func (s *manualKeepStart) check() error {
	if s == nil || s.closed || s.disarmed {
		return errSetupConflict
	}
	return s.verify()
}

func (s *manualKeepStart) close() {
	if s == nil || s.closed {
		return
	}
	s.closed = true
	for _, file := range []*os.File{s.committing.file, s.pending.file, s.original.file, s.expected.file, s.stage, s.wb, s.runtime, s.etc} {
		if file != nil {
			file.Close()
		}
	}
}

func (s *manualKeepStart) disarm() error {
	if err := s.check(); err != nil {
		return err
	}
	if err := unix.Unlinkat(int(s.stage.Fd()), "committing", 0); err != nil {
		return errSetupConflict
	}
	s.disarmed = true
	return nil
}

func (s *manualKeepStart) commit(dest *os.File) error {
	if s == nil || s.closed || !s.disarmed || s.removed {
		return errSetupConflict
	}
	if err := s.verify(); err != nil {
		return err
	}
	if dest == nil || !keepStartDirMatches(dest, unix.AT_FDCWD) ||
		unix.Renameat2(int(s.etc.Fd()), keepPendingName, int(dest.Fd()), migration.ManualApproval, unix.RENAME_NOREPLACE) != nil {
		return errSetupConflict
	}
	s.removed = true
	var held unix.Stat_t
	if dest.Sync() != nil || s.syncPending() != nil || unix.Fstatat(int(dest.Fd()), migration.ManualApproval, &held, unix.AT_SYMLINK_NOFOLLOW) != nil ||
		held.Dev != s.pending.stat.Dev || held.Ino != s.pending.stat.Ino || held.Nlink != 1 ||
		!keepStartDirMatches(s.etc, unix.AT_FDCWD) || !keepStartAbsent(s.etc, keepPendingName) {
		return migration.ErrSnapshotPublished
	}
	return nil
}

func readKeepStartUCI(ctx context.Context) ([sha256.Size]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var digest [sha256.Size]byte
	changes, err := trialCommand(ctx, "/sbin/uci", "-q", "changes", "wellboard").Output()
	if err != nil || len(changes) != 0 {
		return digest, errSetupConflict
	}
	enabled, err := trialCommand(ctx, "/sbin/uci", "-q", "get", "wellboard.main.enabled").Output()
	if err != nil || string(enabled) != "1\n" {
		return digest, errSetupConflict
	}
	hash := sha256.New()
	export := trialCommand(ctx, "/sbin/uci", "-q", "export", "wellboard")
	export.Stdout = hash
	if err := export.Run(); err != nil {
		return digest, errSetupConflict
	}
	changes, err = trialCommand(ctx, "/sbin/uci", "-q", "changes", "wellboard").Output()
	if err != nil || len(changes) != 0 {
		return digest, errSetupConflict
	}
	copy(digest[:], hash.Sum(nil))
	return digest, ctx.Err()
}
