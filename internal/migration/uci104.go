package migration

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const factoryClient104 = "07d0b7f3f310281f6df8f5bf6c0080903c3d823dfe7e20adc52b7e6784d45094"

// Exact disabled factory config after the OpenWrt 25.12 UCI commit round trip.
const committedClient104 = "e56d9f8856170f625582b107e1809f6608ce238fafcf162cf291dfbd8863bb8d"
const activeClient104 = "736fd946288e799be1d17832e9906a5996677eee356dd5cc513c707f477dfd69"
const parkedClient104 = "candidate-disabled.uci"

var factoryOld104 = map[string]string{
	"wellboard": "c7adee975ed96808061150164ce773accffcdd1678f3629d8c4de3911ccb6f80",
	"nikki":     "7d67418d19142423553c01f782fe2fdf1a88c1ce79a6cf6f97587c5a8ee659a9",
}

var uciNames104 = []string{"wellboard", "nikki"}

type uciFiles104 struct{ dir, slot string }

func uciPaths104(etc string) (uciFiles104, error) {
	u := uciFiles104{filepath.Join(etc, "config"), filepath.Join(etc, ".wellboard-uci104")}
	for _, dir := range []string{etc, u.dir} {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil || !filepath.IsAbs(dir) || dir != resolved {
			return u, ErrSnapshot
		}
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
			return u, ErrSnapshot
		}
	}
	for _, name := range uciNames104 {
		if _, err := os.Lstat(filepath.Join(u.dir, name+".apk-new")); !errors.Is(err, os.ErrNotExist) {
			return u, ErrAPKConfigConflict
		}
	}
	return u, nil
}

type uciState104 struct {
	Digest string      `json:"digest"`
	Mode   os.FileMode `json:"mode"`
}

func configState104(path string) (uciState104, error) {
	var empty uciState104
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return empty, nil
	}
	if err != nil || !st.Mode().IsRegular() {
		return empty, ErrSnapshot
	}
	data, err := readLegacy(path, 1<<20, false)
	if err != nil || len(data) == 0 {
		return empty, ErrSnapshot
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, after) || st.Mode() != after.Mode() || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return empty, ErrSnapshot
	}
	return uciState104{Digest: store.Digest(data), Mode: st.Mode().Perm()}, nil
}

// Move the original inodes out of apk's way before package removal. The
// manifest is durable first, so an interrupted pair of renames is reversible.
func SaveUCI104(etc string, stopped func() error) error {
	return saveUCI104(etc, stopped, false, nil, nil)
}
func saveUCI104(etc string, stopped func() error, boot bool, stage func(string) error, published func()) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if stopped == nil || stopped() != nil {
		return ErrSnapshot
	}
	if _, err := os.Lstat(u.slot); err == nil {
		return ErrRollbackExists
	} else if !errors.Is(err, os.ErrNotExist) {
		return ErrSnapshot
	}
	sums := map[string]uciState104{}
	for _, name := range uciNames104 {
		sum, err := configState104(filepath.Join(u.dir, name))
		if err != nil || sum.Digest == "" || sum.Digest == factoryClient104 || sum.Digest == committedClient104 {
			return ErrSnapshot
		}
		sums[name] = sum
	}
	raw, err := json.Marshal(sums)
	if err != nil {
		return ErrSnapshot
	}
	tmp, err := os.MkdirTemp(etc, ".uci104-*")
	if err != nil {
		return ErrSnapshot
	}
	defer func() {
		if tmp != "" {
			os.RemoveAll(tmp)
		}
	}()
	if boot {
		if err := prepareBoot104(etc, tmp); err != nil {
			return err
		}
	}
	if write104(filepath.Join(tmp, "manifest.json"), raw) != nil || stage != nil && stage(tmp) != nil || sync104(tmp) != nil {
		return ErrSnapshot
	}
	if err = unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, u.slot, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return ErrRollbackExists
		}
		return ErrSnapshot
	}
	tmp = ""
	if published != nil {
		published()
	}
	if sync104(etc) != nil {
		return ErrSnapshotPublished
	}
	if boot {
		if err := moveBoot104(etc, u.slot, false, stopped); err != nil {
			return err
		}
	}
	for _, name := range uciNames104 {
		if stopped() != nil || boot && !parked104(etc, u.slot) {
			return ErrSnapshot
		}
		from := filepath.Join(u.dir, name)
		to := filepath.Join(u.slot, name)
		if sum, err := configState104(from); err != nil || sum != sums[name] {
			return ErrSnapshot
		}
		if err = unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil {
			return ErrSnapshot
		}
		if errors.Join(sync104(u.slot), sync104(u.dir)) != nil {
			return ErrSnapshotPublished
		}
	}
	return nil
}

