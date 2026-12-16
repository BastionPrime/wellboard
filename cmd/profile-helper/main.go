// Command profile-helper is the stdin-only compiler for wellboard-v0.
package main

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

	"github.com/metacubex/mihomo/component/geodata"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
	"github.com/metacubex/mihomo/rules"
	"github.com/metacubex/mihomo/rules/common"
	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	"github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
	"github.com/wellboard/wellboard/internal/store"
)

var version = "dev"
var errSS = contracts.ErrUnsupportedSS

type helper struct{ current, vault, artifacts, leases string }

func configureGeo(dir string) {
	log.SetLevel(log.SILENT)
	C.SetManagedGeoDir(dir)
	geodata.SetGeodataMode(true)
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	h := helper{"/etc/wellboard/sources", "/etc/wellboard/profiles", "/var/run/wellboard/artifacts", lan.LeaseFile}
	configureGeo(h.current)
	err := model.ErrProfile
	if len(os.Args) == 5 && os.Args[1] == "transport" {
		err = transport(os.Stdin, os.Stdout, os.Args[2], os.Args[3], os.Args[4])
	} else if len(os.Args) == 2 {
		err = h.run(os.Args[1], os.Stdin, os.Stdout)
	}
	if err != nil {
		if errors.Is(err, errSS) {
			fmt.Fprintln(os.Stderr, errSS)
		} else {
			fmt.Fprintln(os.Stderr, "invalid profile, source or artifact")
		}
		os.Exit(1)
	}
}

func (h helper) run(op string, in io.Reader, out io.Writer) error {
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
		pins, err := h.resolve(p)
		if err != nil {
			return err
		}
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		c, err := h.compile(p, apply.Plan{Profile: raw, Sources: pins})
		if err != nil {
			return err
		}
		if err := h.pinProxies(p, pins, targets(c)); err != nil {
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
	if err != nil || len(data) > 1<<20 || (op != "probe" && op != "compile") || !model.StrictJSON(data, &plan) || plan.Sources == nil {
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
	s := routing.Sources{Servers: map[string]routing.Endpoint{}, Mesh: map[string]routing.Endpoint{}, Groups: map[string]routing.Pool{}, Lists: map[string]routing.Expr{}}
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
		ep := routing.Endpoint{Available: !x.Disabled}
		if x.Type != "vless" && x.Type != "hysteria2" {
			ep.Available = false
			ep.Unsupported = x.Type
		}
		s.Servers[x.ID] = ep
	}
	for _, x := range p.MeshEndpoints {
		s.Mesh[x.ID] = routing.Endpoint{Available: true}
	}
	for _, g := range p.ServerGroups {
		if g.Strategy == "ordered" || g.Strategy == "fallback" {
			s.Groups[g.ID] = routing.Pool{Ordered: true}
		}
	}
	previous := lan.Inventory{}
	for _, d := range p.Devices {
		previous[d.ID] = lan.Device{MACs: []string{d.MAC}}
	}
	r := lan.Reader{LeaseFile: h.leases}
	live, err := r.Discover(previous, nil)
	if err != nil {
		return routing.CompileResult{}, err
	}
	c := routing.CompileV0(plan.Profile, live, s)
	if len(c.Errors) > 0 {
		for _, msg := range c.Errors {
			if strings.HasSuffix(msg, ": "+errSS.Error()) {
				return c, errSS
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
type network struct {
	Standalone bool     `json:"standalone,omitempty"`
	ProfileID  string   `json:"profile_id"`
	Revision   uint64   `json:"revision"`
	MeshMode   string   `json:"mesh_mode"`
	Owned      uint32   `json:"owned_mask"`
	MWAN       uint32   `json:"mwan_mask"`
	Mesh       uint32   `json:"mesh_mask"`
	FailClosed bool     `json:"fail_closed"`
	WAN        []string `json:"wan_binding_ids"`
	Bypass     []string `json:"bypass_rule_ids"`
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
	n := network{p.Standalone(), p.ID, p.Revision, "legacy_exact", 0xf0000, 0x3f00, 0xff, true, []string{}, []string{}}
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
	if cfg.Geo != nil {
		finish, err := geodata.BeginSnapshot(h.vault, cfg.Geo)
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
