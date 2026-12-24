package migration

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

var ErrManualTreeChanged = errors.New("data changed during inventory")

type manualTreeEntry struct {
	Mode   os.FileMode
	Size   int64
	Digest string
}

type manualTree map[string]manualTreeEntry

const (
	manualTreeEntries = 4096
	manualTreeBytes   = 256 << 20
)

type ManualTreeReport struct {
	Files             int   `json:"files"`
	Directories       int   `json:"directories"`
	Bytes             int64 `json:"bytes"`
	ProfileFiles      int   `json:"profile_files"`
	SubscriptionFiles int   `json:"subscription_files"`
	HWIDFile          bool  `json:"hwid_file"`
	InventoryOnly     bool  `json:"inventory_only"`
	InstallAuthorized bool  `json:"install_authorized"`
}

func InspectManualData() (ManualTreeReport, error) { return inspectManualData("/etc") }

func inspectManualData(etc string) (ManualTreeReport, error) {
	var empty ManualTreeReport
	first, err := scanManualTree(etc)
	if err != nil {
		return empty, err
	}
	for _, name := range []string{"wellboard/state.json", "nikki/run/config.yaml"} {
		if first[name].Size <= 0 || !first[name].Mode.IsRegular() {
			return empty, ErrSnapshot
		}
	}
	second, err := scanManualTree(etc)
	if err != nil {
		return empty, err
	}
	if !maps.Equal(first, second) {
		return empty, ErrManualTreeChanged
	}
	report := ManualTreeReport{InventoryOnly: true}
	for path, item := range first {
		if item.Mode.IsDir() {
			report.Directories++
			continue
		}
		report.Files++
		report.Bytes += item.Size
		switch {
		case strings.HasPrefix(path, "nikki/profiles/"):
			report.ProfileFiles++
		case strings.HasPrefix(path, "nikki/subscriptions/"):
			report.SubscriptionFiles++
		case path == "wellboard/hwid":
			report.HWIDFile = true
		}
	}
	return report, nil
}

func scanManualTree(etc string) (manualTree, error) {
	if !manualUCIDir(etc) {
		return nil, ErrSnapshot
	}
	root, err := os.OpenFile(etc, os.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, ErrSnapshot
	}
	defer root.Close()
	entries := manualTree{}
	left := int64(manualTreeBytes)
	for _, name := range []string{"wellboard", "nikki"} {
		if err := entries.visit(root, name, name, &left); err != nil {
			return nil, err
		}
		if !entries[name].Mode.IsDir() {
			return nil, ErrSnapshot
		}
	}
	return entries, nil
}

func (tree manualTree) visit(parent *os.File, name, rel string, left *int64) error {
	if len(tree) >= manualTreeEntries || len(rel) > 1024 || strings.Count(rel, "/") > 24 || !utf8.ValidString(rel) || strings.ContainsAny(rel, "\r\n") || !filepath.IsLocal(rel) || filepath.Clean(rel) != rel {
		return ErrSnapshot
	}
	var before unix.Stat_t
	if unix.Fstatat(int(parent.Fd()), name, &before, unix.AT_SYMLINK_NOFOLLOW) != nil {
		return ErrSnapshot
	}
	kind := before.Mode & unix.S_IFMT
	if kind != unix.S_IFREG && kind != unix.S_IFDIR {
		return ErrSnapshot
	}
	fd, err := unix.Openat2(int(parent.Fd()), name, &unix.OpenHow{Flags: unix.O_RDONLY | unix.O_NOFOLLOW | unix.O_NONBLOCK | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_XDEV | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_BENEATH})
	if err != nil {
		return ErrSnapshot
	}
	f := os.NewFile(uintptr(fd), rel)
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ErrSnapshot
	}
	stat := st.Sys().(*syscall.Stat_t)
	if uint64(stat.Dev) != uint64(before.Dev) || stat.Ino != before.Ino || stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(os.Getegid()) || st.Mode().Perm()&0022 != 0 || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return ErrSnapshot
	}
	item := manualTreeEntry{Mode: st.Mode()}
	if st.IsDir() {
		if rel == "wellboard" && st.Mode().Perm() != 0700 {
			return ErrSnapshot
		}
		tree[rel] = item
		for {
			names, err := f.Readdirnames(64)
			if err == io.EOF {
				break
			}
			if err != nil {
				return ErrSnapshot
			}
			for _, child := range names {
				if err := tree.visit(f, child, rel+"/"+child, left); err != nil {
					return err
				}
			}
		}
	} else {
		if !st.Mode().IsRegular() || stat.Nlink != 1 || st.Size() < 0 || st.Size() > *left {
			return ErrSnapshot
		}
		hash := sha256.New()
		n, err := io.Copy(hash, io.LimitReader(f, st.Size()+1))
		if err != nil {
			return ErrSnapshot
		}
		if n != st.Size() {
			return ErrManualTreeChanged
		}
		*left -= n
		item.Size = n
		item.Digest = hex.EncodeToString(hash.Sum(nil))
		tree[rel] = item
	}
	var after unix.Stat_t
	if unix.Fstatat(int(parent.Fd()), name, &after, unix.AT_SYMLINK_NOFOLLOW) != nil || after.Dev != before.Dev || after.Ino != before.Ino || after.Ctim != before.Ctim {
		return ErrManualTreeChanged
	}
	return nil
}