func (u uciFiles104) manifest() (map[string]uciState104, error) {
	if !privateDir(u.slot) {
		return nil, ErrSnapshot
	}
	data, err := readLegacy(filepath.Join(u.slot, "manifest.json"), 512, true)
	var sums map[string]uciState104
	if err != nil || !model.StrictJSON(data, &sums) || len(sums) != 2 {
		return nil, ErrSnapshot
	}
	for _, name := range uciNames104 {
		if len(sums[name].Digest) != 64 || sums[name].Mode & ^os.FileMode(0755) != 0 {
			return nil, ErrSnapshot
		}
	}
	return sums, nil
}

func CheckCandidateUCI104(etc string) error {
	return checkCandidateUCI104(etc, false)
}

func checkCandidateUCI104(etc string, active bool) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	for _, name := range uciNames104 {
		if old, err := configState104(filepath.Join(u.slot, name)); err != nil || old != sums[name] {
			return ErrSnapshot
		}
		want := ""
		if name == "wellboard" {
			want = factoryClient104
		}
		now, err := configState104(filepath.Join(u.dir, name))
		if active && name == "wellboard" {
			if err != nil || now.Digest != activeClient104 || now.Mode != 0644 {
				return ErrAPKConfigConflict
			}
			continue
		}
		if err == nil && name == "wellboard" && now.Digest == committedClient104 && now.Mode == 0644 {
			continue
		}
		if err != nil || now.Digest != want {
			return ErrAPKConfigConflict
		}
	}
	return nil
}

// Run after the old packages are back or before any package was removed.
func RestoreUCI104(etc string, stopped func() error) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if stopped == nil || stopped() != nil {
		return ErrSnapshot
	}
	sums, err := u.manifest()
	if err != nil {
		return err
	}
	pending := map[string]uciState104{}
	for _, name := range uciNames104 {
		from, err := configState104(filepath.Join(u.slot, name))
		if err != nil {
			return err
		}
		live, err := configState104(filepath.Join(u.dir, name))
		if err != nil {
			return err
		}
		if live == sums[name] && (from.Digest == "" || from.Digest == factoryOld104[name]) {
			continue
		}
		if from != sums[name] || live.Digest != "" && live.Digest != factoryOld104[name] {
			return ErrAPKConfigConflict
		}
		pending[name] = live
	}
	for _, name := range uciNames104 {
		prev, ok := pending[name]
		if !ok {
			continue
		}
		if stopped() != nil {
			return ErrSnapshot
		}
		from := filepath.Join(u.slot, name)
		to := filepath.Join(u.dir, name)
		if sum, err := configState104(from); err != nil || sum != sums[name] {
			return ErrSnapshot
		}
		if sum, err := configState104(to); err != nil || sum != prev {
			return ErrAPKConfigConflict
		}
		flags := uint(unix.RENAME_NOREPLACE)
		if prev.Digest != "" {
			flags = unix.RENAME_EXCHANGE
		}
		if unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, flags) != nil {
			return ErrSnapshot
		}
		if errors.Join(sync104(u.slot), sync104(u.dir)) != nil {
			return ErrSnapshotPublished
		}
	}
	for _, name := range uciNames104 {
		if sum, err := configState104(filepath.Join(u.dir, name)); err != nil || sum != sums[name] {
			return ErrSnapshot
		}
	}
	return nil
}

// apk keeps modified conffiles on removal. Never move a user edit or overwrite an earlier copy.
func parkCommitted104(etc string, off func() error) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	if !privateDir(u.slot) || off == nil || off() != nil {
		return ErrAPKConfigConflict
	}
	src, dst := filepath.Join(u.dir, "wellboard"), filepath.Join(u.slot, parkedClient104)
	expected := uciState104{Digest: committedClient104, Mode: 0644}
	live, err := configState104(src)
	if err != nil {
		return err
	}
	held, err := configState104(dst)
	if err != nil {
		return err
	}
	if live.Digest == "" {
		if held.Digest != "" && held != expected {
			return ErrAPKConfigConflict
		}
		return nil
	}
	if live != expected || held.Digest != "" || CheckCandidateUCI104(etc) != nil || !parked104(etc, u.slot) || !clearDefaults104(etc) {
		return ErrAPKConfigConflict
	}
	if unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE) != nil {
		return ErrAPKConfigConflict
	}
	if errors.Join(sync104(u.slot), sync104(u.dir)) != nil {
		return ErrSnapshotPublished
	}
	if state, err := configState104(dst); err != nil || state != expected {
		return ErrAPKConfigConflict
	}
	return nil
}
