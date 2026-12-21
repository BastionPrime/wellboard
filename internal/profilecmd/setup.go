package profilecmd

import (
	"context"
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
)

type setupInput struct {
	Session string `json:"ubus_rpc_session"`
	LAN     string `json:"lan"`
	WAN     string `json:"wan"`
	WAN2    string `json:"wan2,omitempty"`
}
type setupPreview struct {
	LAN     string `json:"lan"`
	WAN     string `json:"wan"`
	WAN2    string `json:"wan2,omitempty"`
	Port    int    `json:"port"`
	DNS     int    `json:"dns"`
	IPv6    bool   `json:"ipv6"`
	devices [2]string
	tables  [2]int
	mwan    bool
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
		Interfaces []setupInterface `json:"interface"`
	}
	if json.Unmarshal(raw, &dump) != nil {
		return setupPreview{}, model.ErrProfile
	}
	links := map[string]setupInterface{}
	for _, l := range dump.Interfaces {
		if _, dup := links[l.Name]; dup {
			return setupPreview{}, errSetupConflict
		}
		switch l.Name {
		case "lan", "wan", "wan6", "wanb", "wanb6", "loopback":
		default:
			return setupPreview{}, errSetupConflict
		}
		links[l.Name] = l
	}
	lan, wan := links["lan"], links["wan"]
	if !lan.Up || !wan.Up || !wanNamePattern.MatchString(lan.Device) || !wanNamePattern.MatchString(wan.Device) || lan.Device == wan.Device || lan.Device == "lo" || wan.Device == "lo" {
		return setupPreview{}, errSetupConflict
	}
	if six, ok := links["wan6"]; ok && six.Device != wan.Device {
		return setupPreview{}, errSetupConflict
	}
	second, dual := links["wanb"]
	if dual && (!second.Up || !wanNamePattern.MatchString(second.Device) || second.Device == "lo" || second.Device == lan.Device || second.Device == wan.Device) {
		return setupPreview{}, errSetupConflict
	}
	if six, ok := links["wanb6"]; ok && (!dual || six.Device != second.Device) {
		return setupPreview{}, errSetupConflict
	}
	return setupPreview{LAN: lan.Device, WAN: wan.Name, WAN2: second.Name, Port: 7893, IPv6: true, devices: [2]string{wan.Device, second.Device}, tables: [2]int{11, 12}}, nil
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
	b, e = exec.CommandContext(ctx, "/bin/ubus", "call", "network.interface", "dump").Output()
	if e != nil {
		return setupPreview{}, e
	}
	preview, err := initialTopology(b)
	if err != nil {
		return setupPreview{}, err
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
	return h.profileFiles(preview, p)
}

func (h helper) profileFiles(preview setupPreview, p model.Profile) (map[string]any, error) {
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
	pins, c, e := h.resolveProfile(p)
	if e != nil {
		return nil, e
	}
	a, body, e := h.project(p, c, pins)
	if e != nil || !a.Network.Standalone || h.check(a, body) != nil {
		return nil, model.ErrProfile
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

func (h helper) setup(method string, in io.Reader) any {
	fail := func(code string) any { return map[string]string{"error": code} }
	b, e := io.ReadAll(io.LimitReader(in, 4097))
	if method == "vpn_on" || method == "vpn_off" {
		confirmation, result, limit := "restore-routing", "stopped", 12*time.Second
		if method == "vpn_on" {
			confirmation, result, limit = "apply-profile", "started", 22*time.Second
		}
		var control struct {
			Session string `json:"ubus_rpc_session"`
			Confirm string `json:"confirm"`
		}
		if e != nil || len(b) > 4096 || !model.StrictJSON(b, &control) || control.Confirm != confirmation {
			return fail("invalid")
		}
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		if !(auth.RPCD{}).AllowedSetup(ctx, control.Session, method) {
			return fail("forbidden")
		}
		journal, err := (store.Vault{Root: h.vault}).Read()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return fail("unavailable")
		}
		if journal.Pending {
			return fail("busy")
		}
		cmd := exec.CommandContext(ctx, "/etc/init.d/wellboard", method)
		// A timed-out shell must not leave a child waiting to remove routes.
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
		cmd.WaitDelay = 2 * time.Second
		if err := cmd.Run(); err != nil {
			return fail(controlFailure(ctx, method, err))
		}
		return map[string]bool{result: true}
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
