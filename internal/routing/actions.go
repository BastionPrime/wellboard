package routing

import (
	"fmt"
	"slices"
	"strings"

	"github.com/wellboard/wellboard/internal/model"
)

type outcome struct {
	action       Action
	adapter, wan string
	primary      bool
	fallback     []string
	healthCheck  string
}
type compiledRule struct {
	Rule
	root   *node
	routes map[string]outcome
}

var reject = Action{Kind: Block}

func (s Sources) healthCheck(a Action) string {
	if a.Kind == Group {
		return s.Groups[a.Target].HealthCheck
	}
	return ""
}

func (s Sources) validateHealthChecks() error {
	for _, id := range keys(s.Groups) {
		pool := s.Groups[id]
		if pool.HealthCheck != "" {
			if pool.HealthCheck != model.HealthCheckHTTPS204 {
				return fmt.Errorf("unknown health_check in group %s", id)
			}
			if !pool.Ordered || pool.Unsupported != "" || pool.Selected != "" || len(pool.Members) < 2 || len(pool.Members) > 64 {
				return fmt.Errorf("invalid checked group %s", id)
			}
			_, server := s.Servers[id]
			if id == "" || server {
				return fmt.Errorf("invalid checked group ID %s", id)
			}
		}
		seen := make(map[string]bool)
		for _, member := range pool.Members {
			child, nested := s.Groups[member]
			if child.HealthCheck != "" {
				return fmt.Errorf("checked group %s cannot be nested", member)
			}
			if pool.HealthCheck != "" {
				if _, ok := s.Servers[member]; !ok || member == "" || nested || seen[member] {
					return fmt.Errorf("invalid checked group member %s in %s", member, id)
				}
				seen[member] = true
			}
		}
	}
	for _, id := range keys(s.Geo) {
		g := s.Geo[id]
		if s.Groups[g.Pool].HealthCheck != "" || s.healthCheck(g.Unknown) != "" {
			return fmt.Errorf("checked group cannot be used in geography %s", id)
		}
		for _, a := range g.Routes {
			if s.healthCheck(a) != "" {
				return fmt.Errorf("checked group cannot be used in geography %s", id)
			}
		}
	}
	return nil
}

