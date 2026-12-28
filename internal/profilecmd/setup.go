package profilecmd

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/wellboard/wellboard/internal/auth"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/store"
	"golang.org/x/sys/unix"
)

type setupInput struct {
	Session string `json:"ubus_rpc_session"`
	LAN     string `json:"lan"`
	WAN     string `json:"wan"`
	WAN2    string `json:"wan2,omitempty"`
}
type setupPreview struct {
	LAN      string `json:"lan"`
	WAN      string `json:"wan"`
	WAN2     string `json:"wan2,omitempty"`
	Port     int    `json:"port"`
	DNS      int    `json:"dns"`
	IPv6     bool   `json:"ipv6"`
	devices  [2]string
	links    [3]int
	defaults [2]manualDefault
	tables   [2]int
	mwan     bool

	idleDocker  bool
	dockerIndex int
	pendingWAN6 bool
}
type setupInterface struct {
	Name   string `json:"interface"`
	Device string `json:"l3_device"`
	Up     bool   `json:"up"`
}

var errSetupConflict = errors.New("setup conflict")

// Do not guess the role of arbitrary netifd interfaces.
func initialTopology(raw []byte) (setupPreview, error) {
	var dump struct {
		Interfaces []json.RawMessage `json:"interface"`
	}
	if json.Unmarshal(raw, &dump) != nil {
		return setupPreview{}, model.ErrProfile
	}
	type link struct {
		setupInterface
		Base string `json:"device"`
		wire json.RawMessage
	}
	links := map[string]link{}
	for _, entry := range dump.Interfaces {
		var l link
		if json.Unmarshal(entry, &l) != nil {
			return setupPreview{}, model.ErrProfile
		}
		if _, dup := links[l.Name]; dup {
			return setupPreview{}, errSetupConflict
		}
		switch l.Name {
		case "lan", "wan", "wan6", "wanb", "wanb6", "loopback", "docker":
		default:
			return setupPreview{}, errSetupConflict
		}
		l.wire = entry
		links[l.Name] = l
	}
	lan, wan := links["lan"], links["wan"]
	if !lan.Up || !wan.Up || !wanNamePattern.MatchString(lan.Device) || !wanNamePattern.MatchString(wan.Device) || lan.Device == wan.Device || lan.Device == "lo" || wan.Device == "lo" {
		return setupPreview{}, errSetupConflict
	}
	_, idleDocker := links["docker"]
	if idleDocker {
		if !inactiveSetupLink(links["docker"].wire, "docker", "docker0") {
			return setupPreview{}, errSetupConflict
		}
		for name, other := range links {
			if name != "docker" && (other.Device == "docker0" || other.Base == "docker0") {
				return setupPreview{}, errSetupConflict
			}
		}
	}
	pendingWAN6 := false
	if six, ok := links["wan6"]; ok && six.Device != wan.Device {
		if wan.Base != wan.Device || !inactiveSetupLink(six.wire, "wan6", wan.Device) {
			return setupPreview{}, errSetupConflict
		}
		pendingWAN6 = true
	}
	second, dual := links["wanb"]
	if dual && (!second.Up || !wanNamePattern.MatchString(second.Device) || second.Device == "lo" || second.Device == lan.Device || second.Device == wan.Device) {
		return setupPreview{}, errSetupConflict
	}
	if six, ok := links["wanb6"]; ok && (!dual || six.Device != second.Device) {
		return setupPreview{}, errSetupConflict
	}
	return setupPreview{
		LAN: lan.Device, WAN: wan.Name, WAN2: second.Name, Port: 7893, IPv6: true,
		devices: [2]string{wan.Device, second.Device}, tables: [2]int{11, 12},
		idleDocker: idleDocker, pendingWAN6: pendingWAN6,
	}, nil
}

