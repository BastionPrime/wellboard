package migration

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

const Recovery104 = "/etc/.wellboard-recovery104"
const recoveryMargin104 = 8 << 20

type ServicePIDs104 struct {
	WellBoard, Nikki, NikkiSupervisor int
	NikkiPolicy, NikkiLAN             string
}

type serviceStatus104 struct {
	WellBoard   *bool  `json:"wellboard"`
	Nikki       *bool  `json:"nikki"`
	NikkiPolicy string `json:"nikki_policy,omitempty"`
	NikkiLAN    string `json:"nikki_lan,omitempty"`
}

func (p ServicePIDs104) status() (serviceStatus104, error) {
	if p.WellBoard < 0 || p.Nikki < 0 || p.NikkiSupervisor < 0 || p.WellBoard == 1 || p.Nikki == 1 || p.NikkiSupervisor == 1 || (p.Nikki == 0) != (p.NikkiSupervisor == 0) || p.WellBoard != 0 && (p.WellBoard == p.Nikki || p.WellBoard == p.NikkiSupervisor) {
		return serviceStatus104{}, ErrSnapshot
	}
	wb, nk := p.WellBoard != 0, p.Nikki != 0
	s := serviceStatus104{WellBoard: &wb, Nikki: &nk, NikkiPolicy: p.NikkiPolicy, NikkiLAN: p.NikkiLAN}
	if !s.valid() {
		return serviceStatus104{}, ErrSnapshot
	}
	return s, nil
}

func (s serviceStatus104) valid() bool {
	if s.Nikki == nil || s.WellBoard == nil {
		return false
	}
	if !*s.Nikki {
		return s.NikkiPolicy == "" && s.NikkiLAN == ""
	}
	if s.NikkiPolicy == "core-only" {
		return s.NikkiLAN == ""
	}
	_, err := hex.DecodeString(s.NikkiPolicy)
	return len(s.NikkiPolicy) == 64 && err == nil && (s.NikkiLAN == "router-only:" || validLAN104(s.NikkiLAN))
}

