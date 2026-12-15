package dns

import (
	"context"
	"github.com/metacubex/mihomo/component/fakeip"
	C "github.com/metacubex/mihomo/constant"
	icontext "github.com/metacubex/mihomo/context"
	D "github.com/miekg/dns"
	"net/netip"
	"testing"
)

func TestProtectedFakeIP(t *testing.T) {
	pool, e := fakeip.New(fakeip.Options{IPNet: netip.MustParsePrefix("198.18.0.0/16"), Size: 32})
	if e != nil {
		t.Fatal(e)
	}
	m := NewEnhancer(EnhancerConfig{EnhancedMode: C.DNSFakeIP, FakeIPPool: pool, FakeIPSkipper: &fakeip.Skipper{}, ProtectedClients: []netip.Prefix{netip.MustParsePrefix("192.0.2.0/24")}})
	h := newHandler(nil, m)
	src := netip.MustParseAddr("192.0.2.1")
	query := func(ip netip.Addr) *D.Msg {
		msg, e := h(icontext.NewDNSContext(context.WithValue(context.Background(), dnsClientKey{}, ip)), new(D.Msg).SetQuestion("a.test.", D.TypeA))
		if e != nil {
			t.Fatal(e)
		}
		return msg
	}
	if query(src).Rcode != D.RcodeSuccess || query(netip.MustParseAddr("203.0.113.1")).Rcode != D.RcodeRefused {
		t.Fatal("wrong view")
	}
	ip := pool.Lookup("a.test")
	if _, ok := m.FindClientHost(src, ip); !ok {
		t.Fatal("missing")
	}
	if _, ok := m.FindClientHost(src.Next(), ip); ok {
		t.Fatal("shared")
	}
}
