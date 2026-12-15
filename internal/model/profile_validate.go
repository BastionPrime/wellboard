package model

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

var idPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

func ValidID(id string) bool { return idPattern.MatchString(id) }
func NewID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

var ErrProfile = errors.New("invalid profile")
var ErrSchema = errors.New("unsupported schema")

func (p Profile) Validate() error {
	if p.SchemaVersion != ProfileSchema {
		return ErrSchema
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
	for _, s := range p.Subscriptions {
		if !add(s.ID, s.Name, "sub") || !ValidID(s.URLRef) {
			return ErrProfile
		}
	}
	for _, w := range p.WanBindings {
		if !add(w.ID, w.Interface, "wan") || !ValidID(w.Interface) {
			return ErrProfile
		}
	}
	for _, s := range p.Servers {
		if !add(s.ID, s.Name, "server") || !ValidID(s.Type) || s.SecretRef != "" && !ValidID(s.SecretRef) || s.SubscriptionID != "" && ids[s.SubscriptionID] != "sub" || s.WanBindingID != "" && ids[s.WanBindingID] != "wan" {
			return ErrProfile
		}
	}
	for _, g := range p.ServerGroups {
		if !add(g.ID, g.Name, "group") || !ValidID(g.Strategy) || !refs("server", g.ServerIDs) {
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
		if !add(s.ID, s.Name, "service") || !refs("source", s.RuleSourceIDs) {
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
	action := func(a RouteAction) bool {
		switch a.Kind {
		case "SERVER":
			return ids[a.TargetID] == "server"
		case "GROUP":
			return ids[a.TargetID] == "group"
		case "DIRECT", "BLOCK", "BYPASS", "GEO_AUTO", "MESH":
			return a.TargetID == ""
		}
		return false
	}
	if p.DefaultAction.Kind == "BYPASS" || !action(p.DefaultAction) {
		return ErrProfile
	}
	for _, r := range p.Rules {
		if !add(r.ID, r.Name, "rule") || r.Priority < 0 || !refs("device", r.DeviceIDs) || !refs("devices", r.DeviceGroupIDs) || !refs("service", r.ServiceIDs) || !action(r.Action) {
			return ErrProfile
		}
		bypass := r.Action.Kind == "BYPASS"
		if bypass && (r.Exception || len(r.ServiceIDs) > 0 || (r.Condition == nil && len(r.DeviceIDs)+len(r.DeviceGroupIDs) == 0)) {
			return ErrProfile
		}
		if r.Condition != nil {
			budget := 128
			if !r.Condition.valid(ids, bypass, 1, &budget) {
				return ErrProfile
			}
		}
		f := r.Failure
		switch f.Kind {
		case "BLOCK", "DIRECT":
			if f.TargetID != "" || f.Final != "" {
				return ErrProfile
			}
		case "FALLBACK":
			if ids[f.TargetID] != "server" && ids[f.TargetID] != "group" || f.Final != "BLOCK" && f.Final != "DIRECT" || f.TargetID == r.Action.TargetID {
				return ErrProfile
			}
		default:
			return ErrProfile
		}
	}
	return nil
}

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
	case "keyword", "geosite":
		return ValidID(v)
	case "geoip":
		return len(v) == 2 && v[0] >= 'A' && v[0] <= 'Z' && v[1] >= 'A' && v[1] <= 'Z'
	case "regex":
		_, err := regexp.Compile(v)
		return err == nil
	case "ip":
		ip, err := netip.ParseAddr(v)
		return err == nil && ip.Zone() == ""
	case "cidr", "source_cidr":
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
