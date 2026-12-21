package route

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/metacubex/mihomo/config"
	"github.com/metacubex/mihomo/hub/executor"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/tunnel"
	"github.com/metacubex/mihomo/tunnel/statistic"
)

type closeDatagram struct {
	source *net.UDPAddr
	data   string
	reply  chan string
}

func (p *closeDatagram) LocalAddr() net.Addr { return p.source }
func (p *closeDatagram) Data() []byte        { return []byte(p.data) }
func (p *closeDatagram) Drop()               {}
func (p *closeDatagram) WriteBack(b []byte, _ net.Addr) (int, error) {
	p.reply <- string(b)
	return len(b), nil
}

func TestManagedUDPReopen(t *testing.T) {
	s := newInstallSocket(t)
	switch tunnel.Status() {
	case tunnel.Suspend:
		defer tunnel.OnSuspend()
	case tunnel.Inner:
		defer tunnel.OnInnerLoading()
	}
	tunnel.OnRunning()
	echo, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	dst := echo.LocalAddr().(*net.UDPAddr).AddrPort()
	other, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	exchangeTo := func(echo *net.UDPConn, port uint16, message string) {
		dst := echo.LocalAddr().(*net.UDPAddr).AddrPort()
		t.Helper()
		source := netip.AddrPortFrom(netip.MustParseAddr("192.0.2.9"), port)
		packet := &closeDatagram{net.UDPAddrFromAddrPort(source), message, make(chan string, 1)}
		tunnel.Tunnel.HandleUDPPacket(packet, &C.Metadata{Type: C.SOCKS5, NetWork: C.UDP, SrcIP: source.Addr(), SrcPort: port, DstIP: dst.Addr(), DstPort: dst.Port()})
		echo.SetDeadline(time.Now().Add(2 * time.Second))
		var buf [32]byte
		n, peer, e := echo.ReadFromUDP(buf[:])
		if e != nil || string(buf[:n]) != message {
			t.Fatalf("outbound %s: %v", message, e)
		}
		if _, e = echo.WriteToUDP(buf[:n], peer); e != nil {
			t.Fatal(e)
		}
		select {
		case got := <-packet.reply:
			if got != message {
				t.Fatalf("wrong response for %s", message)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no response for %s", message)
		}
	}
	exchange := func(port uint16, message string) { exchangeTo(echo, port, message) }
	type pair struct{ source, dest uint16 }
	snapshot := func() map[pair]string {
		t.Helper()
		resp, err := s.client.Get("http://core/v0/connections")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			Connections []statistic.ConnectionEvent `json:"connections"`
		}
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil {
			t.Fatal("snapshot")
		}
		ids := map[pair]string{}
		for _, e := range result.Connections {
			if (e.DestinationPort == dst.Port() || e.DestinationPort == uint16(other.LocalAddr().(*net.UDPAddr).Port)) && e.Protocol == "udp" && e.SourceIP == "192.0.2.9" {
				if ids[pair{e.SourcePort, e.DestinationPort}] != "" || e.ID == "" || e.Revision != s.base.Revision {
					t.Fatal("bad UDP event")
				}
				ids[pair{e.SourcePort, e.DestinationPort}] = e.ID
			}
		}
		return ids
	}
	closeOne := func(id string, want bool) {
		t.Helper()
		resp, err := s.client.Post("http://core/v0/connection-close", "application/json", strings.NewReader(`{"id":"`+id+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var result struct {
			ID     string
			Closed *bool
		}
		if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil || result.ID != id || result.Closed == nil || *result.Closed != want {
			t.Fatalf("close failed, status=%d", resp.StatusCode)
		}
	}
	exchange(41231, "a")
	exchange(41232, "b")
	first, second, third := pair{41231, dst.Port()}, pair{41232, dst.Port()}, pair{41231, other.LocalAddr().(*net.UDPAddr).AddrPort().Port()}
	before := snapshot()
	a, b := before[first], before[second]
	if len(before) != 2 || a == "" || b == "" || a == b {
		t.Fatal("two distinct active flows required")
	}
	exchangeTo(other, 41231, "destination-2")
	three := snapshot()
	neighbor := three[third]
	if len(three) != 3 || three[first] != a || three[second] != b || neighbor == "" || neighbor == a || neighbor == b {
		t.Fatal("UDP destinations did not receive independent trackers")
	}
	table := tunnel.Tunnel.NatTable()
	key := C.UDPSessionKey(net.UDPAddrFromAddrPort(netip.MustParseAddrPort("192.0.2.9:41231")), &C.Metadata{DstIP: dst.Addr(), DstPort: dst.Port()})
	var bound []*net.UDPConn
	for _, server := range []*net.UDPConn{echo, other} {
		local, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		defer local.Close()
		if !table.AddForLocalConn(key, server.LocalAddr().String(), local) {
			t.Fatal("missing UDP session")
		}
		bound = append(bound, local)
	}
	closeOne(a, true)
	deadline := time.Now().Add(time.Second)
	for i, server := range []*net.UDPConn{echo, other} {
		for table.GetForLocalConn(key, server.LocalAddr().String()) != nil && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if table.GetForLocalConn(key, server.LocalAddr().String()) != nil {
			t.Fatal("stale local UDP mapping")
		}
		if _, err := bound[i].WriteToUDP([]byte("stale"), server.LocalAddr().(*net.UDPAddr)); !errors.Is(err, net.ErrClosed) {
			t.Fatal("local socket not closed", err)
		}
	}
	exchangeTo(other, 41231, "other-still-alive")
	if got := snapshot(); len(got) != 2 || got[second] != b || got[third] != neighbor {
		t.Fatal("unexpected remaining tracker")
	}
	closeOne(a, false)
	exchange(41232, "still-alive")
	exchange(41231, "new")
	after := snapshot()
	if len(after) != 3 || after[third] != neighbor || after[second] != b || after[first] == a || after[first] == "" {
		t.Fatal("unexpected UDP identity change")
	}
	closeOne(a, false)
	exchange(41231, "new-alive")
	closeOne(after[first], true)
	closeOne(b, true)
	closeOne(neighbor, true)
	if len(snapshot()) != 0 {
		t.Fatal("remaining flows")
	}
}

func TestManagedUDPDestinationPolicy(t *testing.T) {
	s := newInstallSocket(t)
	switch tunnel.Status() {
	case tunnel.Suspend:
		defer tunnel.OnSuspend()
	case tunnel.Inner:
		defer tunnel.OnInnerLoading()
	}
	tunnel.OnRunning()
	listen := func() *net.UDPConn {
		conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	allowed, blocked := listen(), listen()
	data := []byte(fmt.Sprintf(`{"rules":["DST-PORT,%d,REJECT","MATCH,DIRECT"],"wellboard-routes":[{"rule_id":"deny"},{"rule_id":"allow"}]}`, blocked.LocalAddr().(*net.UDPAddr).Port))
	m := config.CoreConfig{ProfileID: "test", Revision: s.base.Revision + 1, ConfigRef: "manual", SHA256: fmt.Sprintf("%x", sha256.Sum256(data)), RuleIDs: []string{"deny", "allow"}, SocketRef: "core"}
	if !executor.ApplyManifest(m, data) {
		t.Fatal("load fixture")
	}
	src := netip.MustParseAddr("192.0.2.19")
	defer func() {
		statistic.DefaultManager.Range(func(c statistic.Tracker) bool {
			if c.Info().Metadata.SrcIP == src {
				c.Close()
			}
			return true
		})
	}()
	send := func(port uint16, server *net.UDPConn, msg string, accept bool) {
		t.Helper()
		dst := server.LocalAddr().(*net.UDPAddr).AddrPort()
		packet := &closeDatagram{net.UDPAddrFromAddrPort(netip.AddrPortFrom(src, port)), msg, make(chan string, 1)}
		tunnel.Tunnel.HandleUDPPacket(packet, &C.Metadata{Type: C.SOCKS5, NetWork: C.UDP, SrcIP: src, SrcPort: port, DstIP: dst.Addr(), DstPort: dst.Port()})
		wait := 300 * time.Millisecond
		if accept {
			wait = 2 * time.Second
		}
		server.SetReadDeadline(time.Now().Add(wait))
		var buf [64]byte
		n, _, err := server.ReadFromUDP(buf[:])
		if !accept {
			if e, ok := err.(net.Error); !ok || !e.Timeout() {
				t.Fatalf("blocked destination received %q, err=%v", buf[:n], err)
			}
			return
		}
		if err != nil || string(buf[:n]) != msg {
			t.Fatalf("missing %s: %v", msg, err)
		}
	}
	send(41300, blocked, "blocked-control", false)
	send(41301, allowed, "allowed", true)
	send(41301, blocked, "blocked-after-direct", false)
	send(41301, allowed, "allowed-again", true)
	send(41300, allowed, "allowed-after-block", true)
}
