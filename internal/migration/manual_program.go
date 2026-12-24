package migration

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const manualController = "usr/share/ucode/luci/controller/admin/wellboard.uc"
const manualInitTarget = "../init.d/wellboard"

var manualProgramFiles = map[string]os.FileMode{
	"usr/bin/wellboard": 0755, "usr/bin/wellboard-core": 0755,
	"etc/init.d/wellboard": 0755, "etc/init.d/wellboard-core": 0755,
	"usr/share/luci/menu.d/luci-app-wellboard.json": 0644,
	"usr/share/rpcd/acl.d/luci-app-wellboard.json":  0644,
	manualController: 0644,
}
var manualProgramDirs = []string{"usr/share/wellboard/templates", "www/luci-static/resources/view/wellboard", "www/wellboard"}
var manualProgramLinks = []string{"etc/rc.d/K10wellboard", "etc/rc.d/S99wellboard"}

// Legacy tar owners are metadata only. Never assign them to restored files.
func manualProgramOwner(name string, uid, gid int) bool {
	if uid == 0 && gid == 0 {
		return true
	}
	if name == "etc/init.d/wellboard" || name == "www/luci-static/resources/view/wellboard/redirect.js" {
		return uid == 999 && gid == 986
	}
	base := "usr/share/wellboard/templates"
	return (name == base || strings.HasPrefix(name, base+"/")) && uid == 1002 && gid == 1002
}

type manualProgramEntry struct {
	uid, gid uint32
	mode     os.FileMode
	data     *io.SectionReader
	digest   string
}
type manualProgram map[string]manualProgramEntry

func programDigest(in io.Reader, size int64) (string, error) {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(in, size+1))
	if err != nil || n != size {
		return "", ErrSnapshot
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func manualProgramPath(name string, mode os.FileMode) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || len(name) > 512 || strings.ContainsAny(name, "\x00\r\n\\") {
		return false
	}
	if expected, ok := manualProgramFiles[name]; ok {
		return mode == expected
	}
	for _, link := range manualProgramLinks {
		if name == link {
			return mode == os.ModeSymlink
		}
	}
	for i, base := range manualProgramDirs {
		if name != base && !strings.HasPrefix(name, base+"/") {
			continue
		}
		if mode.IsDir() {
			return mode == os.ModeDir|0755
		}
		if name == base || mode != 0644 && mode != 0755 {
			return false
		}
		if i == 0 {
			return strings.HasSuffix(name, ".yaml") || filepath.Base(name) == "README.md"
		}
		switch filepath.Ext(name) {
		case ".html", ".js", ".css", ".woff2":
			return true
		}
		return filepath.Base(name) == "LICENSE"
	}
	return false
}

func (m manualProgram) load(f *os.File, pin string, controller bool) error {
	st, err := f.Stat()
	if err != nil || st.Mode() != 0600 || st.Size() < 1024 || st.Size() > 256<<20 {
		return ErrSnapshot
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Uid != uint32(os.Geteuid()) || stat.Gid != uint32(os.Getegid()) || stat.Nlink != 1 {
		return ErrSnapshot
	}
	section := func() *io.SectionReader { return io.NewSectionReader(f, 0, st.Size()) }
	if got, err := programDigest(section(), st.Size()); err != nil || got != pin {
		return ErrSnapshot
	}
	src := section()
	tr := tar.NewReader(src)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil || len(m) >= 73 || !manualProgramOwner(strings.TrimSuffix(h.Name, "/"), h.Uid, h.Gid) || h.Size < 0 || h.Size > 192<<20 || h.Mode < 0 || h.Mode > 0777 || len(h.PAXRecords) > 0 {
			return ErrSnapshot
		}
		name := h.Name
		entry := manualProgramEntry{mode: os.FileMode(h.Mode), uid: uint32(h.Uid), gid: uint32(h.Gid)}
		switch h.Typeflag {
		case tar.TypeReg:
			if h.Linkname != "" {
				return ErrSnapshot
			}
			offset, err := src.Seek(0, io.SeekCurrent)
			if err != nil {
				return ErrSnapshot
			}
			entry.data = io.NewSectionReader(f, offset, h.Size)
			entry.digest, err = programDigest(tr, h.Size)
			if err != nil {
				return err
			}
		case tar.TypeDir:
			if h.Size != 0 || h.Linkname != "" {
				return ErrSnapshot
			}
			name = strings.TrimSuffix(name, "/")
			entry.mode |= os.ModeDir
		case tar.TypeSymlink:
			if h.Size != 0 || h.Linkname != manualInitTarget {
				return ErrSnapshot
			}
			entry.mode = os.ModeSymlink
		default:
			return ErrSnapshot
		}
		if _, ok := m[name]; ok || (name == manualController) != controller || !manualProgramPath(name, entry.mode) {
			return ErrSnapshot
		}
		m[name] = entry
	}
	after, err := f.Stat()
	if err != nil || after.Sys().(*syscall.Stat_t).Ctim != stat.Ctim {
		return ErrSnapshot
	}
	return nil
}

