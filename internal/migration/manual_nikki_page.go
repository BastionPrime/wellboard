package migration

import (
	"bytes"
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const nikkiPageDir = "www/luci-static/resources/view/nikki"
const nikkiPageFactory = "9f0d53432f6f7ca7cc32e2709b429c291a90f92358c7a3c87e585cf7b2665e47"
const nikkiPageLimit = 16 << 10
const nikkiPageStage = "nikki-page.restore"

func nikkiPageParent(root string) (string, error) {
	for rel := nikkiPageDir; ; rel = filepath.Dir(rel) {
		if !bootDir104(filepath.Join(root, rel)) {
			return "", ErrAPKConfigConflict
		}
		if rel == "." {
			return filepath.Join(root, nikkiPageDir), nil
		}
	}
}

func readNikkiPage(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil || info.Mode() != 0644 || info.Size() == 0 || info.Sys().(*syscall.Stat_t).Gid != uint32(os.Getegid()) {
		return nil, ErrAPKConfigConflict
	}
	data, err := readLegacy(path, nikkiPageLimit, false)
	after, statErr := os.Lstat(path)
	if err != nil || statErr != nil || !os.SameFile(info, after) || info.Sys().(*syscall.Stat_t).Ctim != after.Sys().(*syscall.Stat_t).Ctim {
		clear(data)
		return nil, ErrAPKConfigConflict
	}
	return data, nil
}

func captureNikkiPage(root string) (string, error) {
	dir, err := nikkiPageParent(root)
	if err != nil {
		return "", err
	}
	data, err := readNikkiPage(filepath.Join(dir, "app.js"))
	if err != nil {
		return "", err
	}
	defer clear(data)
	if store.Digest(data) == nikkiPageFactory {
		return "factory", nil
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

func validNikkiPage(saved string) bool {
	if saved == "" || saved == "factory" {
		return true
	}
	data, err := base64.StdEncoding.Strict().DecodeString(saved)
	defer clear(data)
	return err == nil && len(data) > 0 && len(data) <= nikkiPageLimit && store.Digest(data) != nikkiPageFactory && base64.StdEncoding.EncodeToString(data) == saved
}

func (j manualJournal) checkNikkiPage() error {
	if j.NikkiPage == "" {
		return nil
	}
	got, err := captureNikkiPage(j.Root)
	if err != nil || got != j.NikkiPage {
		return ErrAPKConfigConflict
	}
	return nil
}

func (j manualJournal) restoreNikkiPage(key string, guard func() error) error {
	if j.NikkiPage == "" {
		return nil
	}
	if guard == nil || guard() != nil || !validNikkiPage(j.NikkiPage) {
		return ErrSnapshot
	}
	if j.NikkiPage == "factory" {
		return j.checkNikkiPage()
	}
	data, err := base64.StdEncoding.Strict().DecodeString(j.NikkiPage)
	if err != nil {
		return ErrSnapshot
	}
	defer clear(data)
	return exchangeNikkiPage(j.Root, key, data, nikkiPageFactory, guard)
}

// Only the matching factory page may be displaced. An interrupted exchange
// leaves the old page in the private directory until both copies are verified.
func exchangeNikkiPage(root, key string, data []byte, factory string, guard func() error) error {
	if guard == nil || guard() != nil || len(data) == 0 || len(data) > nikkiPageLimit || !validReceiptHash(factory) || store.Digest(data) == factory {
		return ErrSnapshot
	}
	dir, err := nikkiPageParent(root)
	if err != nil {
		return err
	}
	live, err := keepBootOpen(dir, false)
	if err != nil {
		return err
	}
	defer live.Close()
	work, err := keepBootOpen(key, true)
	if err != nil {
		return err
	}
	defer work.Close()
	if !keepBootSameFS(live, work) || unix.Flock(keepBootFD(live), unix.LOCK_EX|unix.LOCK_NB) != nil {
		return ErrSnapshot
	}
	check := func() error {
		if guard() != nil || !keepBootSameDir(work, true) || !keepBootSameDir(live, false) {
			return ErrSnapshot
		}
		_, err := nikkiPageParent(root)
		return err
	}
	target, stage := filepath.Join(dir, "app.js"), filepath.Join(key, nikkiPageStage)
	want := store.Digest(data)
	matches := func(path, digest string) bool {
		b, e := readNikkiPage(path)
		defer clear(b)
		return e == nil && store.Digest(b) == digest
	}
	if err := check(); err != nil {
		return err
	}
	if !matches(target, want) {
		if !matches(target, factory) {
			return ErrAPKConfigConflict
		}
		entry := manualProgramEntry{mode: 0644, data: io.NewSectionReader(bytes.NewReader(data), 0, int64(len(data))), digest: want}
		if err := entry.publish(stage, key, check); err != nil {
			return err
		}
		if check() != nil || !matches(target, factory) || !matches(stage, want) {
			return ErrAPKConfigConflict
		}
		exchange := func() error {
			return unix.Renameat2(keepBootFD(work), nikkiPageStage, keepBootFD(live), "app.js", unix.RENAME_EXCHANGE)
		}
		if exchange() != nil {
			return ErrAPKConfigConflict
		}
		if !matches(stage, factory) && matches(target, want) && keepBootSameDir(work, true) && keepBootSameDir(live, false) {
			return errors.Join(ErrSnapshotPublished, exchange(), live.Sync(), work.Sync())
		}
	}
	if errors.Join(live.Sync(), work.Sync()) != nil || check() != nil || !matches(target, want) {
		return ErrSnapshotPublished
	}
	if !keepMissing(stage) {
		if !matches(stage, factory) {
			return ErrAPKConfigConflict
		}
		if unix.Unlinkat(keepBootFD(work), nikkiPageStage, 0) != nil || work.Sync() != nil {
			return ErrSnapshotPublished
		}
	}
	if check() != nil || !matches(target, want) || !keepMissing(stage) {
		return ErrSnapshotPublished
	}
	return nil
}
