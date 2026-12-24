package migration

import (
	"context"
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
	return readNikkiSources104(filepath.Join(dir, "nikki"), func(_ context.Context) ([]nikki.SubscriptionEntry, error) {
		entries, n, err := nikki.OfflineSubscriptionEntries(ctx, dir)
		if count != nil && err == nil {
			*count = n
		}
		return entries, err
	})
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