func (m manualProgram) order() ([]string, error) {
	if len(m) != 73 {
		return nil, ErrSnapshot
	}
	for name, mode := range manualProgramFiles {
		if m[name].mode != mode || m[name].data == nil || m[name].data.Size() == 0 {
			return nil, ErrSnapshot
		}
	}
	for _, name := range manualProgramLinks {
		if m[name].mode != os.ModeSymlink {
			return nil, ErrSnapshot
		}
	}
	for _, name := range manualProgramDirs {
		if !m[name].mode.IsDir() {
			return nil, ErrSnapshot
		}
	}
	dirCount := 0
	names := []string{}
	parents := map[string]bool{}
	for name, item := range m {
		if item.mode == os.ModeSymlink {
			continue
		}
		if item.mode.IsDir() {
			dirCount++
		}
		names = append(names, name)
		for path := filepath.Dir(name); path != "."; path = filepath.Dir(path) {
			if e, ok := m[path]; ok {
				if !e.mode.IsDir() {
					return nil, ErrSnapshot
				}
				continue
			}
			for _, base := range manualProgramDirs {
				if strings.HasPrefix(path, base+"/") {
					return nil, ErrSnapshot
				}
			}
			parents[path] = true
		}
	}
	if dirCount != 9 {
		return nil, ErrSnapshot
	}
	parents["etc/rc.d"] = true
	for dir := range parents {
		names = append(names, dir)
		m[dir] = manualProgramEntry{mode: os.ModeDir | 0755}
	}
	sort.Strings(names)
	return names, nil
}

func (entry manualProgramEntry) check(path string) (bool, error) {
	return entry.checkOwner(path, uint32(os.Geteuid()), uint32(os.Getegid()))
}
func (entry manualProgramEntry) checkOwner(path string, uid, gid uint32) (bool, error) {
	st, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, ErrAPKConfigConflict
	}
	stat := st.Sys().(*syscall.Stat_t)
	if stat.Uid != uid || stat.Gid != gid {
		return false, ErrAPKConfigConflict
	}
	if entry.mode == os.ModeSymlink {
		target, err := os.Readlink(path)
		if err != nil || target != manualInitTarget {
			return false, ErrAPKConfigConflict
		}
		return true, nil
	}
	if st.Mode() != entry.mode {
		return false, ErrAPKConfigConflict
	}
	if entry.mode.IsDir() {
		return true, nil
	}
	if stat.Nlink != 1 || st.Size() != entry.data.Size() {
		return false, ErrAPKConfigConflict
	}
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false, ErrAPKConfigConflict
	}
	defer f.Close()
	got, err := programDigest(f, st.Size())
	if err != nil || got != entry.digest {
		return false, ErrAPKConfigConflict
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, after) || stat.Ctim != after.Sys().(*syscall.Stat_t).Ctim {
		return false, ErrAPKConfigConflict
	}
	return true, nil
}

