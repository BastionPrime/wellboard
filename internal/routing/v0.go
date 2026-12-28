package routing

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wellboard/wellboard/internal/lan"
	"github.com/wellboard/wellboard/internal/model"
)

type wireFailure struct {
	Kind, Final string
	Target      string `json:"target_id"`
	Targets     []string
}

type wireAction struct {
	Kind   string
	Target *string `json:"target_id"`
}

type wireProfile struct {
	Version      int `json:"schema_version"`
	ID           string
	Revision     uint64
	Devices      []struct{ ID, MAC string }
	DeviceGroups []struct {
		ID      string
		Devices []string `json:"device_ids"`
	} `json:"device_groups"`
	WANs          []struct{ ID, Interface string } `json:"wan_bindings"`
	Subscriptions []struct {
		ID          string
		Enabled     bool
		Unavailable string
	}
	Servers []struct {
		Subscription string `json:"subscription_id"`
		ID           string
		Disabled     bool
		Missing      bool
		Binding      string `json:"wan_binding_id"`
	}
	Groups []struct {
		ID, Strategy   string
		Members        []string        `json:"server_ids"`
		Selected       string          `json:"selected_id"`
		SubscriptionID string          `json:"subscription_id"`
		Tag            string          `json:"tag"`
		HealthCheck    json.RawMessage `json:"health_check"`
	} `json:"server_groups"`
	Services []struct {
		ID             string
		Domains, CIDRs []string
		Ports          []uint16
		Lists          []string `json:"rule_source_ids"`
	}
	Default        wireAction   `json:"default_action"`
	DefaultFailure *wireFailure `json:"default_failover"`
	Geography      []struct {
		ID        string
		Countries map[string]wireAction
		Default   wireAction
	}
	Mesh  []struct{ ID, Interface string } `json:"mesh_endpoints"`
	Rules []struct {
		ID                 string
		Priority           int
		Enabled, Exception bool
		Devices            []string `json:"device_ids"`
		Groups             []string `json:"device_group_ids"`
		Services           []string `json:"service_ids"`
		Condition          *Expr
		Action             wireAction
		Failure            wireFailure
	}
}

func (a wireAction) lower(s Sources) (Action, error) {
	out := Action{Kind: a.Kind}
	if a.Target != nil {
		out.Target = *a.Target
	}
	ok := false
	switch a.Kind {
	case GeoAuto:
		_, ok = s.Geo[out.Target]
	case Mesh:
		_, ok = s.Mesh[out.Target]
	case Server:
		_, ok = s.Servers[out.Target]
	case Group:
		_, ok = s.Groups[out.Target]
	case Direct, Block, Bypass:
		if a.Target == nil {
			return out, nil
		}
	}
	if !ok || out.Target == "" {
		return out, fmt.Errorf("invalid %s target_id %q", a.Kind, out.Target)
	}
	return out, nil
}

func (f wireFailure) lower(a Action, s Sources) ([]Action, error) {
	if s.healthCheck(a) != "" && (f.Kind != Block || f.Target != "" || f.Targets != nil || f.Final != "") {
		return nil, fmt.Errorf("checked group requires terminal BLOCK")
	}
	var chain []Action
	terminal := f.Kind
	if f.Kind == "FALLBACK" {
		targets := f.Targets
		if f.Target != "" && targets == nil {
			targets = []string{f.Target}
		} else if f.Target != "" || len(targets) == 0 {
			return nil, fmt.Errorf("invalid fallback targets")
		}
		for _, id := range targets {
			kind := Server
			if _, ok := s.Groups[id]; ok {
				kind = Group
			}
			candidate := Action{kind, id}
			if s.healthCheck(candidate) != "" {
				return nil, fmt.Errorf("checked group cannot be a fallback target")
			}
			chain = append(chain, candidate)
		}
		terminal = f.Final
	}
	if terminal != Block && terminal != Direct {
		return nil, fmt.Errorf("invalid failure")
	}
	if a.Kind == Bypass || a.Kind == Direct || a.Kind == Block {
		return nil, nil
	}
	return append(chain, Action{Kind: terminal}), nil
}

