package profilecmd

import (
	"context"
	"net/netip"
	"slices"
	"testing"

	"github.com/miekg/dns"
	c "github.com/wellboard/wellboard/internal/contracts"
	"github.com/wellboard/wellboard/internal/routing"
)

func TestDNSForecast(t *testing.T) {
	query := func(ctx context.Context, name string, kind uint16) (dnsAnswer, error) {
		if kind == dns.TypeAAAA {
			return dnsAnswer{Answer: []dnsRecord{{name, kind, 0, "2001:db8::1"}}}, nil
		}
		return dnsAnswer{Answer: []dnsRecord{{"unrelated.test", kind, 10, "192.0.2.9"}, {"Alias.test.", kind, 120, "192.0.2.1"}, {name, 5, 45, "alias.test."}, {"alias.test", kind, 90, "192.0.2.1"}}}, nil
	}
	rows, w := forecastDNS("dual.test", 0, query, true)
	if len(w) != 0 || len(rows) != 2 || rows[0].ttl != 45 || rows[0].cname != "alias.test" || rows[1].ttl != 0 {
		t.Fatal(rows, w)
	}
	cfg := routing.Compile(routing.Profile{Rules: []routing.Rule{{ID: "v4", Stage: routing.User, When: routing.Is("ip", "192.0.2.0/24"), Action: routing.Action{Kind: routing.Block}}}, Default: routing.Action{Kind: routing.Direct}}, nil, routing.Sources{})
	r := c.Route{Revision: 42}
	if addAddressRoutes(&r, &cfg, routing.Flow{Domain: "dual.test"}, rows) != nil || !r.Ambiguous || r.Addresses[0].Kind != "BLOCK" || r.Addresses[1].Kind != "DIRECT" || *r.Addresses[0].TTL != 45 || *r.Addresses[1].TTL != 0 {
		t.Fatal(r)
	}
	for _, family := range []int{4, 6} {
		single, w := forecastDNS("dual.test", family, query, true)
		if len(w) > 0 || len(single) != 1 || single[0].ip.Is4() != (family == 4) {
			t.Fatal(family)
		}
	}
	rows, w = forecastDNS("dual.test", 0, func(ctx context.Context, name string, k uint16) (dnsAnswer, error) {
		if k == dns.TypeAAAA {
			return dnsAnswer{}, context.DeadlineExceeded
		}
		return query(ctx, name, k)
	}, true)
	if !slices.Equal(w, []string{"dns_timeout:AAAA"}) || len(rows) != 1 || rows[0].ip != netip.MustParseAddr("192.0.2.1") {
		t.Fatal(rows, w)
	}
	if _, err := addressesFor("dual.test", 1, []dnsRecord{{"dual.test", 5, 12, "dual.test"}}); err == nil {
		t.Fatal("loop")
	}
}
