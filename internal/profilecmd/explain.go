package profilecmd

import (
	"bytes"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"time"

	"github.com/wellboard/wellboard/internal/apply"
	"github.com/wellboard/wellboard/internal/cli"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/model"
	"github.com/wellboard/wellboard/internal/routing"
)

func (h helper) explain(in io.Reader, out io.Writer) error {
	var req struct {
		Plan  apply.Plan `json:"plan"`
		Query c.Request  `json:"query"`
	}
	raw, err := io.ReadAll(io.LimitReader(in, 1<<20+1))
	if err != nil || len(raw) > 1<<20 || !model.StrictJSON(raw, &req) || req.Plan.Sources == nil {
		return model.ErrProfile
	}
	p, err := cli.ReadProfile(bytes.NewReader(req.Plan.Profile))
	if err != nil {
		return err
	}
	expired := map[string]bool{}
	now := time.Now().Unix()
	for _, sub := range p.Subscriptions {
		if sub.ExpiresAt > 0 && sub.ExpiresAt <= now {
			expired[sub.ID] = true
		}
	}
	for i, s := range p.Servers {
		if expired[s.SubscriptionID] {
			p.Servers[i].Disabled = true
		}
	}
	cfg, err := h.compile(p, req.Plan)
	if err != nil {
		return err
	}
	q := req.Query
	f := routing.Flow{Device: q.DeviceID, Protocol: q.Protocol, DstPort: q.Port}
	if ip, e := netip.ParseAddr(q.Destination); e == nil {
		if ip.Zone() != "" || ip.Is4In6() || q.Family == 4 && !ip.Is4() || q.Family == 6 && !ip.Is6() {
			return model.ErrProfile
		}
		f.IP = ip
	} else if model.ValidDomain(q.Destination) {
		f.Domain = q.Destination
	} else {
		return model.ErrProfile
	}
	r, err := predictRoute(&cfg, f, q.Family, p.Revision)
	if err != nil {
		return err
	}
	if f.Domain != "" && q.Resolve {
		lookup, ipv6 := activeLookup(p.Revision)
		addresses, warnings := forecastDNS(f.Domain, q.Family, lookup, ipv6)
		r.Warnings = append(r.Warnings, warnings...)
		if err = addAddressRoutes(&r, &cfg, f, addresses); err != nil {
			return err
		}
	} else if f.Domain != "" {
		r.Warnings = append(r.Warnings, "dns_not_resolved")
	}
	return json.NewEncoder(out).Encode(r)
}

func addAddressRoutes(base *c.Route, cfg *routing.CompileResult, f routing.Flow, addresses []routeAddress) error {
	for _, a := range addresses {
		f.IP = a.ip
		row, e := predictRoute(cfg, f, 0, base.Revision)
		if e != nil {
			return e
		}
		row.TTL = &a.ttl
		row.CNAME = a.cname
		if len(base.Addresses) > 0 {
			first := base.Addresses[0]
			if row.Kind != first.Kind || row.TargetID != first.TargetID || row.WAN != first.WAN || row.RuleID != first.RuleID || row.Fallback != first.Fallback {
				base.Ambiguous = true
			}
		}
		base.Addresses = append(base.Addresses, row)
	}
	return nil
}

func predictRoute(cfg *routing.CompileResult, f routing.Flow, family int, revision uint64) (c.Route, error) {
	if f.Device != "" {
		dev, ok := cfg.NetworkPlan.Bindings[f.Device]
		if !ok {
			return c.Route{}, model.ErrProfile
		}
		for _, ip := range dev.Addresses {
			if family == 4 && !ip.Is4() || family == 6 && !ip.Is6() || f.IP.IsValid() && f.IP.Is4() != ip.Is4() {
				continue
			}
			if f.Source.IsValid() {
				f.Source = netip.Addr{}
				break
			}
			f.Source = ip
		}
	}
	d := cfg.Simulate(f)
	if d.Primary.Kind == "" || len(d.Trace) == 0 {
		return c.Route{}, model.ErrProfile
	}
	r := routeReply(d)
	r.Revision = revision
	if f.IP.IsValid() {
		r.IP = f.IP.String()
		r.Country = d.Country
		matches, checked := cfg.MatchingIPCategories(f.IP)
		r.GeoIP = &c.RouteGeoIP{Checked: checked, Matches: matches}
	}
	if f.Device != "" && !f.Source.IsValid() {
		r.Warnings = append(r.Warnings, "source_unknown")
	}
	return r, nil
}

func routeReply(d routing.Decision) c.Route {
	action := func(a routing.Action) model.RouteAction { return model.RouteAction{Kind: a.Kind, TargetID: a.Target} }
	r := c.Route{Kind: d.Action.Kind, TargetID: d.Action.Target, RuleID: d.RuleID, Primary: action(d.Primary), Fallback: action(d.Next), Available: d.Available, WAN: d.WAN}
	if r.Fallback.Kind == "" {
		r.Fallback = model.RouteAction{Kind: routing.Block}
	}
	if r.RuleID == "default" {
		r.RuleID = ""
	}
	for _, t := range d.Trace {
		reason := "no_match"
		matched := t.Reason == "first match"
		switch {
		case t.RuleID == "default":
			reason = "default"
		case matched:
			reason = "match"
		case strings.HasPrefix(t.Reason, "missing evidence:"):
			reason = "unknown"
			r.Warnings = append(r.Warnings, "incomplete:"+t.RuleID)
		}
		detail := t.Failed
		if matched {
			detail = t.Matched
		} else if reason == "unknown" {
			detail = t.Unknown
		}
		if len(detail) > 0 {
			reason += ":" + strings.Join(detail[:min(len(detail), 3)], ", ")
		}
		r.Trace = append(r.Trace, c.RouteStep{RuleID: t.RuleID, Matched: matched, Reason: reason})
		r.Reason = reason
	}
	return r
}