func (w wireProfile) bind(s *Sources) error {
	mesh := map[string]Endpoint{}
	for _, x := range w.Mesh {
		if _, dup := mesh[x.ID]; dup || x.ID == "" || x.Interface == "" {
			return fmt.Errorf("invalid mesh endpoint %s", x.ID)
		}
		ep := s.Mesh[x.ID]
		ep.WAN = x.Interface
		mesh[x.ID] = ep
	}
	s.Mesh = mesh
	s.Geo = map[string]Geography{}
	leaf := func(a wireAction) (Action, error) {
		if a.Kind == GeoAuto || a.Kind == Bypass {
			return Action{}, fmt.Errorf("invalid geography leaf %s", a.Kind)
		}
		return a.lower(*s)
	}
	for _, x := range w.Geography {
		if _, dup := s.Geo[x.ID]; dup || x.ID == "" || len(x.Countries) == 0 {
			return fmt.Errorf("invalid geography %s", x.ID)
		}
		unknown, err := leaf(x.Default)
		if err != nil {
			return err
		}
		g := Geography{Unknown: unknown, Routes: map[string]Action{}}
		for _, cc := range keys(x.Countries) {
			if !countryCode.MatchString(cc) || strings.ToLower(cc) != cc {
				return fmt.Errorf("invalid country %s", cc)
			}
			a, err := leaf(x.Countries[cc])
			if err != nil {
				return err
			}
			g.Routes[strings.ToUpper(cc)] = a
		}
		s.Geo[x.ID] = g
	}
	return nil
}

func wireCondition(e Expr) Expr {
	switch e.Op {
	case "device_group":
		e.Op = "group"
	case "cidr":
		e.Op = "ip"
	case "source_cidr":
		e.Op = "source"
	case "port":
		e.Op = "dst-port"
	case "source_port":
		e.Op = "src-port"
	}
	for i, x := range e.Children {
		e.Children[i] = wireCondition(x)
	}
	return e
}

func alternatives(xs []Expr) Expr {
	if len(xs) == 1 {
		return xs[0]
	}
	return Or(xs...)
}
func selectors(op string, values []string) []Expr {
	var out []Expr
	for _, v := range values {
		out = append(out, Is(op, v))
	}
	return out
}

