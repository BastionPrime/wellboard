package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }

func validTag(tag string) bool {
	n := 0
	for _, r := range tag {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && (n == 0 || !strings.ContainsRune("_.-", r)) {
			return false
		}
		n++
		if n > 32 {
			return false
		}
	}
	return n > 0
}

func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

var ErrProfile = errors.New("invalid profile")
var ErrSchema = errors.New("unsupported schema")

func validHealthCheck(mode string) bool {
	return mode == "" || mode == HealthCheckHTTPS204
}

func (p Profile) Validate() error {
	if p.SchemaVersion != ProfileSchema {
		return ErrSchema
	}
	if p.Subscriptions == nil || p.Servers == nil || p.ServerGroups == nil || p.WanBindings == nil ||
		p.Devices == nil || p.DeviceGroups == nil || p.Services == nil || p.RuleSources == nil || p.Rules == nil {
		return ErrProfile
	}
	if p.Revision == 0 || p.Revision >= 1<<53 {
		return ErrProfile
	}
	ids := map[string]string{}
	add := func(id, name, kind string) bool {
		if !ValidID(id) || ids[id] != "" || len(name) > 128 || strings.TrimSpace(name) == "" || strings.IndexFunc(name, unicode.IsControl) >= 0 {
			return false
		}
		ids[id] = kind
		return true
	}
	refs := func(kind string, list []string) bool {
		if list == nil {
			return false
		}
		seen := map[string]bool{}
		for _, id := range list {
			if ids[id] != kind || seen[id] {
				return false
			}
			seen[id] = true
		}
		return true
	}
	if !add(p.ID, p.ID, "profile") {
		return ErrProfile
	}
	unavailable := map[string]bool{}
	for _, s := range p.Subscriptions {
		switch s.Unavailable {
		case "":
		case "expired", "revoked":
			unavailable[s.ID] = true
		default:
			return ErrProfile
		}
		if !add(s.ID, s.Name, "sub") || !ValidID(s.URLRef) || s.AutoMinutes > 10080 || s.ExpiresAt < 0 || s.ExpiresAt > 253402300799 {
			return ErrProfile
		}
	}
	for _, w := range p.WanBindings {
		if !add(w.ID, w.Interface, "wan") || !ValidID(w.Interface) {
			return ErrProfile
		}
	}
	serverSubscription := make(map[string]string, len(p.Servers))
	serverCount := make(map[string]int, len(p.Subscriptions))
	tagCount := map[string]int{}
	serverTags := map[string]List[string]{}
	for _, s := range p.Servers {
		if s.Missing && s.SubscriptionID == "" || unavailable[s.SubscriptionID] && (!s.Missing || s.SecretRef != "") {
			return ErrProfile
		}
		if !add(s.ID, s.Name, "server") || !ValidID(s.Type) || s.SecretRef != "" && !ValidID(s.SecretRef) || s.SubscriptionID != "" && ids[s.SubscriptionID] != "sub" || s.WanBindingID != "" && ids[s.WanBindingID] != "wan" {
			return ErrProfile
		}
		if len(s.Tags) > 16 {
			return ErrProfile
		}
		for i, tag := range s.Tags {
			if !validTag(tag) || slices.Contains(s.Tags[:i], tag) {
				return ErrProfile
			}
			tagCount[tag]++
		}
		if len(s.Tags) > 0 {
			serverTags[s.ID] = s.Tags
		}
		if s.SubscriptionID != "" {
			serverSubscription[s.ID] = s.SubscriptionID
			serverCount[s.SubscriptionID]++
		}
	}
	byID := make(map[string]ServerGroup, len(p.ServerGroups))
	for _, g := range p.ServerGroups {
		if !add(g.ID, g.Name, "group") || len(g.ServerIDs) == 0 || !ValidID(g.Strategy) {
			return ErrProfile
		}
		if !validHealthCheck(g.HealthCheck) {
			return ErrProfile
		}
		if g.HealthCheck != "" && (g.Strategy != "fallback" || g.SelectedID != "" || g.SubscriptionID != "" || g.Tag != "" ||
			len(g.ServerIDs) < 2 || len(g.ServerIDs) > 64 || !refs("server", g.ServerIDs)) {
			return ErrProfile
		}
		if g.SelectedID != "" && (g.Strategy != "select" || !slices.Contains(g.ServerIDs, g.SelectedID)) {
			return ErrProfile
		}
		if g.SubscriptionID != "" || g.Tag != "" {
			switch g.Strategy {
			case "select", "ordered", "fallback":
			default:
				return ErrProfile
			}
		}
		if g.Tag != "" {
			if g.SubscriptionID != "" || !validTag(g.Tag) || len(g.ServerIDs) != tagCount[g.Tag] {
				return ErrProfile
			}
			for _, id := range g.ServerIDs {
				if !slices.Contains(serverTags[id], g.Tag) {
					return ErrProfile
				}
			}
		}
		if g.SubscriptionID != "" {
			if ids[g.SubscriptionID] != "sub" || len(g.ServerIDs) != serverCount[g.SubscriptionID] {
				return ErrProfile
			}
			for _, id := range g.ServerIDs {
				if serverSubscription[id] != g.SubscriptionID {
					return ErrProfile
				}
			}
		}
		byID[g.ID] = g
	}
	// Validate all branches, but collect only effective leaves for failover validation.
	groups := make(map[string][]string, len(byID))
	for _, g := range p.ServerGroups {
		seen := map[string]bool{}
		var visit func(string, int, bool) bool
		visit = func(id string, depth int, active bool) bool {
			if seen[id] {
				return false
			}
			seen[id] = true
			if ids[id] == "server" {
				if active {
					groups[g.ID] = append(groups[g.ID], id)
				}
				return true
			}
			child, ok := byID[id]
			if !ok || depth > 16 || depth > 1 && child.HealthCheck != "" {
				return false
			}
			for _, member := range child.ServerIDs {
				if !visit(member, depth+1, active && (child.SelectedID == "" || child.SelectedID == member)) {
					return false
				}
			}
			return true
		}
		if !visit(g.ID, 1, true) {
			return ErrProfile
		}
	}
	for _, d := range p.Devices {
		_, ipErr := netip.ParseAddr(d.IP)
		_, macErr := net.ParseMAC(d.MAC)
		if !add(d.ID, d.Name, "device") || d.IP != "" && ipErr != nil || d.MAC != "" && macErr != nil {
			return ErrProfile
		}
	}
	for _, g := range p.DeviceGroups {
		if !add(g.ID, g.Name, "devices") || !refs("device", g.DeviceIDs) {
			return ErrProfile
		}
	}
	for _, s := range p.RuleSources {
		if !add(s.ID, s.Name, "source") || !ValidID(s.Kind) || !ValidID(s.URLRef) {
			return ErrProfile
		}
	}
	for _, s := range p.Services {
		if s.Domains == nil || s.CIDRs == nil || s.Ports == nil || !add(s.ID, s.Name, "service") || !refs("source", s.RuleSourceIDs) {
			return ErrProfile
		}
		for _, cidr := range s.CIDRs {
			if _, err := netip.ParsePrefix(cidr); err != nil {
				return ErrProfile
			}
		}
		for _, port := range s.Ports {
			if port == 0 {
				return ErrProfile
			}
		}
		for _, d := range s.Domains {
			if !ValidDomain(d) {
				return ErrProfile
			}
		}
	}
	for _, m := range p.MeshEndpoints {
		if !add(m.ID, m.Interface, "mesh") || !ValidID(m.Interface) {
			return ErrProfile
		}
	}
	geo := map[string]GeoPolicy{}
	for _, g := range p.Geography {
		if !add(g.ID, g.ID, "geo") || len(g.Countries) == 0 {
			return ErrProfile
		}
		geo[g.ID] = g
	}
	action := func(a RouteAction) bool {
		switch a.Kind {
		case "SERVER":
			return ids[a.TargetID] == "server"
		case "GROUP":
			return ids[a.TargetID] == "group"
		case "GEO_AUTO":
			return ids[a.TargetID] == "geo"
		case "MESH":
			return ids[a.TargetID] == "mesh"
		case "DIRECT", "BLOCK", "BYPASS":
			return a.TargetID == ""
		}
		return false
	}
	checkedGroup := func(a RouteAction) bool { return a.Kind == "GROUP" && byID[a.TargetID].HealthCheck != "" }
	leaf := func(a RouteAction) bool {
		return a.Kind != "BYPASS" && a.Kind != "GEO_AUTO" && !checkedGroup(a) && action(a)
	}
	for _, g := range geo {
		if !leaf(g.Default) {
			return ErrProfile
		}
		for country, a := range g.Countries {
			if !countryCode.MatchString(country) || !leaf(a) {
				return ErrProfile
			}
		}
	}
	failure := func(primary RouteAction, f FailurePolicy) bool {
		if checkedGroup(primary) && f.Kind != "BLOCK" {
			return false
		}
		if f.Kind != "FALLBACK" {
			return (f.Kind == "BLOCK" || f.Kind == "DIRECT") && f.TargetID == "" && f.Final == "" && f.Targets == nil
		}
		if f.Final != "DIRECT" && f.Final != "BLOCK" {
			return false
		}
		targets := f.Targets
		if f.TargetID != "" {
			if targets != nil {
				return false
			}
			targets = []string{f.TargetID}
		}
		if len(targets) == 0 {
			return false
		}
		seen := map[string]bool{}
		visit := func(id string, reserve bool) bool {
			members, ok := groups[id]
			if !ok {
				if ids[id] != "server" {
					return !reserve
				}
				members = []string{id}
			}
			for _, member := range members {
				if reserve && seen[member] {
					return false
				}
				seen[member] = true
			}
			return true
		}
		// Geography branches are mutually exclusive; no reserve may repeat any primary.
		if g, ok := geo[primary.TargetID]; ok {
			visit(g.Default.TargetID, false)
			for _, a := range g.Countries {
				visit(a.TargetID, false)
			}
		} else {
			visit(primary.TargetID, false)
		}
		for _, id := range targets {
			if byID[id].HealthCheck != "" || !visit(id, true) {
				return false
			}
		}
		return true
	}
	if p.DefaultFailover != nil && !failure(p.DefaultAction, *p.DefaultFailover) {
		return ErrProfile
	}
	if p.DefaultAction.Kind == "BYPASS" || !action(p.DefaultAction) {
		return ErrProfile
	}
	for _, r := range p.Rules {
		if !add(r.ID, r.Name, "rule") || r.Priority < 0 || uint64(r.Priority) >= 1<<53 || !refs("device", r.DeviceIDs) || !refs("devices", r.DeviceGroupIDs) || !refs("service", r.ServiceIDs) || !action(r.Action) {
			return ErrProfile
		}
		if r.Condition == nil && len(r.DeviceIDs)+len(r.DeviceGroupIDs)+len(r.ServiceIDs) == 0 {
			return ErrProfile
		}
		bypass := r.Action.Kind == "BYPASS"
		if bypass && (r.Exception || len(r.ServiceIDs) > 0) {
			return ErrProfile
		}
		if r.Condition != nil {
			budget := 128
			if !r.Condition.valid(ids, bypass, 1, &budget) {
				return ErrProfile
			}
		}
		if !failure(r.Action, r.Failure) || !r.validActionChoices(byID) {
			return ErrProfile
		}
	}
	return nil
}