// After boot procd may retain an empty registration for a disabled service.
func setupCoreIdle(raw []byte) bool {
	var services struct {
		Core struct {
			Instances struct{} `json:"instances"`
		} `json:"wellboard-core"`
	}
	return model.StrictJSON(raw, &services)
}

func inspectSetup(ctx context.Context) (setupPreview, error) {
	for key, want := range map[string]string{"main.enabled": "0", "core.enabled": "1", "main.plan": "/etc/wellboard/network.json", "main.baseline": "/etc/wellboard/baseline.json"} {
		b, e := exec.CommandContext(ctx, "/sbin/uci", "-q", "get", "wellboard."+key).Output()
		if e != nil || strings.TrimSpace(string(b)) != want {
			return setupPreview{}, errSetupConflict
		}
	}
	for _, args := range [][]string{{"-q", "changes", "wellboard"}, {"-q", "show", "wellboard.core"}} {
		b, e := exec.CommandContext(ctx, "/sbin/uci", args...).Output()
		if e != nil {
			return setupPreview{}, e
		}
		if args[1] == "changes" && len(b) > 0 || strings.Contains(string(b), "wellboard.core.profile=") {
			return setupPreview{}, errSetupConflict
		}
	}
	b, e := exec.CommandContext(ctx, "/bin/ubus", "call", "service", "list", `{"name":"wellboard-core"}`).Output()
	if e != nil {
		return setupPreview{}, e
	}
	if !setupCoreIdle(b) {
		return setupPreview{}, errSetupConflict
	}
	e = exec.CommandContext(ctx, "/bin/pidof", "wellboard", "wellboard-core").Run()
	if x, ok := e.(*exec.ExitError); !ok || x.ExitCode() != 1 {
		return setupPreview{}, errSetupConflict
	}
	return inspectTopology(ctx)
}

func inspectTopology(ctx context.Context) (setupPreview, error) {
	b, e := exec.CommandContext(ctx, "/bin/ubus", "call", "network.interface", "dump").Output()
	if e != nil {
		return setupPreview{}, e
	}
	preview, err := initialTopology(b)
	if err != nil {
		return setupPreview{}, err
	}
	if preview.idleDocker {
		preview.dockerIndex, err = idleDockerBridge("/sys/class/net/docker0")
		if err != nil {
			return setupPreview{}, err
		}
	}
	if _, err = os.Stat("/usr/sbin/mwan3"); errors.Is(err, os.ErrNotExist) {
		return preview, nil
	}
	if err != nil {
		return setupPreview{}, err
	}
	preview.tables, err = discoverMWAN(ctx, preview.devices)
	preview.mwan = err == nil
	return preview, err
}

func emptySetupDir(dir string) error {
	st, e := os.Lstat(dir)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return errSetupConflict
	}
	entries, e := os.ReadDir(dir)
	if e != nil || len(entries) != 0 {
		return errSetupConflict
	}
	return nil
}

func (h helper) initialFiles(preview setupPreview) (map[string]any, error) {
	p := model.Profile{ID: "initial", SchemaVersion: model.ProfileSchema, Revision: 1, DefaultAction: model.RouteAction{Kind: "DIRECT"}}
	return h.profileFiles(preview, p, nil)
}

type trialCapture struct {
	pins    map[string]string
	coreSHA string
}

func (h helper) profileFiles(preview setupPreview, p model.Profile, capture *trialCapture) (map[string]any, error) {
	return h.timedProfileFiles(preview, p, capture, &manualCompileStats{})
}