// CompileV0 projects WB-03 JSON after model validation (not an input validator).
// Group strategy, membership and explicit choices belong to the profile, not the live catalog.
func CompileV0(data []byte, live Inventory, s Sources) CompileResult {
	fail := func(format string, args ...any) CompileResult {
		return CompileResult{Errors: []string{fmt.Sprintf(format, args...)}}
	}
	var w wireProfile
	if err := json.Unmarshal(data, &w); err != nil {
		return fail("profile: %v", err)
	}
	if w.Version != 1 || w.ID == "" || w.Revision == 0 {
		return fail("invalid profile version")
	}

	inv := Inventory{}
	for _, dev := range w.Devices {
		d, ok := live[dev.ID]
		if !ok || dev.MAC != "" && !slices.ContainsFunc(d.MACs, func(m string) bool { return lan.Identity(m) == lan.Identity(dev.MAC) }) {
			return fail("missing or mismatched lease: %s", dev.ID)
		}
		d.Groups = nil
		inv[dev.ID] = d
	}
	for _, g := range w.DeviceGroups {
		for _, id := range g.Devices {
			d := inv[id]
			d.Groups = append(d.Groups, g.ID)
			inv[id] = d
		}
	}
	wan := map[string]string{}
	for _, x := range w.WANs {
		wan[x.ID] = x.Interface
	}
	enabled := map[string]bool{"": true}
	for _, sub := range w.Subscriptions {
		enabled[sub.ID] = sub.Enabled && sub.Unavailable == ""
	}
	servers := map[string]Endpoint{}
	for _, x := range w.Servers {
		ep := s.Servers[x.ID]
		ep.Available = ep.Available && enabled[x.Subscription] && !x.Disabled && !x.Missing
		if x.Binding != "" {
			ep.WAN = wan[x.Binding]
			if ep.WAN == "" {
				return fail("unresolved WAN %s", x.Binding)
			}
		}
		servers[x.ID] = ep
	}
	s.Servers = servers
	groups := map[string]Pool{}
	for _, g := range w.Groups {
		pool := Pool{Members: g.Members}
		if g.HealthCheck != nil && !model.StrictJSON(g.HealthCheck, &pool.HealthCheck) {
			return fail("invalid health_check in group %s", g.ID)
		}
		if pool.HealthCheck != "" && (g.Strategy != "fallback" || g.Selected != "" || g.SubscriptionID != "" || g.Tag != "") {
			return fail("health_check requires a static fallback group: %s", g.ID)
		}
		switch g.Strategy {
		case "ordered", "fallback":
			if g.Selected != "" {
				return fail("unexpected selection in ordered group %s", g.ID)
			}
			pool.Ordered = true
		case "select":
			pool.Selected = g.Selected
		default:
			pool.Unsupported = g.Strategy
		}
		if prev, dup := groups[g.ID]; dup && (prev.HealthCheck != "" || pool.HealthCheck != "") {
			return fail("duplicate checked group %s", g.ID)
		}
		groups[g.ID] = pool
	}
	s.Groups = groups
	s.Services = map[string]Expr{}
	for _, svc := range w.Services {
		any := selectors("domain", svc.Domains)
		any = append(any, selectors("ip", svc.CIDRs)...)
		any = append(any, selectors("list", svc.Lists)...)
		var ports []Expr
		for _, v := range svc.Ports {
			ports = append(ports, Is("dst-port", strconv.Itoa(int(v))))
		}
		expr := alternatives(any)
		if len(ports) > 0 {
			if len(any) == 0 {
				expr = alternatives(ports)
			} else {
				expr = And(expr, alternatives(ports))
			}
		}
		s.Services[svc.ID] = expr
	}
	if err := w.bind(&s); err != nil {
		return fail("bindings: %v", err)
	}
	def, err := w.Default.lower(s)
	if err != nil {
		return fail("default: %v", err)
	}
	p := Profile{Default: def}
	if w.DefaultFailure != nil {
		p.DefaultFailover, err = w.DefaultFailure.lower(def, s)
		if err != nil {
			return fail("default: %v", err)
		}
	}
	for i, x := range w.Rules {
		a, err := x.Action.lower(s)
		if err != nil {
			return fail("%s: %v", x.ID, err)
		}
		r := Rule{ID: x.ID, Priority: x.Priority, Position: i, Disabled: !x.Enabled, Stage: User, Action: a}
		if x.Exception {
			r.Stage = Exception
		}
		if a.Kind == Bypass {
			if x.Exception {
				return fail("BYPASS exception")
			}
			r.Stage = Exempt
		}
		var all []Expr
		for _, set := range [][]Expr{selectors("device", x.Devices), selectors("group", x.Groups), selectors("service", x.Services)} {
			if len(set) > 0 {
				all = append(all, alternatives(set))
			}
		}
		if x.Condition != nil {
			all = append(all, wireCondition(*x.Condition))
		}
		if len(all) == 0 {
			return fail("%s: missing selectors", x.ID)
		}
		r.When = all[0]
		if len(all) > 1 {
			r.When = And(all...)
		}
		r.Failover, err = x.Failure.lower(a, s)
		if err != nil {
			return fail("%s: %v", x.ID, err)
		}
		p.Rules = append(p.Rules, r)
	}
	return Compile(p, inv, s)
}
