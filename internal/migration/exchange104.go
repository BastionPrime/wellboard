package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const receipt104 = ".rollback104"

var ErrRollbackExists = errors.New("previous migration directory retained")

func lock104(live string) (*os.File, string, error) {
	parent := filepath.Dir(live)
	if filepath.Base(live) != "wellboard" || !privateDir(live) {
		return nil, "", ErrSnapshot
	}
	st, err := os.Lstat(parent)
	if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return nil, "", ErrSnapshot
	}
	f, err := os.Open(parent)
	if err != nil {
		return nil, "", ErrSnapshot
	}
	if unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) != nil {
		f.Close()
		return nil, "", ErrSnapshot
	}
	return f, filepath.Join(parent, ".wellboard-104"), nil
}

func legacyDigest104(dir string) (string, error) {
	for _, name := range []string{receipt104, ".startup-pending", "baseline.json", "profiles/journal.json"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, os.ErrNotExist) {
			return "", ErrSnapshot
		}
	}
	s, err := collect104(dir)
	if err != nil {
		return "", ErrSnapshot
	}
	defer clearBundle104(s.Original)
	return digest104(s.Original)
}

func digest104(b backup.Bundle) (string, error) {
	data, err := json.Marshal(b.Secrets)
	defer clear(data)
	if err != nil {
		return "", ErrSnapshot
	}
	return store.Digest(data), nil
}

func exchange104(parent *os.File, slot string) error {
	if !privateDir(slot) || !privateDir(filepath.Join(slot, "data")) || !privateDir(filepath.Join(parent.Name(), "wellboard")) {
		return ErrSnapshot
	}
	dir, err := os.Open(slot)
	if err != nil {
		return ErrSnapshot
	}
	defer dir.Close()
	if dir.Sync() != nil || parent.Sync() != nil {
		return ErrSnapshot
	}
	if unix.Renameat2(int(parent.Fd()), "wellboard", int(dir.Fd()), "data", unix.RENAME_EXCHANGE) != nil {
		return ErrSnapshot
	}
	if errors.Join(dir.Sync(), parent.Sync()) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

func Switch104(archive, live string, password []byte, prepare func(string, model.Profile) error, off func() error) (Inventory104, error) {
	return switch104(archive, live, password, prepare, off, nil, nil)
}

func (n NikkiSources104) Switch104(archive, live string, password []byte, prepare func(string, model.Profile) error, off func() error) (Inventory104, error) {
	if n.loaded == nil || live != "/etc/wellboard" || n.checkParked("/etc") != nil {
		return Inventory104{}, ErrNikkiSources104
	}
	return switch104(archive, live, password, prepare, off, &n, nil)
}

func switch104(archive, live string, password []byte, prepare func(string, model.Profile) error, off func() error, feeds *NikkiSources104, prepared *preparedData104) (Inventory104, error) {
	var empty Inventory104
	if prepare == nil || off == nil || strings.HasPrefix(archive, live+"/") {
		return empty, ErrSnapshot
	}
	parent, slot, err := lock104(live)
	if err != nil {
		return empty, err
	}
	defer parent.Close()
	if off() != nil {
		return empty, ErrSnapshot
	}
	if _, err = os.Lstat(slot); !errors.Is(err, os.ErrNotExist) {
		if err == nil {
			return empty, ErrRollbackExists
		}
		return empty, ErrSnapshot
	}
	work, err := os.MkdirTemp(parent.Name(), ".wellboard-stage-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	data := filepath.Join(work, "data")
	defer func() {
		if work != "" {
			os.RemoveAll(work)
		}
	}()
	var expected string
	stageArchive := func(prepare prepare104) (Inventory104, error) {
		if prepared != nil {
			return stageFiles104(data, prepared.files, prepared.bundle, prepare)
		}
		return stage104(archive, data, password, prepare)
	}
	report, err := stageArchive(func(stage string, files map[string][]byte, b backup.Bundle) (Inventory104, error) {
		if prepared != nil {
			expected = prepared.liveDigest
		} else {
			digest, e := digest104(b)
			if e != nil {
				return empty, e
			}
			expected = digest
		}
		current, e := legacyDigest104(live)
		if e != nil || current != expected {
			return empty, ErrSnapshot
		}
		result, e := writeProfile104(stage, files, withRoutes104, prepare, feeds)
		if e != nil {
			return empty, e
		}
		for _, name := range []string{"baseline.json", "network.json", "network-site.json"} {
			raw, e := readLegacy(filepath.Join(stage, name), 524288, true)
			if e != nil || !json.Valid(raw) {
				return empty, ErrSnapshot
			}
		}
		if write104(filepath.Join(stage, receipt104), []byte(expected)) != nil {
			return empty, ErrSnapshot
		}
		return result, nil
	})
	if err != nil || off() != nil {
		return empty, ErrSnapshot
	}
	current, err := legacyDigest104(live)
	if err != nil || current != expected {
		return empty, ErrSnapshot
	}
	if prepared != nil && prepared.verify(archive, live) != nil {
		return empty, ErrSnapshot
	}
	fd := int(parent.Fd())
	if err = unix.Renameat2(fd, filepath.Base(work), fd, filepath.Base(slot), unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return empty, ErrRollbackExists
		}
		return empty, ErrSnapshot
	}
	// Never clean the reserved path, even if post-exchange sync fails.
	work = ""
	if err = exchange104(parent, slot); err != nil {
		return empty, err
	}
	return report, nil
}

func Revert104(live string, off func() error) error {
	if off == nil {
		return ErrSnapshot
	}
	parent, slot, err := lock104(live)
	if err != nil {
		return err
	}
	defer parent.Close()
	if !privateDir(slot) || off() != nil {
		return ErrSnapshot
	}
	if err := checkRevert104(live, slot); err != nil {
		return err
	}
	return exchange104(parent, slot)
}

func checkRevert104(live, slot string) error {
	receipt, err := readLegacy(filepath.Join(live, receipt104), 64, true)
	if err != nil || len(receipt) != 64 {
		return ErrSnapshot
	}
	if _, err = os.Lstat(filepath.Join(live, ".startup-pending")); !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	expected, err := legacyDigest104(filepath.Join(slot, "data"))
	if err != nil || string(receipt) != expected {
		return ErrSnapshot
	}
	return nil
}
