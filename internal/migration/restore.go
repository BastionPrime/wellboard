package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/templates"
	"golang.org/x/sys/unix"
)

func unpack104(b backup.Bundle) (map[string][]byte, error) {
	raw, id := b.Secrets["state.json"], b.Secrets["identity"]
	if b.Product != "1.0.4" || b.Schema != store.CurrentVersion || len(b.Dependencies) != 0 || len(b.Secrets) > 514 || len(id) > 256 || len(raw) > 8<<20 || !utf8.Valid(raw) {
		return nil, ErrSnapshot
	}
	expected, err := json.Marshal(json.RawMessage(raw))
	defer clear(expected)
	if err != nil || !bytes.Equal(expected, b.Entities) {
		return nil, ErrSnapshot
	}
	checked, err := Import104(raw, id, nil)
	defer clearBundle104(checked.Original)
	if err != nil {
		return nil, ErrSnapshot
	}
	files := map[string][]byte{"state.json": raw, "hwid": id}
	remaining := 8 << 20
	for key, data := range b.Secrets {
		if key == "identity" || key == "state.json" {
			continue
		}
		name, ok := strings.CutPrefix(key, "template:")
		stem := strings.TrimPrefix(name, "providers/")
		if !ok || !templates.ValidID(strings.ToLower(stem)) || len(data) > 1<<20 || len(data) > remaining {
			return nil, ErrSnapshot
		}
		remaining -= len(data)
		files["templates/"+name+".yaml"] = data
	}
	return files, nil
}

func write104(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func sync104(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// Restore104 publishes a new, offline data directory. It never replaces a live one.
func Restore104(archive, dest string, password []byte) (Inventory104, error) {
	return stage104(archive, dest, password, restoreFiles104)
}

type prepare104 func(string, map[string][]byte, backup.Bundle) (Inventory104, error)

func stage104(archive, dest string, password []byte, prepare prepare104) (Inventory104, error) {
	var empty Inventory104
	parent := filepath.Dir(dest)
	if !privateDir(parent) || !privateDir(filepath.Dir(archive)) || filepath.Clean(archive) != archive || filepath.Clean(dest) != dest || !restorePassword104(password) {
		return empty, ErrSnapshot
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return empty, ErrSnapshot
	}
	data, err := readLegacy(archive, maxArchive104, true)
	if err != nil {
		return empty, ErrSnapshot
	}
	b, err := backup.Open(data, password)
	clear(data)
	defer clearBundle104(b)
	if err != nil {
		return empty, ErrSnapshot
	}
	files, err := unpack104(b)
	if err != nil {
		return empty, ErrSnapshot
	}
	return stageFiles104(dest, files, b, prepare)
}

func restorePassword104(password []byte) bool {
	return len(bytes.TrimSpace(password)) >= 12 && len(password) <= 1024
}

func clearBundle104(b backup.Bundle) {
	clear(b.Entities)
	for _, data := range b.Secrets {
		clear(data)
	}
	for _, data := range b.Dependencies {
		clear(data)
	}
}

func stageFiles104(dest string, files map[string][]byte, b backup.Bundle, prepare prepare104) (Inventory104, error) {
	var empty Inventory104
	parent := filepath.Dir(dest)
	if !privateDir(parent) || filepath.Clean(dest) != dest {
		return empty, ErrSnapshot
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return empty, ErrSnapshot
	}
	stage, err := os.MkdirTemp(parent, ".restore104-*")
	if err != nil {
		return empty, ErrSnapshot
	}
	defer func() {
		if stage != "" {
			os.RemoveAll(stage)
		}
	}()
	report, err := prepare(stage, files, b)
	if errors.Is(err, ErrNikkiRules104) {
		var issue *routeIssue
		if errors.As(err, &issue) && issue != nil {
			return empty, errors.Join(ErrSnapshot, issue)
		}
		return empty, errors.Join(ErrSnapshot, ErrNikkiRules104)
	}
	if err != nil || sync104(stage) != nil {
		return empty, ErrSnapshot
	}
	if unix.Renameat2(unix.AT_FDCWD, stage, unix.AT_FDCWD, dest, unix.RENAME_NOREPLACE) != nil {
		return empty, ErrSnapshot
	}
	stage = ""
	if sync104(parent) != nil {
		return empty, ErrSnapshotPublished
	}
	return report, nil
}

func restoreFiles104(stage string, files map[string][]byte, b backup.Bundle) (Inventory104, error) {
	var empty Inventory104
	for rel, body := range files {
		path := filepath.Join(stage, rel)
		if os.MkdirAll(filepath.Dir(path), 0700) != nil || write104(path, body) != nil {
			return empty, ErrSnapshot
		}
	}
	got, err := collect104(stage)
	if err != nil || !matches104(got.Original, b) {
		return empty, ErrSnapshot
	}
	for _, sub := range []string{"templates/providers", "templates"} {
		if err := sync104(filepath.Join(stage, sub)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return empty, ErrSnapshot
		}
	}
	return inventory104(got), nil
}
