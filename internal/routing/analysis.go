package routing

import "slices"

// Prove containment structurally; never reorder or delete a suspected overlap.
func (c *CompileResult) covers(a, b *node) bool {
	if a.op == b.op && a.op != "AND" && a.op != "OR" && a.op != "NOT" && a.value == b.value {
		return true
	}
	if a.op == "NOT" && b.op == "NOT" {
		return c.covers(b.children[0], a.children[0])
	}
	switch a.op {
	case "AND":
		for _, x := range a.children {
			if !c.covers(x, b) {
				return false
			}
		}
		return true
	}
	if b.op == "OR" {
		for _, x := range b.children {
			if !c.covers(a, x) {
				return false
			}
		}
		return true
	}
	if a.op == "OR" {
		for _, x := range a.children {
			if c.covers(x, b) {
				return true
			}
		}
		return false
	}
	if b.op == "AND" {
		for _, x := range b.children {
			if c.covers(a, x) {
				return true
			}
		}
		return false
	}
	if a.op == "group" && b.op == "group" {
		for _, id := range c.NetworkPlan.Groups[b.value] {
			if !slices.Contains(c.NetworkPlan.Groups[a.value], id) {
				return false
			}
		}
		return true
	}
	if a.op == "group" && b.op == "device" {
		return slices.Contains(c.NetworkPlan.Groups[a.value], b.value)
	}
	if a.op == "suffix" && (b.op == "domain" || b.op == "suffix") {
		return suffix(b.value, a.value)
	}
	if a.op != b.op {
		return false
	}
	switch a.op {
	case "source", "ip", "cidr_no_resolve":
		return a.prefix.Bits() <= b.prefix.Bits() && a.prefix.Contains(b.prefix.Addr())
	case "dst-port", "src-port":
		return a.lo <= b.lo && a.hi >= b.hi
	}
	return false
}
func (c *CompileResult) disjoint(a, b *node) bool {
	if a.op == "AND" || a.op == "OR" {
		for _, x := range a.children {
			if c.disjoint(x, b) == (a.op == "AND") {
				return a.op == "AND"
			}
		}
		return a.op == "OR"
	}
	if b.op == "AND" || b.op == "OR" {
		return c.disjoint(b, a)
	}
	if a.op == "NOT" {
		return c.covers(a.children[0], b)
	}
	if b.op == "NOT" {
		return c.covers(b.children[0], a)
	}
	if a.op != b.op {
		if a.op == "suffix" && b.op == "domain" || a.op == "group" && b.op == "device" {
			return !c.covers(a, b)
		}
		if b.op == "suffix" && a.op == "domain" || b.op == "group" && a.op == "device" {
			return !c.covers(b, a)
		}
		return false
	}
	switch a.op {
	case "group":
		for _, id := range c.NetworkPlan.Groups[a.value] {
			if slices.Contains(c.NetworkPlan.Groups[b.value], id) {
				return false
			}
		}
		return true
	case "device", "domain", "protocol", "geoip":
		return a.value != b.value
	case "source", "ip", "cidr_no_resolve":
		return !a.prefix.Overlaps(b.prefix)
	case "suffix":
		return !c.covers(a, b) && !c.covers(b, a)
	case "dst-port", "src-port":
		return a.lo > b.hi || a.hi < b.lo
	}
	return false
}
func (c *CompileResult) analyze(r Rule, n *node) {
	if n.op == "AND" {
		for i, x := range n.children {
			for _, y := range n.children[:i] {
				if c.disjoint(x, y) {
					c.Warnings = append(c.Warnings, r.ID+": unreachable: contradictory conditions")
					return
				}
			}
		}
	}
	for _, prev := range c.program {
		if c.disjoint(prev.root, n) {
			continue
		}
		reason := ": possible overlap with "
		if prev.Stage == Exempt {
			reason = ": BYPASS conflict with "
		}
		if c.covers(prev.root, n) {
			c.Warnings = append(c.Warnings, r.ID+": unreachable after "+prev.ID+" ("+prev.Action.Kind+")")
			return
		}
		c.Warnings = append(c.Warnings, r.ID+reason+prev.ID)
	}
}