func (h helper) timedProfileFiles(preview setupPreview, p model.Profile, capture *trialCapture, stats *manualCompileStats) (map[string]any, error) {
	if preview.mwan && preview.WAN2 != "" {
		p.WanBindings = []model.WanBinding{
			{ID: preview.WAN, Interface: preview.devices[0], Strict: true},
			{ID: preview.WAN2, Interface: preview.devices[1], Strict: true},
		}
	}
	raw, e := json.Marshal(p)
	if e != nil || !model.StrictJSON(raw, &p) || p.Validate() != nil {
		return nil, model.ErrProfile
	}
	h.geo = new(requestGeo)
	pins, c, e := h.timedResolveProfile(p, stats)
	if e != nil {
		return nil, e
	}
	stats.Phase = "artifact"
	begin := time.Now()
	a, body, e := h.project(p, c, pins)
	stats.Artifact = time.Since(begin).Milliseconds()
	defer clear(body)
	if e != nil || !a.Network.Standalone {
		return nil, model.ErrProfile
	}
	stats.Phase = "rule_check"
	begin = time.Now()
	e = h.check(a, body)
	stats.RuleCheck = time.Since(begin).Milliseconds()
	if e != nil {
		return nil, model.ErrProfile
	}
	if capture != nil {
		if a.Core.Revision != 1 {
			return nil, model.ErrProfile
		}
		*capture = trialCapture{pins: pins, coreSHA: a.Core.SHA256}
	}
	site := map[string]any{"version": 1, "lan": []string{preview.LAN}, "mesh": []string{}, "meshFailClosedApproved": true, "wan1": map[string]any{"network": preview.WAN, "table": preview.tables[0]}, "wan2": nil, "port": preview.Port, "dns": preview.DNS, "ipv6": preview.IPv6, "bypass": map[string]string{}}
	if preview.WAN2 != "" {
		site["wan2"] = map[string]any{"network": preview.WAN2, "table": preview.tables[1]}
	}
	return map[string]any{"baseline.json": p, "network.json": a.Network, "network-site.json": site}, nil
}

func checkInitialNetwork(ctx context.Context, dir string) error {
	scratch, e := os.MkdirTemp("", "wb-preflight-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(scratch)
	cmd := exec.CommandContext(ctx, "/usr/share/wellboard/network", "check", filepath.Join(dir, "network.json"))
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "WB_RUN=" + scratch, "WB_SITE=" + filepath.Join(dir, "network-site.json")}
	return cmd.Run()
}

// Linux rename replaces an empty directory only. A concurrent writer, a prior
// profile or a failed preflight must never expose an incomplete set of files.
func publishInitial(dir string, files map[string]any, preflight func(string) error) error {
	if e := emptySetupDir(dir); e != nil {
		return e
	}
	parent, e := os.Open(filepath.Dir(dir))
	if e != nil {
		return e
	}
	defer parent.Close()
	stage, e := os.MkdirTemp(parent.Name(), ".wellboard-init-")
	if e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	if e = writeInitial(stage, files); e != nil {
		return e
	}
	if e = preflight(stage); e != nil {
		return e
	}
	if e = emptySetupDir(dir); e != nil {
		return e
	}
	if e = syscall.Rename(stage, dir); e != nil {
		return e
	}
	return parent.Sync()
}

func controlFailure(ctx context.Context, method string, err error) string {
	var exit *exec.ExitError
	if ctx.Err() != nil || !errors.As(err, &exit) {
		return "unavailable"
	}
	if method == "vpn_off" && exit.ExitCode() == 42 {
		return "runtime_conflict"
	}
	if method == "vpn_on" {
		switch exit.ExitCode() {
		case 43:
			return "nikki_not_idle"
		case 44:
			return "nikki_routes"
		case 45:
			return "nikki_device"
		case 46:
			return "nikki_check"
		}
	}
	return "unavailable"
}

const setupJobs = "/var/run/wellboard-setup"

type setupJob struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Error string `json:"failure,omitempty"`
}

func validSetupJob(id string) bool {
	b, err := hex.DecodeString(id)
	return err == nil && len(b) == 16 && hex.EncodeToString(b) == id
}

func setupLock(dir string) (*os.File, error) {
	return setupLockMode(dir, syscall.LOCK_EX)
}

func setupLockMode(dir string, mode int) (*os.File, error) {
	if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 {
		return nil, errSetupConflict
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), mode|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, err
	}
	return f, nil
}

