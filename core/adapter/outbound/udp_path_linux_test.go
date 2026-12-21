package outbound

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"testing"

	N "github.com/metacubex/mihomo/common/net"
	C "github.com/metacubex/mihomo/constant"
)

func TestUDPTransportIdentity(t *testing.T) {
	plain, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if observedUDPPort(plain) != 0 {
		t.Fatal("unmarked socket eligible")
	}
	basic := BasicOption{RoutingMark: 0x60000}
	direct := NewDirectWithOption(DirectOption{Name: "DIRECT", BasicOption: basic})
	ss, err := NewShadowSocks(ShadowSocksOption{BasicOption: basic, Name: "sample", Server: "203.0.113.2", Port: 18443, UDP: true, Cipher: "aes-128-gcm", Password: "test-only"})
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	for _, tc := range []struct {
		name    string
		adapter C.ProxyAdapter
		want    string
	}{{"direct", direct, "203.0.113.5:18673"}, {"ss", ss, "203.0.113.2:18443"}} {
		t.Run(tc.name, func(t *testing.T) {
			pc, err := tc.adapter.ListenPacketContext(context.Background(), &C.Metadata{NetWork: C.UDP, DstIP: netip.MustParseAddr("203.0.113.5"), DstPort: 18673})
			if errors.Is(err, syscall.EPERM) {
				t.Skip("SO_MARK unavailable")
			}
			if err != nil {
				t.Fatal(err)
			}
			defer pc.Close()
			v, ok := N.FindUpstream[interface {
				UDPTransport() (uint16, netip.AddrPort)
			}](pc, nil)
			if !ok {
				t.Fatal("missing UDP path")
			}
			port, peer := v.UDPTransport()
			if port == 0 || peer.String() != tc.want {
				t.Fatalf("port %d peer %s", port, peer)
			}
		})
	}
}