func (entry manualProgramEntry) publish(path, work string, stopped func() error) error {
	parent := filepath.Dir(path)
	if stopped() != nil || !bootDir104(parent) {
		return ErrSnapshot
	}
	exists, err := entry.check(path)
	if err != nil {
		return err
	}
	if !exists {
		if entry.mode == os.ModeSymlink {
			if os.Symlink(manualInitTarget, path) != nil {
				return ErrAPKConfigConflict
			}
		} else {
			// Stage outside the program trees. A crash must not leave a partial file
			// or a directory with umask-restricted permissions in the live payload.
			var tmp string
			if entry.mode.IsDir() {
				tmp, err = os.MkdirTemp(work, ".wb-program-*")
				if err != nil {
					return ErrSnapshot
				}
				defer os.Remove(tmp)
				if os.Chmod(tmp, entry.mode) != nil || sync104(tmp) != nil {
					return ErrSnapshot
				}
			} else {
				f, err := os.CreateTemp(work, ".wb-program-*")
				if err != nil {
					return ErrSnapshot
				}
				tmp = f.Name()
				defer os.Remove(tmp)
				got, err := programDigest(io.TeeReader(entry.data, f), entry.data.Size())
				ok := err == nil && got == entry.digest && f.Chmod(entry.mode) == nil && f.Sync() == nil
				if f.Close() != nil || !ok {
					return ErrSnapshot
				}
			}
			if stopped() != nil || !bootDir104(parent) || !privateDir(work) {
				return ErrSnapshot
			}
			if unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, path, unix.RENAME_NOREPLACE) != nil {
				return ErrAPKConfigConflict
			}
			if sync104(work) != nil {
				return ErrSnapshotPublished
			}
		}
	}
	if sync104(parent) != nil {
		return ErrSnapshotPublished
	}
	return nil
}

func checkManualProgramBoot(root string) error {
	dir := filepath.Join(root, "etc/rc.d")
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if !bootDir104(dir) {
		return ErrAPKConfigConflict
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ErrSnapshot
	}
	for _, e := range entries {
		name := e.Name()
		target, _ := os.Readlink(filepath.Join(dir, name))
		if !strings.Contains(name, "wellboard") && !strings.Contains(target, "wellboard") {
			continue
		}
		if (name != "K10wellboard" && name != "S99wellboard") || target != manualInitTarget {
			return ErrAPKConfigConflict
		}
	}
	return nil
}

// The caller holds the migration lock and supplies trusted pre-install pins.
// Run only after restoring the old packages, data and UCI, before starting services.
func returnManualProgram(root, backupDir, programSHA, controllerSHA string, stopped func() error) error {
	if stopped == nil || stopped() != nil || !bootDir104(root) || !privateDir(backupDir) {
		return ErrSnapshot
	}
	return withManualProgram(backupDir, programSHA, controllerSHA, func(m manualProgram, names []string) error {
		verify := func(complete bool) error { return m.verify(root, names, complete, false) }
		if err := verify(false); err != nil {
			return err
		}
		if err := checkManualProgramBoot(root); err != nil {
			return err
		}
		rootInfo, err := os.Stat(root)
		if err != nil {
			return ErrSnapshot
		}
		workInfo, err := os.Stat(backupDir)
		if err != nil || rootInfo.Sys().(*syscall.Stat_t).Dev != workInfo.Sys().(*syscall.Stat_t).Dev {
			return ErrSnapshot
		}
		active := false
		for _, name := range manualProgramLinks {
			exists, err := m[name].check(filepath.Join(root, name))
			if err != nil {
				return err
			}
			active = active || exists
		}
		if active {
			if err := verify(true); err != nil {
				return err
			}
		}
		for _, name := range names {
			if err := m[name].publish(filepath.Join(root, name), backupDir, stopped); err != nil {
				return err
			}
		}
		if err := verify(true); err != nil {
			return err
		}
		for _, name := range manualProgramLinks {
			if err := checkManualProgramBoot(root); err != nil {
				return err
			}
			if err := m[name].publish(filepath.Join(root, name), backupDir, stopped); err != nil {
				return err
			}
		}
		for _, name := range manualProgramLinks {
			if exists, err := m[name].check(filepath.Join(root, name)); err != nil || !exists {
				return ErrAPKConfigConflict
			}
		}
		if err := checkManualProgramBoot(root); err != nil {
			return err
		}
		return stopped()
	})
}