// The global flock also covers preflight, before a new job exists. The OFD
// lock belongs to this job only and dies with the last copy of worker fd 3.
func startSetupJob(dir, method string, job setupJob, lock *os.File) error {
	if lock == nil || !validSetupJob(job.ID) || job.State != "running" || job.Error != "" {
		return errSetupConflict
	}
	if _, err := lock.WriteAt([]byte(job.ID), 0); err != nil {
		return err
	}
	if err := unix.FcntlFlock(lock.Fd(), unix.F_OFD_SETLK, &unix.Flock_t{Type: unix.F_WRLCK, Whence: io.SeekStart}); err != nil {
		return err
	}
	return saveSetupJob(dir, method, job)
}

func setupOwner(dir string) (string, error) {
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	query := unix.Flock_t{Type: unix.F_RDLCK, Whence: io.SeekStart}
	if err := unix.FcntlFlock(f.Fd(), unix.F_OFD_GETLK, &query); err != nil {
		return "", err
	}
	if query.Type == unix.F_UNLCK {
		return "", nil
	}
	var id [32]byte
	if query.Type != unix.F_WRLCK || query.Pid != -1 {
		return "", errSetupConflict
	}
	if _, err := f.ReadAt(id[:], 0); err != nil || !validSetupJob(string(id[:])) {
		return "", errSetupConflict
	}
	return string(id[:]), nil
}

func setupBootTime() (int64, error) {
	var ts unix.Timespec
	if unix.ClockGettime(unix.CLOCK_BOOTTIME, &ts) != nil || ts.Nano() <= 0 {
		return 0, errSetupConflict
	}
	return ts.Nano(), nil
}

const setupHistoryLimit = 8
const setupResultTTL = 5 * time.Minute

type setupJobEntry struct {
	Method   string   `json:"method"`
	Job      setupJob `json:"job"`
	Finished int64    `json:"finished_boottime_ns,omitempty"`
}

type setupJobRecord struct {
	setupJobEntry
	Previous []setupJobEntry `json:"previous,omitempty"`
}

func (entry setupJobEntry) completed(now int64) bool {
	age := now - entry.Finished
	return entry.Finished > 0 && now >= entry.Finished && age < int64(setupResultTTL) && (entry.Job.State == "done" && entry.Job.Error == "" || entry.Job.State == "failed" && entry.Job.Error != "")
}

func loadSetupRecord(dir string) (setupJobRecord, error) {
	f, err := os.OpenFile(filepath.Join(dir, "result"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return setupJobRecord{}, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Mode() != 0600 || st.Size() > 16384 {
		return setupJobRecord{}, errSetupConflict
	}
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	var record setupJobRecord
	if err != nil || len(data) > 16384 || !model.StrictJSON(data, &record) || len(record.Previous) > setupHistoryLimit {
		return setupJobRecord{}, errSetupConflict
	}
	return record, nil
}

func saveSetupJob(dir, method string, job setupJob) error {
	if (method != "vpn_on" && method != "vpn_off") || !validSetupJob(job.ID) {
		return errSetupConflict
	}
	now, err := setupBootTime()
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".result-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	record := setupJobRecord{setupJobEntry: setupJobEntry{Method: method, Job: job}}
	if job.State != "running" {
		record.Finished = now
		if !record.completed(now) {
			f.Close()
			return errSetupConflict
		}
	}
	if previous, e := loadSetupRecord(dir); e == nil {
		entries := append([]setupJobEntry{previous.setupJobEntry}, previous.Previous...)
		for _, entry := range entries {
			if len(record.Previous) == setupHistoryLimit {
				break
			}
			if entry.Job.ID != job.ID && entry.completed(now) {
				record.Previous = append(record.Previous, entry)
			}
		}
	}
	err = json.NewEncoder(f).Encode(record)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, "result"))
}

