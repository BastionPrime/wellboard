package tproxy

import (
	"github.com/metacubex/mihomo/component/nat"
	C "github.com/metacubex/mihomo/constant"
	"net"
	"net/netip"
	"testing"
	"time"
)

type keyTunnel struct {
	notify chan string
	C.Tunnel
	table  *nat.Table
	packet C.UDPPacket
	key    string
}

func (t *keyTunnel) NatTable() C.NatTable { return t.table }
func (t *keyTunnel) HandleUDPPacket(p C.UDPPacket, m *C.Metadata) {
	t.packet = p
	t.key = C.NewPacketAdapter(p, m).Key()
	if t.notify != nil {
		t.notify <- t.key
		p.Drop()
	}
}
func TestOriginalUDPAssociation(t *testing.T) {
	table := nat.New()
	tunnel := &keyTunnel{table: table}
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	local := client.LocalAddr().(*net.UDPAddr).AddrPort()
	remote := netip.MustParseAddrPort("192.0.2.15:8080")
	handlePacketConn(client, tunnel, nil, local, remote)
	original, key := tunnel.packet, tunnel.key
	handlePacketConn(client, tunnel, nil, local, netip.MustParseAddrPort("192.0.2.16:8080"))
	if tunnel.key == key {
		t.Fatal("same port, different IP shared key")
	}
	mapped := netip.MustParseAddrPort("[::ffff:192.0.2.15]:8080")
	handlePacketConn(client, tunnel, nil, local, mapped)
	if tunnel.key != key {
		t.Fatal("mapped IPv4 not normalized")
	}
	reply := netip.MustParseAddrPort("192.0.2.17:8090")
	conn, err := net.DialUDP("udp4", nil, client.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	table.GetOrCreate(key, func() C.PacketSender { return nil })
	if !table.AddForLocalConn(key, reply.String(), conn) {
		t.Fatal("missing session")
	}
	if _, err := original.WriteBack([]byte("ok"), net.UDPAddrFromAddrPort(reply)); err != nil {
		t.Fatal(err)
	}
	client.SetReadDeadline(time.Now().Add(time.Second))
	var buf [8]byte
	n, _, err := client.ReadFromUDP(buf[:])
	if err != nil || string(buf[:n]) != "ok" {
		t.Fatal("wrong cached socket", err)
	}
}

func TestLocalPacketUsesBoundDestination(t *testing.T) {
	client, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	local := client.LocalAddr().(*net.UDPAddr)
	conn, err := net.DialUDP("udp4", nil, local)
	if err != nil {
		t.Fatal(err)
	}
	bound := conn.LocalAddr().(*net.UDPAddr)
	dst := bound.AddrPort()
	sink := &keyTunnel{notify: make(chan string, 1)}
	stopped := make(chan struct{})
	go func() { defer close(stopped); readLocalPackets(conn, dst, local.AddrPort(), sink) }()
	defer func() { conn.Close(); <-stopped }()
	if _, err := client.WriteToUDP([]byte("new request"), bound); err != nil {
		t.Fatal(err)
	}
	want := C.UDPSessionKey(local, &C.Metadata{DstIP: dst.Addr(), DstPort: dst.Port()})
	select {
	case key := <-sink.notify:
		if key != want {
			t.Fatal("wrong destination for re-entry")
		}
	case <-time.After(time.Second):
		t.Fatal("missing packet")
	}
}
