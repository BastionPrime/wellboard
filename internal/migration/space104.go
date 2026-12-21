package migration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
	"gopkg.in/yaml.v3"
)

var ErrUpgradeSpace104 = errors.New("insufficient or unavailable migration storage")

type footprint104 struct{ installed, entries int64 }

func (f *footprint104) add(raw []byte, pkg package104) error {
	var m candidateMetadata104
	if len(raw) == 0 || len(raw) > 1<<20 || yaml.Unmarshal(raw, &m) != nil || m.Info.Name != pkg.name || m.Info.Arch != pkg.arch || m.Info.Version != pkg.version || m.Info.Installed <= 0 || m.Info.Installed > 1<<30 || len(m.Paths) == 0 {
		return ErrAPKKit
	}
	entries := int64(len(m.Paths))
	var bytes int64
	for _, dir := range m.Paths {
		entries += int64(len(dir.Files))
		for _, file := range dir.Files {
			if file.Size < 0 || file.Size > 1<<30 {
				return ErrAPKKit
			}
			bytes += file.Size
		}
	}
	if entries == int64(len(m.Paths)) || f.entries+entries > 65536 {
		return ErrAPKKit
	}
	installed := max(bytes, m.Info.Installed)
	if installed > 1<<30-f.installed {
		return ErrAPKKit
	}
	f.installed += installed
	f.entries += entries
	return nil
}

func upgradeFootprint104(ctx context.Context, source, candidate string, legacy []package104) (footprint104, error) {
	var f footprint104
	for _, set := range []struct {
		dir      string
		packages []package104
	}{{candidate, candidatePackages104}, {source, legacy}} {
		for _, pkg := range set.packages {
			if strings.HasPrefix(pkg.name, "mihomo-") {
				continue
			}
			raw, err := runAPK104(ctx, []string{"adbdump", filepath.Join(set.dir, pkg.filename())})
			if err != nil || f.add(raw, pkg) != nil {
				return footprint104{}, ErrAPKKit
			}
		}
	}
	return f, nil
}

// The archive already exists when preparation starts. Keep both package sets
// in the budget: removing a lower-layer file need not free any overlay space.
const migrationData104 = (32 + 80 + 80 + 8) << 20 // staged profile, sources and pinned copies, history

func (f footprint104) fits(fs unix.Statfs_t, copyBytes int64) bool {
	need, ok := f.requiredBytes(int64(fs.Bsize), copyBytes)
	return ok && recoverySpace104(fs, need)
}

func (f footprint104) requiredBytes(block, copyBytes int64) (int64, bool) {
	if block < 512 || block > 65536 || f.installed <= 0 || f.installed > 1<<30 || f.entries <= 0 || f.entries > 65536 || copyBytes < 0 || copyBytes > 1<<30 {
		return 0, false
	}
	need := copyBytes + f.installed + migrationData104 + (f.entries+2048)*block
	return need, need <= 1<<30
}

func (report APKReport104) CheckSpace104(copyBytes int64) error {
	var fs unix.Statfs_t
	if unix.Statfs("/etc", &fs) != nil || !report.footprint.fits(fs, copyBytes) {
		return ErrUpgradeSpace104
	}
	return nil
}

type UpgradeBudget104 struct {
	Required  uint64 `json:"required_bytes"`
	Available uint64 `json:"available_bytes"`
}

func upgradeBudget104(fs unix.Statfs_t, footprint footprint104, copies int64) (UpgradeBudget104, error) {
	var budget UpgradeBudget104
	block := int64(fs.Bsize)
	if copies <= 0 || copies > 1<<30-maxArchive104 {
		return budget, ErrUpgradeSpace104
	}
	need, ok := footprint.requiredBytes(block, copies+maxArchive104)
	if !ok || uint64(fs.Bavail) > ^uint64(0)/uint64(block) {
		return budget, ErrUpgradeSpace104
	}
	budget.Required = uint64((need+recoveryMargin104)/block+1) * uint64(block)
	budget.Available = uint64(fs.Bavail) * uint64(block)
	if !recoverySpace104(fs, need) {
		return budget, ErrUpgradeSpace104
	}
	return budget, nil
}

func upgradeMounts104(root string) error {
	base, err := os.Lstat(root)
	if err != nil || !base.IsDir() {
		return ErrUpgradeSpace104
	}
	var first unix.Stat_t
	if unix.Stat(root, &first) != nil {
		return ErrUpgradeSpace104
	}
	for _, rel := range []string{"etc", "etc/config", "etc/init.d", "etc/rc.d", "etc/apk", "etc/wellboard", "lib/apk/db", "usr", "usr/bin", "usr/libexec", "usr/share", "www"} {
		path := filepath.Join(root, rel)
		var st unix.Stat_t
		var fs unix.Statfs_t
		if !bootDir104(path) || unix.Stat(path, &st) != nil || st.Dev != first.Dev || unix.Statfs(path, &fs) != nil || fs.Flags&(unix.ST_RDONLY|unix.ST_NOEXEC) != 0 {
			return ErrUpgradeSpace104
		}
	}
	return nil
}

func Preflight104(source, candidate string) (UpgradeBudget104, error) {
	var empty UpgradeBudget104
	if !candidateBound104() {
		return empty, ErrAPKKit
	}
	if _, err := uciPaths104("/etc"); err != nil {
		return empty, err
	}
	for _, path := range []string{Recovery104, systemTrial104().slot, "/etc/.wellboard-104", "/etc/.wellboard-backup104"} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			return empty, ErrRollbackExists
		}
	}
	if err := upgradeMounts104("/"); err != nil {
		return empty, err
	}
	if !originalInit104("/etc") || !clearDefaults104("/etc") {
		return empty, ErrAPKConfigConflict
	}
	if _, err := bootScan104("/etc/rc.d"); err != nil {
		return empty, err
	}
	old, err := collect104("/etc/wellboard")
	if err != nil {
		return empty, err
	}
	feeds, err := ReadNikkiSources104()
	if err != nil || feeds.merge(&old) != nil {
		return empty, ErrNikkiSources104
	}
	report, err := CheckUpgrade104(source, candidate)
	if err != nil {
		return empty, err
	}
	copies, err := report.recoveryCopies104(candidate)
	if err != nil {
		return empty, err
	}
	var fs unix.Statfs_t
	if unix.Statfs("/etc", &fs) != nil {
		return empty, ErrUpgradeSpace104
	}
	return upgradeBudget104(fs, report.footprint, copies)
}

func (report APKReport104) recoveryCopies104(candidate string) (int64, error) {
	size, err := candidateKit104(candidate)
	if err != nil {
		return 0, err
	}
	exe, err := os.Stat("/proc/self/exe")
	if err != nil || exe.Size() <= 0 || exe.Size() > 128<<20 {
		return 0, ErrAPKKit
	}
	return exe.Size() + report.Bytes + size + (3 << 20), nil
}
