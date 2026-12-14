package dns

import (
	"context"
	C "github.com/metacubex/mihomo/constant"
	icontext "github.com/metacubex/mihomo/context"
	D "github.com/miekg/dns"
	"net/netip"
	"testing"
)

func TestClientIsolation(t *testing.T) {
	m := NewEnhancer(EnhancerConfig{EnhancedMode: C.DNSMapping})
	handler := withMapping(m.mapping)(func(_ *icontext.DNSContext, r *D.Msg) (*D.Msg, error) {
		for _, rr := range []string{"a.test. 30 IN A 192.0.2.1", "a.test. 30 IN AAAA 2001:db8::1"} {
			a, e := D.NewRR(rr)
			if e != nil {
				t.Fatal(e)
			}
			r.Answer = append(r.Answer, a)
		}
		return r, nil
	})
	clients := map[string]string{"10.0.0.1": "one.test", "10.0.0.2": "two.test"}
	for c, h := range clients {
		ctx := context.WithValue(context.Background(), dnsClientKey{}, netip.MustParseAddr(c))
		if _, e := handler(icontext.NewDNSContext(ctx), new(D.Msg).SetQuestion(h+".", D.TypeA)); e != nil {
			t.Fatal(e)
		}
	}
	for _, addr := range []string{"192.0.2.1", "2001:db8::1"} {
		ip := netip.MustParseAddr(addr)
		for c, h := range clients {
			if got, ok := m.FindClientHost(netip.MustParseAddr(c), ip); !ok || got != h {
				t.Fatal(c, got)
			}
		}
		if _, ok := m.FindHostByIP(ip); ok {
			t.Fatal("общая запись")
		}
	}
}
