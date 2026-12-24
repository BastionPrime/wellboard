package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const manualUCIProduct = "wellboard-manual-uci-v1"
const manualUCILimit = 10 << 20

func manualUCINames() [4]string {
	return [4]string{"nikki", "wellboard", "nikki.apk-new", "wellboard.apk-new"}
}

func manualUCIDir(dir string) bool {
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(dir) || dir != resolved {
		return false
	}
	st, err := os.Lstat(dir)
	return err == nil && st.IsDir() && st.Mode().Perm()&0022 == 0 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func manualUCIOutput(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/etc/config" && !strings.HasPrefix(path, "/etc/config/") && privateDir(filepath.Dir(path))
}

type manualUCIStamp struct {
	dev, ino uint64
	changed  syscall.Timespec
}

func manualUCIStamps(dir string) ([5]manualUCIStamp, error) {
	var result [5]manualUCIStamp
	names := manualUCINames()
	for i, name := range append(names[:], ".") {
		st, err := os.Lstat(filepath.Join(dir, name))
		if errors.Is(err, os.ErrNotExist) && name != "nikki" && name != "." {
			continue
		}
		if err != nil || name == "." && !st.IsDir() || name != "." && !st.Mode().IsRegular() {
			return result, ErrSnapshot
		}
		stat := st.Sys().(*syscall.Stat_t)
		result[i] = manualUCIStamp{uint64(stat.Dev), uint64(stat.Ino), stat.Ctim}
	}
	return result, nil
}

func collectManualUCI(dir string) (backup.Bundle, error) {
	var empty backup.Bundle
	if !manualUCIDir(dir) {
		return empty, ErrSnapshot
	}
	before, err := manualUCIStamps(dir)
	if err != nil {
		return empty, ErrSnapshot
	}
	b := backup.Bundle{Product: manualUCIProduct, Schema: 1, Created: time.Now().UTC(), Secrets: map[string][]byte{}}
	ok := false
	defer func() {
		if !ok {
			clearBundle104(b)
		}
	}()
	states := map[string]uciState104{}
	for _, name := range manualUCINames() {
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if errors.Is(err, os.ErrNotExist) && name != "nikki" {
			continue
		}
		if err != nil || !st.Mode().IsRegular() || (st.Mode() != 0600 && st.Mode() != 0644) {
			return empty, ErrSnapshot
		}
		data, err := readLegacy(path, 1<<20, false)
		if err != nil {
			return empty, ErrSnapshot
		}
		b.Secrets[name] = data
		after, err := os.Lstat(path)
		if err != nil || !os.SameFile(st, after) || st.Mode() != after.Mode() || st.Sys().(*syscall.Stat_t).Ctim != after.Sys().(*syscall.Stat_t).Ctim || len(data) == 0 && name == "nikki" {
			return empty, ErrSnapshot
		}
		states[name] = uciState104{Digest: store.Digest(data), Mode: st.Mode()}
	}
	after, err := manualUCIStamps(dir)
	if err != nil || before != after {
		return empty, ErrSnapshot
	}
	raw, err := json.Marshal(states)
	if err != nil {
		return empty, ErrSnapshot
	}
	b.Entities = raw
	ok = true
	return b, nil
}

func manualUCIManifest(b backup.Bundle) (map[string]uciState104, error) {
	var states map[string]uciState104
	if b.Product != manualUCIProduct || b.Schema != 1 || len(b.Dependencies) != 0 || len(b.Secrets["nikki"]) == 0 || len(b.Secrets) > 4 || json.Unmarshal(b.Entities, &states) != nil || len(states) != len(b.Secrets) {
		return nil, ErrSnapshot
	}
	canonical, err := json.Marshal(states)
	if err != nil || !bytes.Equal(b.Entities, canonical) {
		return nil, ErrSnapshot
	}
	count := 0
	for _, name := range manualUCINames() {
		data, exists := b.Secrets[name]
		if !exists {
			continue
		}
		count++
		state := states[name]
		if len(data) > 1<<20 || (state.Mode != 0600 && state.Mode != 0644) || state.Digest != store.Digest(data) {
			return nil, ErrSnapshot
		}
	}
	if count != len(states) {
		return nil, ErrSnapshot
	}
	return states, nil
}

func matchManualUCI(dir string, b backup.Bundle) bool {
	now, err := collectManualUCI(dir)
	defer clearBundle104(now)
	return err == nil && matches104(now, b) && bytes.Equal(now.Entities, b.Entities)
}

func openManualUCI(path string, password []byte) (backup.Bundle, error) {
	if !restorePassword104(password) || !privateDir(filepath.Dir(path)) || filepath.Clean(path) != path {
		return backup.Bundle{}, ErrSnapshot
	}
	data, err := readLegacy(path, manualUCILimit, true)
	if err != nil {
		return backup.Bundle{}, ErrSnapshot
	}
	defer clear(data)
	b, err := backup.Open(data, password)
	if err == nil {
		_, err = manualUCIManifest(b)
	}
	if err != nil {
		clearBundle104(b)
		return backup.Bundle{}, ErrSnapshot
	}
	return b, nil
}

func backupManualUCI(etc, dest string, password []byte) error {
	parent := filepath.Dir(dest)
	dir := filepath.Join(etc, "config")
	if !restorePassword104(password) || !manualUCIDir(etc) || !manualUCIOutput(dest) || parent == dir || strings.HasPrefix(parent, dir+"/") {
		return ErrSnapshot
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	b, err := collectManualUCI(dir)
	if err != nil {
		return ErrSnapshot
	}
	defer clearBundle104(b)
	data, err := backup.Seal(b, password)
	if err != nil || len(data) > manualUCILimit {
		return ErrSnapshot
	}
	defer clear(data)
	tmp, err := os.MkdirTemp(parent, ".manual-uci-*")
	if err != nil {
		return ErrSnapshot
	}
	defer os.RemoveAll(tmp)
	path := filepath.Join(tmp, "archive")
	if write104(path, data) != nil {
		return ErrSnapshot
	}
	saved, err := openManualUCI(path, password)
	defer clearBundle104(saved)
	if err != nil || !matches104(saved, b) || !bytes.Equal(saved.Entities, b.Entities) || !matchManualUCI(dir, saved) {
		return ErrSnapshot
	}
	if unix.Renameat2(unix.AT_FDCWD, path, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) != nil {
		return ErrSnapshot
	}
	if sync104(parent) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

// Restore only to a new offline directory, never over the active UCI tree.
func restoreManualUCI(archive, dest string, password []byte) error {
	if !manualUCIOutput(dest) {
		return ErrSnapshot
	}
	b, err := openManualUCI(archive, password)
	if err != nil {
		return err
	}
	defer clearBundle104(b)
	_, err = stageFiles104(dest, b.Secrets, b, func(stage string, files map[string][]byte, b backup.Bundle) (Inventory104, error) {
		var empty Inventory104
		states, err := manualUCIManifest(b)
		if err != nil {
			return empty, err
		}
		for name, state := range states {
			path := filepath.Join(stage, name)
			if write104(path, files[name]) != nil || os.Chmod(path, state.Mode) != nil || sync104(path) != nil {
				return empty, ErrSnapshot
			}
		}
		if !matchManualUCI(stage, b) {
			return empty, ErrSnapshot
		}
		return empty, nil
	})
	return err
}