func (s Sources) expand(a Action) (map[string]Action, error) {
	if a.Kind != GeoAuto {
		return map[string]Action{"": a}, nil
	}
	g, ok := s.Geo[a.Target]
	if !ok || len(s.GeoIP) == 0 {
		return nil, fmt.Errorf("missing geography or database: %s", a.Target)
	}
	routes := map[string]Action{"": g.Unknown}
	if g.Unknown.Kind == "" {
		routes[""] = reject
	}
	if g.Pool != "" {
		p, ok := s.Groups[g.Pool]
		if !ok {
			return nil, fmt.Errorf("missing country pool")
		}
		for _, id := range p.Members {
			ep, ok := s.Servers[id]
			if !ok {
				return nil, fmt.Errorf("missing pool member %s", id)
			}
			cc := strings.ToUpper(ep.Country)
			if cc == "" {
				continue
			}
			if !countryCode.MatchString(cc) {
				return nil, fmt.Errorf("invalid server country")
			}
			prev, seen := routes[cc]
			if !seen || !s.Servers[prev.Target].Available && ep.Available {
				routes[cc] = Action{Server, id}
			}
		}
	}
	for _, cc := range keys(g.Routes) {
		r := g.Routes[cc]
		if !countryCode.MatchString(cc) || cc != strings.ToUpper(cc) {
			return nil, fmt.Errorf("invalid country %s", cc)
		}
		routes[cc] = r
	}
	return routes, nil
}
func (c *CompileResult) resolve(r Rule) (map[string]outcome, error) {
	options, err := c.sources.expand(r.Action)
	if err != nil {
		return nil, err
	}
	if r.Action.Kind == GeoAuto {
		c.Affected = append(c.Affected, "geo:"+r.Action.Target)
		// Known but unmapped destinations must never inherit the unknown-country exit.
		for _, cc := range c.countries {
			if _, ok := options[cc]; !ok {
				options[cc] = Action{}
			}
		}
	}
	mode := c.sources.healthCheck(r.Action)
	if mode != "" && (len(r.Failover) > 1 || len(r.Failover) == 1 && r.Failover[0] != reject) {
		return nil, fmt.Errorf("checked group requires terminal BLOCK with no additional fallback")
	}
	for _, a := range r.Failover {
		if c.sources.healthCheck(a) != "" {
			return nil, fmt.Errorf("checked group cannot be a fallback target")
		}
		switch a.Kind {
		case Server, Group, Block, Direct:
		default:
			return nil, fmt.Errorf("invalid fallback %s", a.Kind)
		}
	}
	out := map[string]outcome{}
	for _, cc := range keys(options) {
		if cc != "" && !countryCode.MatchString(cc) {
			return nil, fmt.Errorf("invalid country")
		}
		chain := append([]Action{options[cc]}, r.Failover...)
		if r.Action.Kind == GeoAuto && (chain[0].Kind == Block || chain[0].Kind == Direct) {
			chain = chain[:1]
		}
		missing := cc != "" && options[cc] == (Action{})
		if missing {
			if _, explicit := c.sources.Geo[r.Action.Target].Routes[cc]; explicit {
				return nil, fmt.Errorf("empty country action %s", cc)
			}
			chain = chain[1:]
		}
		var expanded []Action
		visited := make(map[string]bool)
		for _, a := range chain {
			if a.Kind != Group {
				expanded = append(expanded, a)
				continue
			}
			if err := c.expandGroup(a.Target, visited, &expanded); err != nil {
				return nil, err
			}
		}
		chain = expanded
		seen := map[Action]bool{}
		result := outcome{action: reject, adapter: "REJECT"}
		chosen := false
		unsupported := ""
		for i, a := range chain {
			if seen[a] {
				return nil, fmt.Errorf("failover cycle at %v", a)
			}
			seen[a] = true
			ep := Endpoint{Available: true, Adapter: a.Kind}
			exists := true
			switch a.Kind {
			case Block, Direct, Bypass:
				if a.Target != "" || i != len(chain)-1 || a.Kind == Bypass && r.Stage != Exempt {
					return nil, fmt.Errorf("invalid terminal action %s", a.Kind)
				}
				if a.Kind == Block {
					ep.Adapter = "REJECT"
				}
				if (missing || i > 0) && a.Kind == Direct {
					c.Warnings = append(c.Warnings, r.ID+": explicit DIRECT failover")
				}
			case Server:
				ep, exists = c.sources.Servers[a.Target]
			case Mesh:
				ep, exists = c.sources.Mesh[a.Target]
			default:
				return nil, fmt.Errorf("invalid action or recursive geography %s", a.Kind)
			}
			if a.Kind == Server || a.Kind == Mesh {
				if !exists || a.Target == "" {
					return nil, fmt.Errorf("missing %s %s", a.Kind, a.Target)
				}
				c.Affected = append(c.Affected, a.Kind+":"+a.Target)
				if ep.Adapter == "" {
					ep.Adapter = a.Target
				}
				if strings.TrimSpace(ep.Adapter) != ep.Adapter || strings.ContainsAny(ep.Adapter, ",\r\n") || slices.Contains([]string{"DIRECT", "REJECT", "PASS", "REJECT-DROP", "COMPATIBLE", "GLOBAL"}, strings.ToUpper(ep.Adapter)) {
					return nil, fmt.Errorf("invalid adapter name")
				}
				if ep.Unsupported != "" {
					unsupported = ep.Unsupported
				}
				if mode != "" && (!ep.Available || ep.Unsupported != "") {
					return nil, fmt.Errorf("unavailable checked group member %s", a.Target)
				}
				if !ep.Available {
					c.Warnings = append(c.Warnings, r.ID+": unavailable "+a.Target)
				}
				if prev, ok := c.adapters[ep.Adapter]; ok && prev != a {
					return nil, fmt.Errorf("ambiguous adapter")
				}
				c.adapters[ep.Adapter] = a
				if prev, ok := c.NetworkPlan.PolicyRoutes[ep.Adapter]; ok && prev != ep.WAN {
					return nil, fmt.Errorf("conflicting WAN binding")
				}
				c.NetworkPlan.PolicyRoutes[ep.Adapter] = ep.WAN
			}
			if ep.Available && !chosen {
				result = outcome{action: a, adapter: ep.Adapter, wan: ep.WAN, primary: !missing && i == 0}
				chosen = true
			} else if ep.Available && (a.Kind == Server || a.Kind == Direct) {
				result.fallback = append(result.fallback, ep.Adapter)
			}
		}
		if !chosen && unsupported != "" {
			return nil, fmt.Errorf("%s не поддерживается Core v0", unsupported)
		}
		result.healthCheck = mode
		out[cc] = result
	}
	return out, nil
}

// Only the selected branch participates in manual selection. An ordered
// branch contributes its candidates in place, before the next fallback.
func (c *CompileResult) expandGroup(id string, visited map[string]bool, out *[]Action) error {
	pool, ok := c.sources.Groups[id]
	_, server := c.sources.Servers[id]
	if !ok || server || id == "" || len(pool.Members) == 0 || visited[id] {
		return fmt.Errorf("invalid or repeated group %s", id)
	}
	if pool.Unsupported != "" {
		return fmt.Errorf("unsupported strategy %q in group %s", pool.Unsupported, id)
	}
	visited[id] = true
	c.Affected = append(c.Affected, "GROUP:"+id)
	members := pool.Members
	if pool.Ordered {
		if pool.Selected != "" && pool.Selected != members[0] {
			return fmt.Errorf("ordered group selection conflicts with order")
		}
	} else {
		if pool.Selected == "" {
			return fmt.Errorf("unsupported group %s: no saved selection", id)
		}
		if !slices.Contains(members, pool.Selected) {
			return fmt.Errorf("invalid selection in group %s", id)
		}
		members = []string{pool.Selected}
	}
	for _, member := range members {
		if _, nested := c.sources.Groups[member]; nested {
			if err := c.expandGroup(member, visited, out); err != nil {
				return err
			}
		} else {
			*out = append(*out, Action{Server, member})
		}
	}
	return nil
}
