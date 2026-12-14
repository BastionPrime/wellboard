package routing

import (
	"fmt"
	"slices"
	"strings"
)

type outcome struct {
	action       Action
	adapter, wan string
	primary      bool
}
type compiledRule struct {
	Rule
	root   *node
	routes map[string]outcome
}

var reject = Action{Kind: Block}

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
			prev, seen := routes[cc]
			if !seen || !s.Servers[prev.Target].Available && ep.Available {
				routes[cc] = Action{Server, id}
			}
		}
	}
	for cc, r := range g.Routes {
		if cc == "" || cc != strings.ToUpper(cc) {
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
	out := map[string]outcome{}
	for _, cc := range keys(options) {
		if cc != "" && !tag.MatchString(cc) {
			return nil, fmt.Errorf("invalid country")
		}
		chain := append([]Action{options[cc]}, r.Failover...)
		if r.Action.Kind == GeoAuto && (chain[0].Kind == Block || chain[0].Kind == Direct) {
			chain = chain[:1]
		}
		seen := map[Action]bool{}
		result := outcome{action: reject, adapter: "REJECT"}
		chosen := false
		for i, a := range chain {
			if a.Kind == Group {
				p, ok := c.sources.Groups[a.Target]
				if !ok || !slices.Contains(p.Members, p.Selected) {
					return nil, fmt.Errorf("invalid group %s", a.Target)
				}
				a = Action{Server, p.Selected}
			}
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
				if i > 0 && a.Kind == Direct {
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
				if !ep.Available {
					c.Warnings = append(c.Warnings, r.ID+": unavailable "+a.Target)
				}
				if prev, ok := c.NetworkPlan.PolicyRoutes[ep.Adapter]; ok && prev != ep.WAN {
					return nil, fmt.Errorf("conflicting WAN binding")
				}
				c.NetworkPlan.PolicyRoutes[ep.Adapter] = ep.WAN
			}
			if ep.Available && !chosen {
				result = outcome{a, ep.Adapter, ep.WAN, i == 0}
				chosen = true
			}
		}
		out[cc] = result
	}
	return out, nil
}