func pollSetupJob(dir, method, id string) any {
	fail := map[string]string{"error": "unavailable"}
	if !validSetupJob(id) || (method != "vpn_on" && method != "vpn_off") {
		return fail
	}
	lock, err := setupLockMode(dir, syscall.LOCK_SH)
	busy := errors.Is(err, syscall.EWOULDBLOCK)
	if err != nil && !busy {
		return fail
	}
	var owner string
	if lock != nil {
		defer lock.Close()
	} else {
		owner, err = setupOwner(dir)
		if err != nil {
			return fail
		}
	}
	record, err := loadSetupRecord(dir)
	if err != nil {
		return fail
	}
	now, err := setupBootTime()
	if err != nil {
		return fail
	}
	if record.Method == method && record.Job.ID == id {
		if owner == id && (record.Job.State == "running" && record.Finished == 0 && record.Job.Error == "" || record.completed(now)) {
			return setupJob{ID: id, State: "running"}
		}
		if record.completed(now) {
			return record.Job
		}
		return fail
	}
	for _, entry := range record.Previous {
		if entry.Method == method && entry.Job.ID == id && entry.completed(now) {
			return entry.Job
		}
	}
	return fail
}

func runSetupControl(method string, limit time.Duration) string {
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/etc/init.d/wellboard", method)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	cmd.WaitDelay = 2 * time.Second
	if method == "vpn_on" {
		cmd.WaitDelay = 10 * time.Second
	}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil && cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		}
		return controlFailure(ctx, method, err)
	}
	if ctx.Err() != nil {
		return "unavailable"
	}
	return ""
}

// Only the detached helper receives the locked descriptor; rpcd never exposes this method.
func setupWorker(dir, method string, lock *os.File, in io.Reader, run func() string) any {
	defer lock.Close()
	syscall.CloseOnExec(int(lock.Fd()))
	b, err := io.ReadAll(io.LimitReader(in, 33))
	id := string(b)
	if err != nil || !validSetupJob(id) {
		return nil
	}
	st, err := lock.Stat()
	want, e := os.Stat(filepath.Join(dir, "lock"))
	if err != nil || e != nil || !os.SameFile(st, want) || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		return nil
	}
	owner, err := setupOwner(dir)
	if err != nil || owner != id {
		return nil
	}
	record, err := loadSetupRecord(dir)
	if err != nil || record.Method != method || record.Job.ID != id || record.Job.State != "running" {
		return nil
	}
	job := record.Job
	job.Error = run()
	job.State = "done"
	if job.Error != "" {
		job.State = "failed"
	}
	_ = saveSetupJob(dir, method, job)
	return nil
}

func beginSetupJob(dir, method string, lock *os.File, executable string) any {
	fail := func() any { return map[string]string{"error": "unavailable"} }
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return fail()
	}
	job := setupJob{ID: hex.EncodeToString(token[:]), State: "running"}
	r, w, err := os.Pipe()
	if err != nil {
		return fail()
	}
	defer r.Close()
	_, err = io.WriteString(w, job.ID)
	w.Close()
	if err != nil {
		return fail()
	}
	if err := startSetupJob(dir, method, job, lock); err != nil {
		return fail()
	}
	cmd := exec.Command(executable, "setup", method+"_worker")
	cmd.Stdin = r
	cmd.ExtraFiles = []*os.File{lock}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// Nil stdout/stderr go to /dev/null, not the rpcd response pipe.
	if err := cmd.Start(); err != nil {
		job.State, job.Error = "failed", "unavailable"
		_ = saveSetupJob(dir, method, job)
		return fail()
	}
	_ = cmd.Process.Release()
	return job
}

