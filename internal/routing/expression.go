package routing

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

type truth int

const (
	unknown truth = iota
	no
	yes
)

func known(b bool) truth {
	if b {
		return yes
	}
	return no
}
func negate(v truth) truth {
	if v == unknown {
		return v
	}
	return known(v == no)
}

type node struct {
	op, value string
	children  []*node
	prefix    netip.Prefix
	lo, hi    uint16
	regex     *regexp.Regexp
	// Separate proofs of truth and falsity: NOT swaps these, not a boolean.
	positive, negative string
	uncertain          bool
}

func logic(op string, parts ...string) string {
	if len(parts) == 1 && op != "NOT" {
		return parts[0]
	}
	return op + ",((" + strings.Join(parts, "),(") + "))"
}

const hostKnown = "DOMAIN-REGEX,.+"

var ipKnown = logic("OR", "IP-CIDR,0.0.0.0/0", "IP-CIDR6,::/0")
var countryCode = regexp.MustCompile(`^[A-Za-z]{2}$`)
var tag = regexp.MustCompile(`^[a-zA-Z0-9_@.-]+$`)
var plain = regexp.MustCompile(`^[a-z0-9_.-]+$`)

func domain(s string) string  { return strings.TrimSuffix(strings.ToLower(s), ".") }
func suffix(d, s string) bool { return d == s || strings.HasSuffix(d, "."+s) }
func ports(v string) (uint16, uint16, error) {
	a, b, ok := strings.Cut(v, "-")
	if !ok {
		b = a
	}
	l, e := strconv.ParseUint(a, 10, 16)
	h, f := strconv.ParseUint(b, 10, 16)
	if e != nil || f != nil || l == 0 || h < l {
		return 0, 0, fmt.Errorf("invalid port %q", v)
	}
	return uint16(l), uint16(h), nil
}
func prefix(s string) (netip.Prefix, error) {
	if a, e := netip.ParseAddr(s); e == nil && a.Zone() == "" {
		return netip.PrefixFrom(a, a.BitLen()), nil
	}
	p, e := netip.ParsePrefix(s)
	return p.Masked(), e
}
func ValidateEntry(op, value string) error {
	switch op {
	case "domain", "suffix", "ip":
	case "cidr_no_resolve":
		p, err := netip.ParsePrefix(value)
		if err != nil || p.Masked() != p {
			return fmt.Errorf("invalid CIDR entry")
		}
	default:
		return fmt.Errorf("invalid entry type")
	}
	budget := 1
	_, err := (&CompileResult{}).parse(Is(op, value), 0, &budget)
	return err
}
func (c *CompileResult) parse(e Expr, depth int, budget *int) (*node, error) {
	*budget--
	if depth > 32 || *budget < 0 {
		return nil, fmt.Errorf("expression cycle or limit exceeded")
	}
	n := &node{op: e.Op, value: e.Value}
	v := e.Value
	if e.Op == "AND" || e.Op == "OR" || e.Op == "NOT" {
		if v != "" || len(e.Children) == 0 || e.Op == "NOT" && len(e.Children) != 1 {
			return nil, fmt.Errorf("invalid %s arity", e.Op)
		}
		var pos, neg []string
		for _, child := range e.Children {
			x, err := c.parse(child, depth+1, budget)
			if err != nil {
				return nil, err
			}
			n.children = append(n.children, x)
			n.uncertain = n.uncertain || x.uncertain
			pos = append(pos, x.positive)
			neg = append(neg, x.negative)
		}
		switch e.Op {
		case "NOT":
			n.positive, n.negative = neg[0], pos[0]
		case "AND":
			n.positive, n.negative = logic("AND", pos...), logic("OR", neg...)
		case "OR":
			n.positive, n.negative = logic("OR", pos...), logic("AND", neg...)
		}
		return n, nil
	}
	bad := fmt.Errorf("invalid or unresolved %s %q", e.Op, v)
	if len(e.Children) != 0 || v == "" || len(v) > 255 || strings.ContainsAny(v, ",()\r\n\x00 \t") {
		return nil, bad
	}
	guard := ""
	switch e.Op {
	case "service", "list":
		entries := c.sources.Services
		if e.Op == "list" {
			entries = c.sources.Lists
		}
		x, ok := entries[v]
		if !ok {
			return nil, bad
		}
		c.Affected = append(c.Affected, e.Op+":"+v)
		return c.parse(x, depth+1, budget)
	case "domain", "suffix", "keyword":
		v = domain(v)
		if !plain.MatchString(v) || strings.HasPrefix(v, ".") || strings.Contains(v, "..") || strings.HasSuffix(v, ".") {
			return nil, bad
		}
		n.value = v
		kind := map[string]string{"domain": "DOMAIN", "suffix": "DOMAIN-SUFFIX", "keyword": "DOMAIN-KEYWORD"}[e.Op]
		n.positive = kind + "," + v
		guard = hostKnown
	case "regex":
		// Keep the shared RE2/regexp2 subset bounded (no nested or repeated quantifiers).
		if len(v) > 128 || strings.ContainsAny(v, "{}|?") || strings.Count(v, "*")+strings.Count(v, "+") > 1 || strings.Contains(strings.ReplaceAll(v, `\.`, ""), `\`) {
			return nil, bad
		}
		re, err := regexp.Compile("(?i)" + v)
		if err != nil {
			return nil, bad
		}
		n.regex = re
		n.positive = "DOMAIN-REGEX," + v
		guard = hostKnown
	case "geosite":
		if !tag.MatchString(v) || (c.sources.SiteCategories[strings.ToLower(v)] == nil && len(c.sources.GeoSite[v]) == 0) {
			return nil, bad
		}
		n.positive = "GEOSITE," + v
		guard = hostKnown
	case "geoip_no_resolve":
		if !tag.MatchString(v) || c.sources.IPCategories[strings.ToLower(v)] == nil {
			return nil, bad
		}
		n.value = strings.ToUpper(v)
		// Keep the modifier inside a subrule so the outer target remains last.
		n.positive = "AND,((GEOIP," + n.value + ",no-resolve))"
	case "geoip":
		if c.sources.IPCategories[strings.ToLower(v)] != nil && tag.MatchString(v) {
			n.value = strings.ToUpper(v)
			n.positive = "GEOIP," + n.value
			guard = ipKnown
			break
		}
		if len(c.sources.GeoIP) == 0 || !countryCode.MatchString(v) {
			return nil, bad
		}
		n.value = strings.ToUpper(v)
		n.positive = "GEOIP," + n.value
		if c.countryGuard == "" {
			var tests []string
			for _, cc := range c.countries {
				tests = append(tests, "GEOIP,"+cc)
			}
			c.countryGuard = logic("OR", tests...)
		}
		guard = c.countryGuard
	case "ip", "source", "cidr_no_resolve":
		p, err := prefix(v)
		if err != nil || p.Addr().Is4In6() {
			return nil, bad
		}
		n.prefix = p
		n.value = p.String()
		n.positive = "SRC-IP-CIDR," + n.value
		if e.Op == "ip" {
			guard = ipKnown
			n.positive = "IP-CIDR," + n.value
		} else if e.Op == "cidr_no_resolve" {
			n.positive = "AND,((IP-CIDR," + n.value + ",no-resolve))"
		}
	case "process_name":
		if len(v) > 64 || !plain.MatchString(strings.ToLower(v)) || strings.ContainsAny(v[:1], "_.-") {
			return nil, bad
		}
		n.positive = "PROCESS-NAME," + v
	case "protocol":
		n.value = strings.ToUpper(v)
		if n.value != "TCP" && n.value != "UDP" {
			return nil, bad
		}
		n.positive = "NETWORK," + n.value
	case "src-port", "dst-port":
		l, h, err := ports(v)
		if err != nil {
			return nil, err
		}
		n.lo, n.hi = l, h
		n.positive = strings.ToUpper(e.Op) + "," + v
	case "device", "group":
		ids := []string{v}
		if e.Op == "group" {
			ids = c.NetworkPlan.Groups[v]
		}
		if len(ids) == 0 {
			return nil, bad
		}
		var parts []string
		for _, id := range ids {
			d, ok := c.NetworkPlan.Bindings[id]
			if !ok {
				return nil, bad
			}
			c.Affected = append(c.Affected, "device:"+id)
			for _, a := range d.Addresses {
				parts = append(parts, "SRC-IP-CIDR,"+netip.PrefixFrom(a, a.BitLen()).String())
			}
		}
		if len(parts) == 0 {
			parts = []string{logic("AND", "NETWORK,TCP", "NETWORK,UDP")}
			c.Warnings = append(c.Warnings, "no current binding: "+v)
		}
		n.positive = logic("OR", parts...)
	default:
		return nil, bad
	}
	n.negative = logic("NOT", n.positive)
	if guard != "" {
		n.uncertain = true
		n.negative = logic("AND", guard, n.negative)
		n.positive = logic("AND", guard, n.positive)
	}
	return n, nil
}

func (n *node) eval(f Flow, c *CompileResult, country string, t *Trace) truth {
	switch n.op {
	case "NOT":
		return negate(n.children[0].eval(f, c, country, t))
	case "AND", "OR":
		stop := no
		if n.op == "OR" {
			stop = yes
		}
		result := negate(stop)
		for _, x := range n.children {
			v := x.eval(f, c, country, t)
			if v == stop {
				return stop
			}
			if v == unknown {
				result = unknown
			}
		}
		return result
	}
	v := n.match(f, c, country)
	switch v {
	case yes:
		t.Matched = append(t.Matched, n.op+":"+n.value)
	case unknown:
		t.Unknown = append(t.Unknown, n.op)
	case no:
		t.Failed = append(t.Failed, n.op+":"+n.value)
	}
	return v
}
func (n *node) match(f Flow, c *CompileResult, country string) truth {
	switch n.op {
	case "device", "group":
		if f.Device == "" && !f.Source.IsValid() {
			return unknown
		}
		if n.op == "device" {
			return known(f.Device == n.value)
		}
		return known(slices.Contains(c.NetworkPlan.Groups[n.value], f.Device))
	case "process_name":
		return known(strings.EqualFold(f.Process, n.value))
	case "protocol":
		if f.Protocol == "" {
			return unknown
		}
		return known(f.Protocol == n.value)
	case "dst-port", "src-port":
		p := f.DstPort
		if n.op == "src-port" {
			p = f.SrcPort
		}
		if p == 0 {
			return unknown
		}
		return known(n.lo <= p && p <= n.hi)
	case "source", "ip", "cidr_no_resolve":
		a := f.IP
		if n.op == "source" {
			a = f.Source
		}
		if !a.IsValid() {
			if n.op == "cidr_no_resolve" {
				return no
			}
			return unknown
		}
		return known(n.prefix.Contains(a))
	case "geoip_no_resolve":
		if !f.IP.IsValid() {
			return no
		}
		return known(c.sources.IPCategories[strings.ToLower(n.value)](f.IP.Unmap()))
	case "geoip":
		if match := c.sources.IPCategories[strings.ToLower(n.value)]; match != nil {
			if !f.IP.IsValid() {
				return unknown
			}
			return known(match(f.IP.Unmap()))
		}
		if country == "" || !f.IP.IsValid() {
			return unknown
		}
		return known(country == n.value)
	}
	if f.Domain == "" {
		return unknown
	}
	switch n.op {
	case "domain":
		return known(n.value == f.Domain)
	case "suffix":
		return known(suffix(f.Domain, n.value))
	case "keyword":
		return known(strings.Contains(f.Domain, n.value))
	case "regex":
		return known(n.regex.MatchString(f.Domain))
	case "geosite":
		if match := c.sources.SiteCategories[strings.ToLower(n.value)]; match != nil {
			return known(match(f.Domain))
		}
		for _, s := range c.sources.GeoSite[n.value] {
			if suffix(f.Domain, domain(s)) {
				return yes
			}
		}
		return no
	}
	return unknown
}
