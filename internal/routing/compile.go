package routing

import (
	"cmp"
	"fmt"
	"github.com/wellboard/wellboard/internal/lan"
	"maps"
	"net/netip"
	"slices"
	"strings"
)

func Compile(p Profile, inv Inventory, s Sources) CompileResult {
	if err := s.validateHealthChecks(); err != nil {
		return CompileResult{Errors: []string{err.Error()}}
	}
	s.GeoIP = maps.Clone(s.GeoIP)
	s.GeoSite = maps.Clone(s.GeoSite)
	s.IPCategories = maps.Clone(s.IPCategories)
	s.SiteCategories = maps.Clone(s.SiteCategories)
	for tag, domains := range s.GeoSite {
		s.GeoSite[tag] = slices.Clone(domains)
	}
	inv = maps.Clone(inv)
	for id, d := range inv {
		d.Addresses = slices.Clone(d.Addresses)
		slices.SortFunc(d.Addresses, netip.Addr.Compare)
		d.MACs = slices.Clone(d.MACs)
		slices.Sort(d.MACs)
		d.Groups = slices.Clone(d.Groups)
		slices.Sort(d.Groups)
		d.Groups = slices.Compact(d.Groups)
		d.Interfaces = slices.Clone(d.Interfaces)
		slices.Sort(d.Interfaces)
		inv[id] = d
	}
	c := CompileResult{adapters: map[string]Action{}, sources: s, RuleMap: map[string]string{}, NetworkPlan: NetworkPlan{RequireMAC: true, Bindings: inv, Groups: map[string][]string{}, PolicyRoutes: map[string]string{}}}
	codes := map[string]bool{}
	for prefix, cc := range s.GeoIP {
		if !prefix.IsValid() || prefix.Addr().Is4In6() || prefix != prefix.Masked() || !countryCode.MatchString(cc) {
			c.Errors = append(c.Errors, "invalid GeoIP snapshot")
			break
		}
		codes[strings.ToUpper(cc)] = true
	}
	c.countries = keys(codes)
	owners := map[netip.Addr]string{}
	macs := map[string]string{}
	for _, id := range keys(inv) {
		d := inv[id]
		if id == "" || d.ID != "" && d.ID != id || len(d.MACs) == 0 {
			c.Errors = append(c.Errors, "invalid identity: "+id)
		}
		for _, m := range d.MACs {
			mac := lan.Identity(m)
			if mac == "" || macs[mac] != "" {
				c.Errors = append(c.Errors, "invalid or duplicated MAC: "+id)
			}
			macs[mac] = id
		}
		for _, a := range d.Addresses {
			if !a.IsGlobalUnicast() || a.Is4In6() || a.Zone() != "" || owners[a] != "" {
				c.Errors = append(c.Errors, "invalid or ambiguous binding: "+id)
			}
			owners[a] = id
		}
		for _, g := range d.Groups {
			c.NetworkPlan.Groups[g] = append(c.NetworkPlan.Groups[g], id)
		}
	}
	rules := slices.Clone(p.Rules)
	slices.SortFunc(rules, func(a, b Rule) int {
		return cmp.Or(cmp.Compare(a.Stage, b.Stage), cmp.Compare(a.Priority, b.Priority), cmp.Compare(a.Position, b.Position), cmp.Compare(a.ID, b.ID))
	})
	ids := map[string]bool{"default": true}
	for _, r := range rules {
		if r.ID == "" || ids[r.ID] || r.Stage < Infrastructure || r.Stage >= Default {
			c.Errors = append(c.Errors, "invalid rule ID or stage: "+r.ID)
			continue
		}
		ids[r.ID] = true
		if r.Disabled {
			continue
		}
		budget := 8192
		n, err := c.parse(r.When, 0, &budget)
		if err != nil {
			c.Errors = append(c.Errors, r.ID+": "+err.Error())
			continue
		}
		if r.Stage <= Exempt && (!networkSafe(n, r.Stage) || !networkExpr(r.When) || len(r.Failover) > 0 || r.Stage == Exempt && r.Action.Kind != Bypass || r.Stage < Exempt && r.Action.Kind != Direct && r.Action.Kind != Block) {
			c.Errors = append(c.Errors, r.ID+": unsupported pre-interception rule")
			continue
		}
		r.Failover = slices.Clone(r.Failover)
		if r.Stage <= Exempt {
			r.When = cloneExpr(r.When)
		}
		c.add(r, n)
	}
	c.add(Rule{ID: "default", Stage: Default, Action: p.Default, Failover: slices.Clone(p.DefaultFailover)}, nil)
	slices.Sort(c.Affected)
	c.Affected = slices.Compact(c.Affected)
	if len(c.Errors) > 0 {
		c.CoreConfig = CoreConfig{}
		c.NetworkPlan = NetworkPlan{}
		c.RuleMap = nil
		c.program = nil
	}
	return c
}
func cloneExpr(e Expr) Expr {
	e.Children = slices.Clone(e.Children)
	for i, x := range e.Children {
		e.Children[i] = cloneExpr(x)
	}
	return e
}
func networkExpr(e Expr) bool {
	if e.Op == "list" || e.Op == "service" {
		return false
	}
	for _, x := range e.Children {
		if !networkExpr(x) {
			return false
		}
	}
	return true
}
func networkSafe(n *node, stage Stage) bool {
	switch n.op {
	case "AND", "OR":
		for _, x := range n.children {
			if !networkSafe(x, stage) {
				return false
			}
		}
		return true
	case "device", "group", "source":
		return true
	case "ip", "protocol", "dst-port", "src-port":
		return stage < Exempt
	}
	return false
}
func (c *CompileResult) add(r Rule, n *node) {
	routes, err := c.resolve(r)
	if err != nil {
		c.Errors = append(c.Errors, r.ID+": "+err.Error())
		return
	}
	c.Affected = append(c.Affected, "rule:"+r.ID)
	if n != nil {
		c.analyze(r, n)
	}
	c.program = append(c.program, compiledRule{r, n, routes})
	if r.Stage <= Exempt {
		id := fmt.Sprintf("nft:%d", len(c.NetworkPlan.PreRouting))
		c.RuleMap[id] = r.ID
		c.NetworkPlan.PreRouting = append(c.NetworkPlan.PreRouting, NetworkRule{id, r.ID, r.When, r.Action, r.Stage == Exempt})
		return
	}
	emit := func(expr string, route outcome) {
		if len(route.fallback) > 0 {
			if c.CoreConfig.Fallback == nil {
				c.CoreConfig.Fallback = make(map[int][]string)
			}
			c.CoreConfig.Fallback[len(c.CoreConfig.Rules)] = slices.Clone(route.fallback)
		}
		if route.healthCheck != "" {
			if c.CoreConfig.HealthCheck == nil {
				c.CoreConfig.HealthCheck = make(map[int]string)
			}
			c.CoreConfig.HealthCheck[len(c.CoreConfig.Rules)] = route.healthCheck
		}
		id := fmt.Sprintf("core:%d", len(c.CoreConfig.Rules))
		c.RuleMap[id] = r.ID
		c.CoreConfig.Rules = append(c.CoreConfig.Rules, expr+","+route.adapter)
	}
	predicate := "MATCH"
	if n != nil {
		predicate = n.positive
		if n.uncertain && r.Action.Kind != Direct {
			emit(logic("NOT", logic("OR", n.positive, n.negative)), outcome{adapter: "REJECT"})
		}
	}
	for _, cc := range keys(routes) {
		if cc == "" {
			continue
		}
		test := "GEOIP," + cc
		if n != nil {
			test = logic("AND", predicate, test)
		}
		emit(test, routes[cc])
	}
	emit(predicate, routes[""])
}
func (c *CompileResult) MatchingIPCategories(ip netip.Addr) ([]string, int) {
	if !ip.IsValid() || ip.Zone() != "" {
		return nil, 0
	}
	var matched []string
	checked := 0
	for tag, match := range c.sources.IPCategories {
		if match == nil {
			continue
		}
		checked++
		if match(ip.Unmap()) {
			matched = append(matched, strings.ToUpper(tag))
		}
	}
	slices.Sort(matched)
	return matched, checked
}