func (h helper) setup(method string, in io.Reader) any {
	fail := func(code string) any { return map[string]string{"error": code} }
	if method == "vpn_on_worker" || method == "vpn_off_worker" {
		action := strings.TrimSuffix(method, "_worker")
		limit := 180 * time.Second
		if action == "vpn_off" {
			limit = 45 * time.Second
		}
		return setupWorker(setupJobs, action, os.NewFile(3, "setup-lock"), in, func() string { return runSetupControl(action, limit) })
	}
	b, e := io.ReadAll(io.LimitReader(in, 4097))
	if method == "vpn_on" || method == "vpn_off" {
		confirmation := "restore-routing"
		if method == "vpn_on" {
			confirmation = "apply-profile"
		}
		var control struct {
			Session string `json:"ubus_rpc_session"`
			Confirm string `json:"confirm"`
		}
		if e != nil || len(b) > 4096 || !model.StrictJSON(b, &control) {
			return fail("invalid")
		}
		id := strings.TrimPrefix(control.Confirm, "poll:")
		poll := strings.HasPrefix(control.Confirm, "poll:") && validSetupJob(id)
		if !poll && control.Confirm != confirmation {
			return fail("invalid")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		if !(auth.RPCD{}).AllowedSetup(ctx, control.Session, method) {
			return fail("forbidden")
		}
		if poll {
			return pollSetupJob(setupJobs, method, id)
		}
		lock, err := setupLock(setupJobs)
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return fail("busy")
		}
		if err != nil {
			return fail("unavailable")
		}
		defer lock.Close()
		journal, err := (store.Vault{Root: h.vault}).Read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail("unavailable")
		}
		if journal.Pending {
			return fail("busy")
		}
		return beginSetupJob(setupJobs, method, lock, "/usr/libexec/wellboard/profile")
	}
	var req setupInput
	if e != nil || len(b) > 4096 || !model.StrictJSON(b, &req) || (method != "create" && method != "preview") {
		return fail("invalid")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	allowed := func() bool { return (auth.RPCD{}).AllowedSetup(ctx, req.Session, method) }
	if !allowed() {
		return fail("forbidden")
	}
	dir := filepath.Dir(h.vault)
	if emptySetupDir(dir) != nil {
		return fail("conflict")
	}
	preview, e := inspectSetup(ctx)
	if e != nil {
		if errors.Is(e, errSetupConflict) {
			return fail("setup_conflict")
		}
		return fail("unavailable")
	}
	if method == "preview" {
		if req.LAN != "" || req.WAN != "" || req.WAN2 != "" {
			return fail("invalid")
		}
		return preview
	}
	if req.LAN == "" || req.WAN == "" {
		return fail("invalid")
	}
	if req.LAN != preview.LAN || req.WAN != preview.WAN || req.WAN2 != preview.WAN2 {
		return fail("conflict")
	}
	files, e := h.initialFiles(preview)
	if e != nil {
		return fail("invalid")
	}
	e = publishInitial(dir, files, func(stage string) error {
		if e := checkInitialNetwork(ctx, stage); e != nil {
			return e
		}
		again, e := inspectSetup(ctx)
		if e != nil || again != preview {
			return errSetupConflict
		}
		if !allowed() {
			return os.ErrPermission
		}
		return ctx.Err()
	})
	if errors.Is(e, errSetupConflict) || errors.Is(e, syscall.ENOTEMPTY) || errors.Is(e, syscall.EEXIST) {
		return fail("conflict")
	}
	if e == os.ErrPermission {
		return fail("forbidden")
	}
	if e != nil {
		return fail("unavailable")
	}
	return map[string]bool{"created": true}
}

func writeInitial(stage string, files map[string]any) error {
	for _, name := range []string{"baseline.json", "network.json", "network-site.json"} {
		f, e := os.OpenFile(filepath.Join(stage, name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		e = json.NewEncoder(f).Encode(files[name])
		if e == nil {
			e = f.Sync()
		}
		ce := f.Close()
		if e != nil {
			return e
		}
		if ce != nil {
			return ce
		}
	}
	d, e := os.Open(stage)
	if e != nil {
		return e
	}
	e = d.Sync()
	d.Close()
	if e != nil {
		return e
	}
	return nil
}