func (r Rule) validActionChoices(groups map[string]ServerGroup) bool {
	if r.ActionChoices == nil {
		return true
	}
	if len(r.ActionChoices) < 2 || len(r.ActionChoices) > 64 || r.Failure.Kind != "BLOCK" {
		return false
	}
	seen := make(map[RouteAction]bool, len(r.ActionChoices))
	checked := false
	for _, a := range r.ActionChoices {
		if seen[a] {
			return false
		}
		seen[a] = true
		switch a.Kind {
		case "DIRECT":
			if a.TargetID != "" {
				return false
			}
		case "GROUP":
			g, ok := groups[a.TargetID]
			if !ok {
				return false
			}
			switch {
			case g.Strategy == "fallback" && g.HealthCheck == HealthCheckHTTPS204:
				checked = true
			case g.Strategy == "select" && g.SelectedID != "":
			default:
				return false
			}
		default:
			return false
		}
	}
	return checked && seen[r.Action]
}

var countryCode = regexp.MustCompile(`^[a-z]{2}$`)
var label = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func ValidDomain(s string) bool {
	if len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if !label.MatchString(l) {
			return false
		}
	}
	return true
}

func (c Condition) valid(ids map[string]string, bypass bool, depth int, budget *int) bool {
	if depth > 5 || *budget <= 0 {
		return false
	}
	*budget--
	if c.Op == "AND" || c.Op == "OR" || c.Op == "NOT" {
		if c.Value != "" || len(c.Children) == 0 || c.Op == "NOT" && (len(c.Children) != 1 || bypass) {
			return false
		}
		for _, child := range c.Children {
			if !child.valid(ids, bypass, depth+1, budget) {
				return false
			}
		}
		return true
	}
	v := c.Value
	if c.Children != nil || v == "" || len(v) > 253 || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return false
	}
	if bypass && c.Op != "device" && c.Op != "device_group" && c.Op != "source_cidr" {
		return false
	}
	switch c.Op {
	case "device":
		return ids[v] == "device"
	case "device_group":
		return ids[v] == "devices"
	case "list":
		return ids[v] == "source"
	case "service":
		return ids[v] == "service"
	case "domain", "suffix":
		return ValidDomain(v)
	case "keyword", "geosite", "process_name":
		return ValidID(v)
	case "geoip", "geoip_no_resolve":
		return ValidID(v) && !strings.EqualFold(v, "lan")
	case "regex":
		_, err := regexp.Compile(v)
		return err == nil
	case "ip":
		ip, err := netip.ParseAddr(v)
		return err == nil && ip.Zone() == ""
	case "cidr", "cidr_no_resolve", "source_cidr":
		prefix, err := netip.ParsePrefix(v)
		return err == nil && prefix == prefix.Masked()
	case "protocol":
		return v == "tcp" || v == "udp"
	case "port", "source_port":
		lo, hi, pair := strings.Cut(v, "-")
		a, e := strconv.ParseUint(lo, 10, 16)
		if e != nil || a == 0 {
			return false
		}
		if !pair {
			return true
		}
		b, e := strconv.ParseUint(hi, 10, 16)
		return e == nil && a <= b
	}
	return false
}