var lanDevice104 = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,14}$`)

func validLAN104(list string) bool {
	if len(list) == 0 || len(list) > 240 {
		return false
	}
	seen := map[string]bool{}
	for _, dev := range strings.Split(list, ",") {
		if dev == "lo" || !lanDevice104.MatchString(dev) || seen[dev] {
			return false
		}
		seen[dev] = true
	}
	return true
}

type recoveryRecord104 struct {
	Archive       string           `json:"archive,omitempty"`
	Services      serviceStatus104 `json:"services"`
	Retained      string           `json:"retained"`
	RetainedWorld string           `json:"retained_world"`
	Installed     string           `json:"installed"`
	Engine        string           `json:"engine"`
	Program       string           `json:"program"`
	World         string           `json:"world"`
	Arch          string           `json:"arch"`
}

func recoverySpace104(fs unix.Statfs_t, bytes int64) bool {
	if fs.Type == unix.TMPFS_MAGIC || fs.Type == unix.RAMFS_MAGIC || fs.Flags&(unix.ST_RDONLY|unix.ST_NOEXEC) != 0 || fs.Bsize <= 0 || bytes < 0 || bytes > 1<<30 {
		return false
	}
	return uint64(fs.Bavail) > uint64(bytes+recoveryMargin104)/uint64(fs.Bsize)
}

func copyRecovery104(src, dst string, limit int64, mode os.FileMode) (string, error) {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	if src == "/proc/self/exe" {
		flags = os.O_RDONLY
	}
	in, err := os.OpenFile(src, flags, 0)
	if err != nil {
		return "", ErrAPKKit
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || st.Sys().(*syscall.Stat_t).Nlink != 1 || st.Size() < 1 || st.Size() > limit {
		return "", ErrAPKKit
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return "", ErrAPKKit
	}
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, st.Size()+1))
	if err == nil {
		err = out.Sync()
	}
	if closeErr := out.Close(); err != nil || closeErr != nil || n != st.Size() {
		return "", ErrAPKKit
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func recoveryPackages104(engine string) []package104 {
	var pkgs []package104
	for _, pkg := range legacyPackages104 {
		if !strings.HasPrefix(pkg.name, "mihomo-") || pkg.name == engine {
			pkgs = append(pkgs, pkg)
		}
	}
	if len(pkgs) != 6 {
		return nil
	}
	return pkgs
}

func verifyRecovery104(dir string, running bool) error {
	kit := filepath.Join(dir, "kit")
	if !privateDir(dir) || !privateDir(kit) {
		return ErrAPKKit
	}
	raw, err := readLegacy(filepath.Join(dir, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || !record.Services.valid() {
		return ErrAPKKit
	}
	program := filepath.Join(dir, "profile")
	st, err := os.Lstat(program)
	if err != nil || st.Mode() != 0700 {
		return ErrAPKKit
	}
	if running {
		self, err := os.Stat("/proc/self/exe")
		if err != nil || !os.SameFile(st, self) {
			return ErrAPKKit
		}
	}
	if _, err = checkAPK104(program, record.Program); err != nil {
		return err
	}
	for name, want := range map[string]string{"world": record.World, "arch": record.Arch} {
		data, err := readLegacy(filepath.Join(dir, name), 1<<20, true)
		if err != nil || len(data) == 0 || store.Digest(data) != want {
			return ErrAPKKit
		}
	}
	pkgs := recoveryPackages104(record.Engine)
	entries, err := os.ReadDir(kit)
	if err != nil || len(pkgs) != 6 || len(entries) != 6 {
		return ErrAPKKit
	}
	for _, pkg := range pkgs {
		if _, err := checkAPK104(filepath.Join(kit, pkg.filename()), pkg.digest); err != nil {
			return err
		}
	}
	return nil
}

func VerifyRecovery104() error { return verifyRecovery104(Recovery104, true) }

func inventoryDigest104(root string) (string, error) {
	db, err := os.OpenFile(filepath.Join(root, "lib/apk/db/installed"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", ErrAPKInventory
	}
	defer db.Close()
	st, err := db.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < 1 || st.Size() > 32<<20 || st.Mode().Perm()&0022 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return "", ErrAPKInventory
	}
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(db, st.Size()+1))
	if err != nil || n != st.Size() {
		return "", ErrAPKInventory
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func checkRecoveryBaseline104(record recoveryRecord104) error {
	for name, want := range map[string]string{"world": record.World, "arch": record.Arch} {
		data, err := readLegacy(filepath.Join("/etc/apk", name), 1<<20, false)
		if err != nil || store.Digest(data) != want {
			return ErrAPKInventory
		}
	}
	digest, err := inventoryDigest104("/")
	if err != nil || digest != record.Installed {
		return ErrAPKInventory
	}
	return nil
}

func CheckRecoveryBaseline104() error {
	raw, err := readLegacy(filepath.Join(Recovery104, "receipt.json"), 1024, true)
	var record recoveryRecord104
	if err != nil || !model.StrictJSON(raw, &record) || !record.Services.valid() {
		return ErrAPKKit
	}
	return checkRecoveryBaseline104(record)
}

func PrepareRecovery104(source, candidate string, readServices func() (ServicePIDs104, error)) error {
	return prepareRecovery104(source, candidate, readServices, nil)
}

func prepareRecovery104(source, candidate string, readServices func() (ServicePIDs104, error), archive *archive104) error {
	if !candidateBound104() {
		return ErrAPKKit
	}
	const parent = "/etc"
	if _, err := uciPaths104(parent); err != nil {
		return err
	}
	if _, err := os.Lstat(Recovery104); !errors.Is(err, os.ErrNotExist) {
		return ErrRollbackExists
	}
	if readServices == nil {
		return ErrSnapshot
	}
	initial, err := readServices()
	if err != nil {
		return ErrSnapshot
	}
	services, err := initial.status()
	if err != nil {
		return err
	}
	report, err := CheckUpgrade104(source, candidate)
	if err != nil {
		return err
	}
	copies, err := report.recoveryCopies104(candidate)
	if err != nil {
		return err
	}
	reserve := copies
	if archive != nil {
		reserve += maxArchive104
	}
	if err := report.CheckSpace104(reserve); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(parent, ".recovery104-")
	if err != nil {
		return ErrAPKKit
	}
	defer func() {
		if tmp != "" {
			os.RemoveAll(tmp)
		}
	}()
	newKit := filepath.Join(tmp, "candidate")
	if os.Mkdir(newKit, 0700) != nil {
		return ErrAPKKit
	}
	for _, pkg := range candidatePackages104 {
		name := pkg.filename()
		digest, err := copyRecovery104(filepath.Join(candidate, name), filepath.Join(newKit, name), 128<<20, 0600)
		if err != nil || digest != pkg.digest {
			return ErrAPKKit
		}
	}
	if sync104(newKit) != nil {
		return ErrAPKKit
	}
	kit := filepath.Join(tmp, "kit")
	if os.Mkdir(kit, 0700) != nil {
		return ErrAPKKit
	}
	record := recoveryRecord104{Engine: report.Engine, Services: services}
	record.Installed, err = inventoryDigest104("/")
	if err != nil {
		return err
	}
	for name, target := range map[string]*string{"world": &record.World, "arch": &record.Arch} {
		data, err := readLegacy(filepath.Join(parent, "apk", name), 1<<20, false)
		if err != nil || write104(filepath.Join(tmp, name), data) != nil {
			return ErrAPKKit
		}
		*target = store.Digest(data)
	}
	if err := captureRetained104("/", &record); err != nil {
		return err
	}
	for _, pkg := range recoveryPackages104(report.Engine) {
		name := pkg.filename()
		digest, err := copyRecovery104(filepath.Join(source, name), filepath.Join(kit, name), 128<<20, 0600)
		if err != nil || digest != pkg.digest {
			return ErrAPKKit
		}
	}
	record.Program, err = copyRecovery104("/proc/self/exe", filepath.Join(tmp, "profile"), 128<<20, 0700)
	if err != nil {
		return err
	}
	if archive != nil {
		record.Archive, err = archive.stage(filepath.Join(parent, "wellboard"), tmp)
		if err != nil {
			return err
		}
	}
	data, err := json.Marshal(record)
	if err != nil || write104(filepath.Join(tmp, "receipt.json"), data) != nil || sync104(kit) != nil || sync104(tmp) != nil {
		return ErrAPKKit
	}
	if err := verifyRecovery104(tmp, false); err != nil {
		return err
	}
	if copied, err := report.recoveryCopies104(newKit); err != nil || copied != copies {
		return ErrAPKKit
	}
	check, err := CheckUpgrade104(kit, newKit)
	if err != nil || check != report {
		return ErrAPKKit
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(tmp, "profile"), "version")
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL=C"}
	if out, err := cmd.Output(); err != nil || len(strings.TrimSpace(string(out))) == 0 {
		return ErrAPKKit
	}
	if err := checkRecoveryBaseline104(record); err != nil {
		return err
	}
	if err := check.CheckSpace104(0); err != nil {
		return err
	}
	if err := checkArchive104(filepath.Join(parent, "wellboard"), tmp, record); err != nil {
		return err
	}
	if last, err := readServices(); err != nil || initial != last {
		return ErrSnapshot
	}
	if err := unix.Renameat2(unix.AT_FDCWD, tmp, unix.AT_FDCWD, Recovery104, unix.RENAME_NOREPLACE); err != nil {
		if errors.Is(err, unix.EEXIST) {
			return ErrRollbackExists
		}
		return ErrAPKKit
	}
	tmp = ""
	if sync104(parent) != nil {
		return ErrSnapshotPublished
	}
	return nil
}
