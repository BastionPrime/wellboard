// Package profilecmd implements the stdin-only profile compiler.
package profilecmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/metacubex/mihomo/component/geodata"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/rules"
	"github.com/metacubex/mihomo/rules/common"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/migration"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
)

var errProtocol = contracts.ErrUnsupportedProtocol

type helper struct {
	current, vault, artifacts, leases string
	geo                               *requestGeo
}

func configureGeo(dir string) {
	log.SetLevel(log.SILENT)
	C.SetManagedGeoDir(dir)
	geodata.SetGeodataMode(true)
}

func Main(version string) {
	if len(os.Args) > 1 && os.Args[1] == trialSupervisorCommand {
		if runTrialSupervisor(os.Args[2:]) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == watchStopCommand {
		if len(os.Args) != 3 {
			os.Exit(1)
		}
		os.Exit(manualWatchExit(runManualStopWatch(os.Args[2])))
	}
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-install-preflight" {
		if len(os.Args) != 8 {
			os.Exit(1)
		}
		var stats manualCompileStats
		projection, err := manualInstallPreflight(os.Args[2], os.Args[3], os.Args[4], os.Args[5], os.Args[6], os.Args[7], &stats)
		if err != nil {
			code := "invalid_install_inventory"
			switch {
			case errors.Is(err, errManualBusy):
				code = "busy"
			case errors.Is(err, migration.ErrManualRefreshInterrupted):
				code = "backup_refresh_incomplete"
			case errors.Is(err, migration.ErrRollbackExists):
				code = "recovery_pending"
			case errors.Is(err, migration.ErrAPKSolver):
				code = "apk_unsupported"
			case errors.Is(err, migration.ErrAPKKit):
				code = "invalid_package_kit"
			case errors.Is(err, migration.ErrNikkiRules104):
				code = "invalid_import_routes"
			case errors.Is(err, migration.ErrNikkiSources104):
				code = "invalid_import_sources"
			case errors.Is(err, errManualNetwork):
				code = "network_unavailable_or_changed"
			case errors.Is(err, migration.ErrUpgradeSpace104):
				code = "backup_space_unavailable"
			case errors.Is(err, migration.ErrManualStopArchive):
				code = "archive_unverified"
			case errors.Is(err, migration.ErrManualTreeChanged), errors.Is(err, migration.ErrManualUCIChanged):
				code = "backup_source_changed"
			}
			reply := map[string]any{"error": code, "install_authorized": false}
			if code == "backup_source_changed" {
				switch {
				case errors.Is(err, migration.ErrManualUCIChanged):
					reply["reason"] = "uci_changed"
				case errors.Is(err, migration.ErrManualCacheChanged):
					reply["reason"] = "nikki_cache_only"
				default:
					reply["reason"] = "data_changed"
				}
			}
			if stats.Phase != "" {
				reply["compile"] = stats
			}
			if reason, index, total := migration.NikkiRouteDiagnostic(err); reason != "" && code == "invalid_import_routes" {
				reply["reason"], reply["rule"], reply["rule_count"] = reason, index, total
				if detail := migration.NikkiFallbackDiagnostic(err); detail != nil {
					reply["fallback"] = detail
				}
				if detail := migration.NikkiBuiltinDiagnostic(err); detail != nil {
					reply["builtin"] = detail
				}
			}
			_ = json.NewEncoder(os.Stdout).Encode(reply)
			os.Exit(1)
		}
		reply := map[string]any{"backup_id": os.Args[2], "inventory_only": true, "install_authorized": false}
		if projection.SelectedBranches != 0 {
			reply["projection"] = projection
			reply["compile"] = stats
		}
		_ = json.NewEncoder(os.Stdout).Encode(reply)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-backup" {
		expected, ok := parseManualBackupArgs(os.Args[2:])
		if !ok {
			os.Exit(1)
		}
		report, err := manualBackup(expected)
		if err != nil {
			code := "backup_failed"
			switch {
			case errors.Is(err, errManualBusy):
				code = "busy"
			case errors.Is(err, migration.ErrManualRefreshInterrupted):
				code = "backup_refresh_incomplete"
			case errors.Is(err, migration.ErrRollbackExists):
				code = "recovery_pending"
			case errors.Is(err, migration.ErrManualBackupUnconfirmed):
				code = "backup_unconfirmed"
			case errors.Is(err, migration.ErrManualTreeChanged), errors.Is(err, migration.ErrManualUCIChanged):
				code = "backup_source_changed"
			case errors.Is(err, migration.ErrUpgradeSpace104):
				code = "backup_space_unavailable"
			}
			response := map[string]any{"error": code, "install_authorized": false}
			if code == "backup_unconfirmed" && report.ID != "" {
				response["backup_id"] = report.ID
			}
			_ = json.NewEncoder(os.Stdout).Encode(response)
			os.Exit(1)
		}
		if json.NewEncoder(os.Stdout).Encode(report) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-recovery-preflight" {
		if len(os.Args) != 3 {
			os.Exit(1)
		}
		report, err := manualRecoveryPreflight(os.Args[2])
		if err != nil {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"error": manualPreflightCode(err), "install_authorized": false})
			os.Exit(1)
		}
		if json.NewEncoder(os.Stdout).Encode(report) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-journal-check" {
		if len(os.Args) != 3 {
			os.Exit(1)
		}
		report, err := migration.InspectManualJournal(os.Args[2])
		if err != nil || json.NewEncoder(os.Stdout).Encode(report) != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-stopped-check" {
		if len(os.Args) != 2 || manualServicesStopped() != nil {
			fmt.Println(`{"stopped_verified":false,"install_authorized":false}`)
			os.Exit(1)
		}
		fmt.Println(`{"stopped_verified":true,"install_authorized":false}`)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate-manual-candidate-check" {
		if len(os.Args) != 3 || migration.VerifyManualCandidateKit(os.Args[2]) != nil {
			os.Exit(1)
		}
		fmt.Println(`{"packages":4,"inventory_only":true,"install_authorized":false}`)
		return
	}
	if len(os.Args) == 2 && (os.Args[1] == "migrate104-start-allowed" || os.Args[1] == "migrate104-boot-allowed") {
		if !migrationStartAllowed104(os.Args[1] == "migrate104-boot-allowed") {
			os.Exit(1)
		}
		return
	}
	h := helper{current: "/etc/wellboard/sources", vault: "/etc/wellboard/profiles", artifacts: "/var/run/wellboard/artifacts", leases: lan.LeaseFile}
	configureGeo(h.current)
	if len(os.Args) > 1 && (os.Args[1] == "migrate104-switch" || os.Args[1] == "migrate104-revert" || strings.HasPrefix(os.Args[1], "migrate104-uci-") || strings.HasPrefix(os.Args[1], "migrate104-recovery-")) {
		os.Exit(h.runExchange(os.Args[1:], os.Stdin, os.Stdout))
	}
	if len(os.Args) > 1 && os.Args[1] == "migrate104-initial" {
		os.Exit(h.runInitial(os.Args[1:], os.Stdin, os.Stdout, inspectSetup, checkInitialNetwork))
	}
	if len(os.Args) == 3 && os.Args[1] == "setup" {
		if json.NewEncoder(os.Stdout).Encode(h.setup(os.Args[2], os.Stdin)) != nil {
			os.Exit(1)
		}
		return
	}
	err := model.ErrProfile
	if len(os.Args) == 5 && os.Args[1] == "transport" {
		err = transport(os.Stdin, os.Stdout, os.Args[2], os.Args[3], os.Args[4])
	} else if len(os.Args) == 2 {
		err = h.run(os.Args[1], os.Stdin, os.Stdout)
	}
	if err != nil {
		if errors.Is(err, errProtocol) {
			fmt.Fprintln(os.Stderr, errProtocol)
		} else {
			fmt.Fprintln(os.Stderr, "invalid profile, source or artifact")
		}
		os.Exit(1)
	}
}

func parseManualBackupArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return "", true
	}
	if len(args) == 1 {
		id, ok := strings.CutPrefix(args[0], "--refresh-cache=")
		if ok && validWatchID(id) {
			return id, true
		}
	}
	return "", false
}

func (h helper) run(op string, in io.Reader, out io.Writer) error {
	if op == "verify-rebind" || op == "verify-dhcp-return" {
		return h.verifyRebind(in, op == "verify-dhcp-return")
	}
	if op == "explain" {
		return h.explain(in, out)
	}
	if op != "resolve" {
		h.geo = new(requestGeo)
	}
	if op == "validate" {
		// Stage pins privately, never publish artifacts or change the live vault.
		dir, err := os.MkdirTemp("", "wb-validate-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		h.vault = dir
	}
	if op == "resolve" || op == "validate" {
		p, err := cli.ReadProfile(in)
		if err != nil {
			return err
		}
		pins, c, err := h.resolveProfile(p)
		if err != nil {
			return err
		}
		if op == "validate" {
			a, body, err := h.project(p, c, pins)
			if err != nil {
				return err
			}
			return h.check(a, body)
		}
		return json.NewEncoder(out).Encode(map[string]map[string]string{"sources": pins})
	}
	var plan apply.Plan
	data, err := io.ReadAll(io.LimitReader(in, 1<<20+1))
	if err != nil || len(data) > 1<<20 || (op != "probe" && op != "compile" && op != "dhcp-snapshot") || !model.StrictJSON(data, &plan) || plan.Sources == nil {
		return model.ErrProfile
	}
	p, err := cli.ReadProfile(bytes.NewReader(plan.Profile))
	if err != nil || len(p.RuleSources) > len(plan.Sources) {
		return model.ErrProfile
	}
	result, err := h.compile(p, plan)
	if err != nil {
		return err
	}
	a, body, err := h.project(p, result, plan.Sources)
	if err != nil {
		return err
	}
	if err = h.check(a, body); err != nil || op == "probe" {
		return err
	}
	if op == "dhcp-snapshot" {
		bindings := make(map[string]string)
		for id, device := range result.NetworkPlan.Bindings {
			if len(device.Addresses) > 1 {
				return model.ErrProfile
			}
			if len(device.Addresses) == 1 {
				bindings[id] = device.Addresses[0].String()
			}
		}
		return json.NewEncoder(out).Encode(map[string]any{"revision": a.Core.Revision, "sha256": a.Core.SHA256, "bindings": bindings})
	}
	if err = os.MkdirAll(h.artifacts, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(h.artifacts, ".profile-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(body)
	ce := f.Close()
	if err != nil {
		return err
	}
	if ce != nil {
		return ce
	}
	if err = os.Rename(f.Name(), filepath.Join(h.artifacts, a.Core.ConfigRef+".json")); err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(a)
}

func (h helper) compile(p model.Profile, plan apply.Plan) (routing.CompileResult, error) {
	previous := lan.Inventory{}
	for _, d := range p.Devices {
		previous[d.ID] = lan.Device{MACs: []string{d.MAC}}
	}
	r := lan.Reader{LeaseFile: h.leases}
	live, err := r.Discover(previous, nil)
	if err != nil {
		return routing.CompileResult{}, err
	}
	return h.compileInventory(p, plan, live)
}

func (h helper) compileInventory(p model.Profile, plan apply.Plan, live lan.Inventory) (routing.CompileResult, error) {
	s := routing.Sources{Servers: map[string]routing.Endpoint{}, Mesh: map[string]routing.Endpoint{}, Lists: map[string]routing.Expr{}}
	if err := h.categories(p, plan.Sources, &s); err != nil {
		return routing.CompileResult{}, err
	}
	for _, x := range p.RuleSources {
		list, err := h.pinned(plan.Sources[x.ID])
		if err != nil {
			return routing.CompileResult{}, err
		}
		s.Lists[x.ID] = list.Expression()
	}
	for _, x := range p.Servers {
		ep := routing.Endpoint{Available: !x.Disabled && !x.Missing}
		if !model.ManagedProtocol(x.Type) {
			ep.Available = false
			ep.Unsupported = x.Type
		}
		s.Servers[x.ID] = ep
	}
	for _, x := range p.MeshEndpoints {
		s.Mesh[x.ID] = routing.Endpoint{Available: true}
	}
	c := routing.CompileV0(plan.Profile, live, s)
	if len(c.Errors) > 0 {
		for _, msg := range c.Errors {
			if strings.HasSuffix(msg, " не поддерживается Core v0") {
				return c, errProtocol
			}
		}
		return c, model.ErrProfile
	}
	return c, nil
}

// The WB-03 wire objects are manifests, not the WB-04 in-memory IR.
type manifest struct {
	ProfileID string   `json:"profile_id"`
	Revision  uint64   `json:"revision"`
	ConfigRef string   `json:"config_ref"`
	SHA256    string   `json:"sha256"`
	RuleIDs   []string `json:"rule_ids"`
	SocketRef string   `json:"socket_ref"`
}
type deviceGuard struct {
	MAC  string `json:"mac"`
	IPv4 string `json:"ipv4,omitempty"`
}
type network struct {
	DeviceGuards []deviceGuard `json:"device_guards,omitempty"`
	Standalone   bool          `json:"standalone,omitempty"`
	ProfileID    string        `json:"profile_id"`
	Revision     uint64        `json:"revision"`
	MeshMode     string        `json:"mesh_mode"`
	Owned        uint32        `json:"owned_mask"`
	MWAN         uint32        `json:"mwan_mask"`
	Mesh         uint32        `json:"mesh_mask"`
	FailClosed   bool          `json:"fail_closed"`
	WAN          []string      `json:"wan_binding_ids"`
	Bypass       []string      `json:"bypass_rule_ids"`
}
type artifacts struct {
	Core    manifest
	Network network
}

func (h helper) project(p model.Profile, c routing.CompileResult, pins map[string]string) (artifacts, []byte, error) {
	body, err := h.artifact(p, c, pins)
	if err != nil {
		return artifacts{}, nil, err
	}
	digest := store.Digest(body)
	m := manifest{p.ID, p.Revision, digest, digest, []string{}, "core"}
	for i := range c.CoreConfig.Rules {
		m.RuleIDs = append(m.RuleIDs, c.RuleMap["core:"+strconv.Itoa(i)])
	}
	// Masks and mode from WB-02 plan.jq and plan-v0.json.
	n := network{Standalone: p.Standalone(), ProfileID: p.ID, Revision: p.Revision, MeshMode: "legacy_exact", Owned: 0xf0000, MWAN: 0x3f00, Mesh: 0xff, FailClosed: true, WAN: []string{}, Bypass: []string{}}
	for _, key := range c.Affected {
		id, ok := strings.CutPrefix(key, "device:")
		if !ok {
			continue
		}
		d, ok := c.NetworkPlan.Bindings[id]
		if !ok || len(d.MACs) != 1 || len(d.Addresses) > 1 {
			return artifacts{}, nil, model.ErrProfile
		}
		guard := deviceGuard{MAC: lan.Identity(d.MACs[0])}
		if guard.MAC == "" {
			return artifacts{}, nil, model.ErrProfile
		}
		if len(d.Addresses) == 1 {
			if !rebindIPv4(d.Addresses[0]) {
				return artifacts{}, nil, model.ErrProfile
			}
			guard.IPv4 = d.Addresses[0].String()
		}
		n.DeviceGuards = append(n.DeviceGuards, guard)
	}
	for _, w := range p.WanBindings {
		n.WAN = append(n.WAN, w.ID)
	}
	for _, r := range c.NetworkPlan.PreRouting {
		if r.SkipFakeIP && r.Action.Kind == routing.Bypass {
			n.Bypass = append(n.Bypass, r.RuleID)
		}
	}
	return artifacts{m, n}, body, nil
}

// Typed projection fixes the required keys and excludes additional properties.
// Mirror WB-01 DecodeManifest without importing the separate Core module.
func (h helper) check(a artifacts, body []byte) error {
	m, n := a.Core, a.Network
	var cfg coreArtifact
	if len(body) > 8<<20 || json.Unmarshal(body, &cfg) != nil || len(cfg.Rules) == 0 || len(cfg.Rules) != len(m.RuleIDs) || m.SHA256 != store.Digest(body) || m.ConfigRef != m.SHA256 || m.SocketRef != "core" || !model.ValidID(m.ProfileID) || m.Revision == 0 || m.Revision > 9007199254740991 || n.ProfileID != m.ProfileID || n.Revision != m.Revision || !n.FailClosed || n.WAN == nil || n.Bypass == nil || n.Owned != 983040 || n.MWAN != 16128 || n.Mesh != 255 || n.MeshMode != "legacy_exact" {
		return model.ErrProfile
	}
	var prepared *geodata.PreparedSnapshot
	if h.geo != nil {
		prepared = h.geo.prepared
		h.geo.prepared = nil
	}
	if cfg.Geo != nil || prepared != nil {
		finish, err := geodata.BeginPreparedSnapshot(h.vault, cfg.Geo, prepared)
		if err != nil {
			return err
		}
		defer finish()
	}
	for i, line := range cfg.Rules {
		typ, payload, target, params := common.ParseRulePayload(line, true)
		if cfg.Routes != nil && (len(cfg.Routes) != len(cfg.Rules) || cfg.Routes[i].ID != m.RuleIDs[i] || target != "DIRECT" && target != "REJECT" && cfg.Bindings[target].WAN == "") {
			return model.ErrProfile
		}
		if target == "" || (i == len(cfg.Rules)-1) != (typ == "MATCH") {
			return model.ErrProfile
		}
		if _, err := rules.ParseRule(typ, payload, target, params, nil); err != nil {
			return err
		}
	}
	for _, ids := range [][]string{m.RuleIDs, n.WAN, n.Bypass} {
		for _, id := range ids {
			if !model.ValidID(id) {
				return model.ErrProfile
			}
		}
	}
	return nil
}

func (h helper) resolveProfile(p model.Profile) (map[string]string, routing.CompileResult, error) {
	return h.timedResolveProfile(p, &manualCompileStats{})
}

func (h helper) timedResolveProfile(p model.Profile, stats *manualCompileStats) (map[string]string, routing.CompileResult, error) {
	var empty routing.CompileResult
	stats.Phase = "sources"
	begin := time.Now()
	pins, err := h.resolve(p)
	stats.Sources = time.Since(begin).Milliseconds()
	if err != nil {
		return nil, empty, err
	}
	raw, err := json.Marshal(p)
	if err != nil || len(raw) > 524288 {
		return nil, empty, model.ErrProfile
	}
	stats.Phase = "routing"
	begin = time.Now()
	c, err := h.compile(p, apply.Plan{Profile: raw, Sources: pins})
	stats.Routing = time.Since(begin).Milliseconds()
	if err != nil {
		return nil, empty, err
	}
	stats.Phase = "proxy_pins"
	begin = time.Now()
	err = h.pinProxies(p, pins, targets(c))
	stats.ProxyPins = time.Since(begin).Milliseconds()
	if err != nil {
		return nil, empty, err
	}
	return pins, c, nil
}
