package migration

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/wellboard/wellboard/internal/nikki"
	"golang.org/x/sys/unix"
)

func readManualSources(ctx context.Context, root string) (NikkiSources104, error) {
	return readManualSourcesCount(ctx, root, nil)
}

func readManualSourcesCount(ctx context.Context, root string, count *int) (NikkiSources104, error) {
	dir := filepath.Join(root, "config")
	if !privateDir(root) || !privateDir(dir) || root == "/etc" {
		return NikkiSources104{}, ErrNikkiSources104
	}
	var sections int
	sources, err := readNikkiSources104(filepath.Join(dir, "nikki"), func(_ context.Context) ([]nikki.SubscriptionEntry, error) {
		entries, n, omitted, err := nikki.ReadManualSubscriptionEntries(ctx, dir)
		if err != nil || (omitted && !manualFactorySourceCacheAbsent(root)) {
			return nil, ErrNikkiSources104
		}
		sections = n
		return entries, nil
	})
	if err != nil {
		return NikkiSources104{}, err
	}
	if count != nil {
		*count = sections
	}
	return sources, nil
}

func manualFactorySourceCacheAbsent(root string) bool {
	flags := unix.O_PATH | unix.O_DIRECTORY | unix.O_CLOEXEC
	fd, err := unix.Openat2(unix.AT_FDCWD, root, &unix.OpenHow{Flags: uint64(flags), Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	if !manualFactorySourceCacheDir(fd) {
		return false
	}
	nikkiDir, err := unix.Openat(fd, "nikki", flags|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err == unix.ENOENT
	}
	defer unix.Close(nikkiDir)
	if !manualFactorySourceCacheDir(nikkiDir) {
		return false
	}
	cacheDir, err := unix.Openat(nikkiDir, "subscriptions", flags|unix.O_NOFOLLOW, 0)
	if err != nil {
		return err == unix.ENOENT
	}
	defer unix.Close(cacheDir)
	var st unix.Stat_t
	return manualFactorySourceCacheDir(cacheDir) && unix.Fstatat(cacheDir, "subscription.yaml", &st, unix.AT_SYMLINK_NOFOLLOW) == unix.ENOENT
}

func manualFactorySourceCacheDir(fd int) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && st.Uid == uint32(os.Geteuid()) && st.Mode&0022 == 0
}

type ManualSourcesReport struct {
	Sections          int  `json:"sections"`
	Subscriptions     int  `json:"subscriptions"`
	InventoryOnly     bool `json:"inventory_only"`
	InstallAuthorized bool `json:"install_authorized"`
}

func InspectManualSources(scratch string) (ManualSourcesReport, error) {
	var fs unix.Statfs_t
	if !privateDir(scratch) || filepath.Dir(scratch) != "/tmp" || !strings.HasPrefix(filepath.Base(scratch), "wb-restore-") || unix.Statfs(scratch, &fs) != nil || fs.Type != unix.TMPFS_MAGIC {
		return ManualSourcesReport{}, ErrNikkiSources104
	}
	var count int
	sources, err := readManualSourcesCount(context.Background(), filepath.Join(scratch, "restored"), &count)
	if err != nil {
		return ManualSourcesReport{}, err
	}
	return ManualSourcesReport{Sections: count, Subscriptions: len(sources.urls), InventoryOnly: true}, nil
}