func (c *CompileResult) country(a netip.Addr) string {
	for bits := a.BitLen(); bits >= 0; bits-- {
		if cc, ok := c.sources.GeoIP[netip.PrefixFrom(a, bits).Masked()]; ok {
			return strings.ToUpper(cc)
		}
	}
	return ""
}

// Simulate evaluates a single address against the compiled snapshot. It never dials.
func (c *CompileResult) Simulate(f Flow) Decision {
	d := Decision{Action: reject, IP: f.IP, Country: c.country(f.IP)}
	if len(c.Errors) > 0 {
		d.Warnings = c.Errors
		return d
	}
	f.Domain = domain(f.Domain)
	f.Protocol = strings.ToUpper(f.Protocol)
	if f.Device != "" {
		dev, ok := c.NetworkPlan.Bindings[f.Device]
		if !ok || f.MAC != "" && !slices.ContainsFunc(dev.MACs, func(m string) bool { return lan.Identity(m) == lan.Identity(f.MAC) }) {
			d.Warnings = append(d.Warnings, "unknown device")
			return d
		}
	}
	if f.Source.IsValid() {
		owner := ""
		for id, dev := range c.NetworkPlan.Bindings {
			if slices.Contains(dev.Addresses, f.Source) {
				owner = id
				break
			}
		}
		if f.Device != "" && f.Device != owner || owner != "" && f.MAC != "" && !slices.ContainsFunc(c.NetworkPlan.Bindings[owner].MACs, func(m string) bool { return lan.Identity(m) == lan.Identity(f.MAC) }) {
			d.Warnings = append(d.Warnings, "identity mismatch")
			return d
		}
		f.Device = owner
	}
	for _, r := range c.program {
		t := Trace{RuleID: r.ID}
		v := yes
		if r.root != nil {
			v = r.root.eval(f, c, d.Country, &t)
		}
		switch v {
		case no:
			t.Reason = "condition false"
		case yes:
			t.Reason = "first match"
		case unknown:
			t.Reason = "missing evidence: " + strings.Join(t.Unknown, ",") + " " + f.UnknownReason
			d.Warnings = append(d.Warnings, r.ID+": "+t.Reason)
		}
		d.Trace = append(d.Trace, t)
		if v == no || v == unknown && r.Action.Kind == Direct {
			continue
		}
		d.RuleID = r.ID
		d.Primary = r.Action
		d.Failover = slices.Clone(r.Failover)
		if v == unknown {
			return d
		}
		o, ok := r.routes[d.Country]
		if !ok {
			o = r.routes[""]
		}
		d.Action = o.action
		if len(o.fallback) > 0 {
			name := o.fallback[0]
			if name == Direct {
				d.Next = Action{Kind: Direct}
			} else {
				d.Next = c.adapters[name]
			}
		}
		d.Available = o.primary
		d.WAN = o.wan
		return d
	}
	return d
}
func (c *CompileResult) SimulateAddresses(f Flow, ips []netip.Addr) []Decision {
	if len(ips) == 0 {
		return []Decision{c.Simulate(f)}
	}
	out := make([]Decision, len(ips))
	ambiguous := false
	for i, a := range ips {
		f.IP = a
		out[i] = c.Simulate(f)
		if out[i].Action != out[0].Action || out[i].RuleID != out[0].RuleID {
			ambiguous = true
		}
	}
	if ambiguous {
		for i := range out {
			out[i].Warnings = append(out[i].Warnings, "addresses have different routes")
		}
	}
	return out
}
