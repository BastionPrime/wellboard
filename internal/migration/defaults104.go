package migration

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

var defaults104 = []struct{ name, digest string }{
	{"99_wellboard", "c81e70ae1ea80be373e455ea3546a5758be3fd0f6fee08cb6dddee034f195487"},
	{"99_firewall_nikki", "47a7743bb370b14d41b26bbf7e938065e03c9d6535c8c6da1de88f8564550fc8"},
	{"99_init_nikki", "9f147b8cdd90e211d90f2a22fd4c7eeff17f78c008613bb4d22780da6b4a4389"},
	{"99_migrate_nikki", "6c0f5a3cd3a62cca20a17b2d000c4e8d4150df39c33ddd582fbc354f12387df0"},
	{"luci-i18n-nikki-ru", "766ca8e878992233f65bb4e0be665c2f741acb52095582d007c71826442e307f"},
}

func clearDefaults104(etc string) bool {
	dir := filepath.Join(etc, "uci-defaults")
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return true
	}
	if !bootDir104(dir) {
		return false
	}
	for _, item := range defaults104 {
		if _, err := os.Lstat(filepath.Join(dir, item.name)); !errors.Is(err, os.ErrNotExist) {
			return false
		}
	}
	return true
}

func defaultsStarted104(etc string) (bool, error) {
	path := filepath.Join(etc, ".wellboard-uci104", "installing")
	if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	b, err := readLegacy(path, 16, true)
	if err != nil || string(b) != "apk104" {
		return false, ErrAPKConfigConflict
	}
	return true, nil
}

func markDefaults104(etc string) error {
	started, err := defaultsStarted104(etc)
	if err != nil || started {
		return err
	}
	slot := filepath.Join(etc, ".wellboard-uci104")
	if !privateDir(slot) || write104(filepath.Join(slot, "installing"), []byte("apk104")) != nil || sync104(slot) != nil {
		return ErrSnapshot
	}
	return nil
}

func defaultsReady104(etc string) bool {
	started, err := defaultsStarted104(etc)
	return err == nil && clearDefaults104(etc) && (!started || verifyDefaults104(filepath.Join(etc, ".wellboard-uci104", "defaults")) == nil)
}

// apk --no-scripts does not suppress OpenWrt's next-boot uci-defaults pass.
func parkDefaults104(etc string) error {
	u, err := uciPaths104(etc)
	if err != nil {
		return err
	}
	from, to := filepath.Join(etc, "uci-defaults"), filepath.Join(u.slot, "defaults")
	if !privateDir(u.slot) || !privateDir(to) || !bootDir104(from) || !parked104(etc, u.slot) {
		return ErrAPKConfigConflict
	}
	for _, item := range defaults104 {
		src, dst := filepath.Join(from, item.name), filepath.Join(to, item.name)
		if _, err := os.Lstat(dst); err == nil {
			if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
				return ErrAPKConfigConflict
			}
		} else if errors.Is(err, os.ErrNotExist) {
			// Keep extracted scripts outside the boot scan, even if a later digest check fails.
			st, err := os.Lstat(src)
			if err != nil || !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
				return ErrAPKConfigConflict
			}
			if unix.Renameat2(unix.AT_FDCWD, src, unix.AT_FDCWD, dst, unix.RENAME_NOREPLACE) != nil {
				return ErrAPKConfigConflict
			}
			if errors.Join(sync104(to), sync104(from)) != nil {
				return ErrSnapshotPublished
			}
		} else {
			return ErrAPKConfigConflict
		}
	}
	if !clearDefaults104(etc) {
		return ErrAPKConfigConflict
	}
	return verifyDefaults104(to)
}

func verifyDefaults104(to string) error {
	if !privateDir(to) {
		return ErrSnapshot
	}
	for _, item := range defaults104 {
		f, err := os.OpenFile(filepath.Join(to, item.name), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return ErrAPKConfigConflict
		}
		st, err := f.Stat()
		if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 65536 || st.Sys().(*syscall.Stat_t).Nlink != 1 {
			f.Close()
			return ErrAPKConfigConflict
		}
		data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
		if f.Close() != nil || err != nil || int64(len(data)) != st.Size() || store.Digest(data) != item.digest {
			return ErrAPKConfigConflict
		}
	}
	return nil
}
