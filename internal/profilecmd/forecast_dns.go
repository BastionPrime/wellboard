package profilecmd

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/miekg/dns"
	"github.com/wellboard/wellboard/internal/coreclient"
	"github.com/wellboard/wellboard/internal/model"
)

type dnsRecord struct {
	Name string
	Type uint16
	TTL  uint32
	Data string
}
type dnsAnswer struct {
	Status int
	TC     bool
	Answer []dnsRecord
}
type routeAddress struct {
	ip    netip.Addr
	ttl   uint32
	cname string
}
type dnsLookup func(context.Context, string, uint16) (dnsAnswer, error)

func coreLookup(ctx context.Context, name string, kind uint16) (dnsAnswer, error) {
	var out dnsAnswer
	err := coreclient.New("/var/run/wellboard/core.sock").DNSQuery(ctx, name, dns.TypeToString[kind], &out)
	return out, err
}

func routerLookup(ctx context.Context, name string, kind uint16) (dnsAnswer, error) {
	return routerLookupAt(ctx, netip.AddrFrom4([4]byte{127, 0, 0, 1}), name, kind)
}

func routerLookupAt(ctx context.Context, resolver netip.Addr, name string, kind uint16) (dnsAnswer, error) {
	if !resolver.Is4() || (!resolver.IsPrivate() && resolver != netip.AddrFrom4([4]byte{127, 0, 0, 1})) {
		return dnsAnswer{}, errSetupConflict
	}
	endpoint := netip.AddrPortFrom(resolver, 53).String()
	var q dns.Msg
	q.SetQuestion(dns.Fqdn(name), kind)
	var a *dns.Msg
	for _, network := range []string{"udp", "tcp"} {
		var err error
		a, _, err = (&dns.Client{Net: network}).ExchangeContext(ctx, &q, endpoint)
		if err != nil {
			return dnsAnswer{}, err
		}
		if !a.Truncated {
			break
		}
	}
	out := dnsAnswer{Status: a.Rcode, TC: a.Truncated}
	for _, rr := range a.Answer {
		h := rr.Header()
		v := dnsRecord{Name: h.Name, Type: h.Rrtype, TTL: h.Ttl}
		switch data := rr.(type) {
		case *dns.A:
			v.Data = data.A.String()
		case *dns.AAAA:
			v.Data = data.AAAA.String()
		case *dns.CNAME:
			v.Data = data.Target
		default:
			continue
		}
		out.Answer = append(out.Answer, v)
	}
	return out, nil
}

func activeLookup(rev uint64) (dnsLookup, bool) {
	b, e := os.ReadFile("/var/run/wellboard-net/current")
	var plan struct {
		DNS      *uint16
		IPv6     bool
		Contract struct{ Revision uint64 }
	}
	if e != nil || json.Unmarshal(b, &plan) != nil || plan.DNS == nil || plan.Contract.Revision != rev {
		return nil, false
	}
	if *plan.DNS != 0 {
		return coreLookup, plan.IPv6
	}
	return routerLookup, plan.IPv6
}

func addressesFor(name string, kind uint16, records []dnsRecord) ([]routeAddress, error) {
	owner := dns.CanonicalName(name)
	seen := map[string]bool{}
	ttl := ^uint32(0)
	cname := ""
	for {
		if seen[owner] || len(seen) > 8 {
			return nil, model.ErrProfile
		}
		seen[owner] = true
		target := ""
		var addresses []routeAddress
		for _, rr := range records {
			if dns.CanonicalName(rr.Name) != owner {
				continue
			}
			if rr.Type == dns.TypeCNAME {
				next := dns.CanonicalName(rr.Data)
				if !model.ValidDomain(strings.TrimSuffix(next, ".")) || target != "" && target != next {
					return nil, model.ErrProfile
				}
				target = next
				ttl = min(ttl, rr.TTL)
				continue
			}
			if rr.Type != kind {
				continue
			}
			ip, err := netip.ParseAddr(rr.Data)
			if err != nil || ip.Zone() != "" || ip.Is4In6() || (kind == dns.TypeA) != ip.Is4() {
				return nil, model.ErrProfile
			}
			addresses = append(addresses, routeAddress{ip, min(ttl, rr.TTL), cname})
		}
		if target == "" {
			return addresses, nil
		}
		if len(addresses) > 0 {
			return nil, model.ErrProfile
		}
		owner = target
		cname = strings.TrimSuffix(target, ".")
	}
}

func forecastDNS(name string, family int, lookup dnsLookup, ipv6 bool) ([]routeAddress, []string) {
	if lookup == nil {
		return nil, []string{"dns_unavailable"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
	defer cancel()
	type result struct {
		rows    []routeAddress
		warning string
	}
	results := make(chan result, 2)
	pending := 0
	var warnings []string
	for _, kind := range []uint16{dns.TypeA, dns.TypeAAAA} {
		if family == 4 && kind != dns.TypeA || family == 6 && kind != dns.TypeAAAA {
			continue
		}
		if kind == dns.TypeAAAA && !ipv6 {
			warnings = append(warnings, "ipv6_disabled")
			continue
		}
		pending++
		go func() {
			var res result
			defer func() { results <- res }()
			a, e := lookup(ctx, name, kind)
			suffix := ":" + dns.TypeToString[kind]
			switch {
			case errors.Is(e, context.DeadlineExceeded) || ctx.Err() != nil:
				res.warning = "dns_timeout" + suffix
			case e != nil || a.TC:
				res.warning = "dns_unavailable" + suffix
			case a.Status == dns.RcodeNameError:
				res.warning = "dns_nxdomain" + suffix
			case a.Status != dns.RcodeSuccess:
				res.warning = "dns_failed" + suffix
			default:
				res.rows, e = addressesFor(name, kind, a.Answer)
				if e != nil {
					res.warning = "dns_invalid" + suffix
				} else if len(res.rows) == 0 {
					res.warning = "dns_empty" + suffix
				}
			}
		}()
	}
	byIP := map[netip.Addr]routeAddress{}
	for range pending {
		res := <-results
		if res.warning != "" {
			warnings = append(warnings, res.warning)
		}
		for _, row := range res.rows {
			if prev, ok := byIP[row.ip]; !ok || row.ttl < prev.ttl {
				byIP[row.ip] = row
			}
		}
	}
	var out []routeAddress
	for _, row := range byIP {
		out = append(out, row)
	}
	slices.SortFunc(out, func(a, b routeAddress) int { return a.ip.Compare(b.ip) })
	if len(out) > 32 {
		warnings = append(warnings, "dns_truncated")
		out = out[:32]
	}
	slices.Sort(warnings)
	return out, warnings
}
