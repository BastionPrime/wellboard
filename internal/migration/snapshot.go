package migration

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"github.com/wellboard/wellboard/internal/backup"
	"github.com/wellboard/wellboard/internal/hwid"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"github.com/wellboard/wellboard/internal/templates"
)

var ErrSnapshot = errors.New("legacy snapshot unavailable")
var ErrSnapshotPublished = errors.New("snapshot published but durability not confirmed")

const maxArchive104 = 48 << 20

type Inventory104 struct {
	Subscriptions   int `json:"subscriptions"`
	Servers         int `json:"servers"`
	Groups          int `json:"groups"`
	Routes          int `json:"routes"`
	Templates       int `json:"template_files"`
	GroupsForReview int `json:"groups_for_review,omitempty"`
}

func privateDir(path string) bool {
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || path != resolved {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode().Perm() == 0700 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func readLegacy(path string, limit int64, private bool) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, ErrSnapshot
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Mode().Perm()&0022 != 0 || private && st.Mode().Perm()&0077 != 0 {
		return nil, ErrSnapshot
	}
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(b)) != st.Size() {
		return nil, ErrSnapshot
	}
	return b, nil
}

func collect104(dir string) (Staged, error) {
	if !privateDir(dir) {
		return Staged{}, ErrSnapshot
	}
	state, err := readLegacy(store.New(dir, true).Path(), 8<<20, true)
	if err != nil || !utf8.Valid(state) {
		return Staged{}, ErrSnapshot
	}
	id, err := readLegacy(hwid.NewManager(dir, true).Path(), 256, true)
	if err != nil {
		return Staged{}, ErrSnapshot
	}
	files := map[string][]byte{}
	remaining := int64(8 << 20)
	base := filepath.Join(dir, "templates")
	for _, prefix := range []string{"", "providers/"} {
		folder := filepath.Join(base, prefix)
		st, err := os.Lstat(folder)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return Staged{}, ErrSnapshot
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			return Staged{}, ErrSnapshot
		}
		for _, entry := range entries {
			name := entry.Name()
			if prefix == "" && name == "providers" && entry.IsDir() {
				continue
			}
			stem, ok := strings.CutSuffix(name, ".yaml")
			if !ok || !templates.ValidID(strings.ToLower(stem)) || len(files) >= 512 {
				return Staged{}, ErrSnapshot
			}
			data, err := readLegacy(filepath.Join(folder, name), min(remaining, 1<<20), false)
			if err != nil {
				return Staged{}, ErrSnapshot
			}
			files[prefix+stem] = data
			remaining -= int64(len(data))
		}
	}
	s, err := Import104(state, id, files)
	if err != nil {
		return Staged{}, ErrSnapshot
	}
	// json.RawMessage is compacted by json.Marshal; retain the exact original for rollback.
	s.Original.Secrets["state.json"] = state
	return s, nil
}

func matches104(got, original backup.Bundle) bool {
	if got.Product != original.Product || got.Schema != original.Schema || len(got.Secrets) != len(original.Secrets) {
		return false
	}
	for k, data := range original.Secrets {
		other, ok := got.Secrets[k]
		if !ok || !bytes.Equal(other, data) {
			return false
		}
	}
	return true
}

func Backup104(dir, dest string, password []byte) (Inventory104, error) {
	return backup104(dir, dest, password, "")
}

func backup104(dir, dest string, password []byte, want string) (Inventory104, error) {
	var result Inventory104
	parent := filepath.Dir(dest)
	if !privateDir(parent) || !filepath.IsAbs(dest) || filepath.Clean(dest) != dest || parent == dir || strings.HasPrefix(parent, dir+string(filepath.Separator)) || len(bytes.TrimSpace(password)) < 12 || len(password) > 1024 {
		return result, ErrSnapshot
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		return result, ErrSnapshot
	}
	s, err := collect104(dir)
	if err != nil {
		return result, ErrSnapshot
	}
	if want != "" {
		if digest, e := digest104(s.Original); e != nil || digest != want {
			return result, ErrSnapshot
		}
	}
	encrypted, err := backup.Seal(s.Original, password)
	if err != nil || len(encrypted) > maxArchive104 {
		return result, ErrSnapshot
	}
	f, err := os.CreateTemp(parent, ".wb104-*")
	if err != nil {
		return result, ErrSnapshot
	}
	defer os.Remove(f.Name())
	_, err = f.Write(encrypted)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err != nil || closeErr != nil {
		return result, ErrSnapshot
	}
	saved, err := readLegacy(f.Name(), int64(len(encrypted)), true)
	if err != nil || !bytes.Equal(saved, encrypted) {
		return result, ErrSnapshot
	}
	decoded, err := backup.Open(saved, password)
	if err != nil || !matches104(decoded, s.Original) {
		return result, ErrSnapshot
	}
	expected, err := json.Marshal(s.Original.Entities)
	if err != nil || !bytes.Equal(decoded.Entities, expected) {
		return result, ErrSnapshot
	}
	current, err := collect104(dir)
	if err != nil || !matches104(current.Original, s.Original) {
		return result, ErrSnapshot
	}
	d, err := os.Open(parent)
	if err != nil {
		return result, ErrSnapshot
	}
	defer d.Close()
	if os.Link(f.Name(), dest) != nil {
		return result, ErrSnapshot
	}
	if os.Remove(f.Name()) != nil || d.Sync() != nil {
		return result, ErrSnapshotPublished
	}
	return inventory104(s), nil
}

func inventory104(s Staged) Inventory104 {
	result := Inventory104{Servers: len(s.State.Servers), Groups: len(s.State.Groups), Routes: len(s.State.Routes), Templates: len(s.Original.Secrets) - 2}
	for _, source := range s.State.Sources {
		if source.Kind == string(model.SourceSubscription) {
			result.Subscriptions++
		}
	}
	return result
}