func withManualProgram(backupDir, programSHA, controllerSHA string, run func(manualProgram, []string) error) error {
	if !privateDir(backupDir) {
		return ErrSnapshot
	}
	m := manualProgram{}
	for _, part := range []struct{ name, pin string }{{"program.tar", programSHA}, {"controller.tar", controllerSHA}} {
		f, err := os.OpenFile(filepath.Join(backupDir, part.name), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
		if err != nil {
			return ErrSnapshot
		}
		defer f.Close()
		if err := m.load(f, part.pin, part.name == "controller.tar"); err != nil {
			return err
		}
	}
	names, err := m.order()
	if err != nil {
		return err
	}
	return run(m, names)
}

func (m manualProgram) verify(root string, names []string, complete, original bool) error {
	for _, name := range names {
		entry := m[name]
		uid, gid := uint32(os.Geteuid()), uint32(os.Getegid())
		if original && (entry.uid != 0 || entry.gid != 0) {
			uid, gid = entry.uid, entry.gid
		}
		exists, err := entry.checkOwner(filepath.Join(root, name), uid, gid)
		if err != nil {
			return err
		}
		if complete && !exists {
			return ErrSnapshot
		}
	}
	for _, dir := range manualProgramDirs {
		path := filepath.Join(root, dir)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err := filepath.WalkDir(path, func(p string, entry os.DirEntry, err error) error {
			name, e := filepath.Rel(root, p)
			if err != nil || e != nil {
				return ErrSnapshot
			}
			if _, ok := m[name]; !ok {
				return ErrAPKConfigConflict
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

type ManualProgramReport struct {
	Files             int  `json:"files"`
	Directories       int  `json:"directories"`
	Links             int  `json:"links"`
	LegacyOwners      int  `json:"legacy_owners"`
	InventoryOnly     bool `json:"inventory_only"`
	InstallAuthorized bool `json:"install_authorized"`
}

func InspectManualProgram(backupDir, programSHA, controllerSHA string) (ManualProgramReport, error) {
	if os.Geteuid() != 0 || filepath.Dir(backupDir) != "/root" || !strings.HasPrefix(filepath.Base(backupDir), "wb-") || filepath.Clean(backupDir) != backupDir {
		return ManualProgramReport{}, ErrSnapshot
	}
	return inspectManualProgram("/", backupDir, programSHA, controllerSHA)
}

func inspectManualProgram(root, backupDir, programSHA, controllerSHA string) (ManualProgramReport, error) {
	var report ManualProgramReport
	if !bootDir104(root) {
		return report, ErrSnapshot
	}
	err := withManualProgram(backupDir, programSHA, controllerSHA, func(m manualProgram, names []string) error {
		if err := m.verify(root, names, true, true); err != nil {
			return err
		}
		if err := checkManualProgramBoot(root); err != nil {
			return err
		}
		for _, link := range manualProgramLinks {
			if ok, err := m[link].check(filepath.Join(root, link)); err != nil || !ok {
				return ErrAPKConfigConflict
			}
			report.Links++
		}
		for name, item := range m {
			if item.uid != 0 || item.gid != 0 {
				report.LegacyOwners++
			}
			if item.data != nil {
				report.Files++
			}
			for _, base := range manualProgramDirs {
				if item.mode.IsDir() && (name == base || strings.HasPrefix(name, base+"/")) {
					report.Directories++
				}
			}
		}
		report.InventoryOnly = true
		return nil
	})
	if err != nil {
		return ManualProgramReport{}, err
	}
	return report, nil
}
