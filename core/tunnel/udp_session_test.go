package tunnel

import (
	"errors"
	"net"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	C "github.com/metacubex/mihomo/constant"
)

type leaseConn struct {
	C.PacketConn
	sent, replies, closed atomic.Int32
	entered, release      chan struct{}
}

func (c *leaseConn) Close() error { c.closed.Add(1); return nil }
func (c *leaseConn) WriteTo(data []byte, _ net.Addr) (int, error) {
	c.sent.Add(1)
	return len(data), nil
}
func (c *leaseConn) WriteBack(data []byte, _ net.Addr) (int, error) {
	if c.entered != nil {
		close(c.entered)
		<-c.release
	}
	c.replies.Add(1)
	return len(data), nil
}

func testLeaseSession(t *testing.T, ip netip.Addr, port uint16) *udpSession {
	t.Helper()
	key := netip.AddrPortFrom(ip, port).String()
	s := &udpSession{key: key, source: ip, PacketSender: newPacketSender()}
	if _, loaded := natTable.GetOrCreate(key, func() C.PacketSender { return s }); loaded {
		t.Fatal("address still reserved")
	}
	t.Cleanup(s.finish)
	return s
}

func TestDeviceLeaseUDP(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.107")
	b := netip.MustParseAddr("192.0.2.114")
	next := netip.MustParseAddr("192.0.2.108")
	publish := func(ip netip.Addr) {
		UpdateRouting(nil, nil, []C.Rule{&C.CompiledRule{RouteInfo: C.RouteInfo{Devices: map[netip.Addr]string{ip: "pc1", b: "pc2"}}}}, nil, nil)
	}
	original := rules
	defer UpdateRouting(proxies, providers, original, subRules, ruleProviders)
	publish(a)
	ownerA, ownerB := currentUDPOwner(a), currentUDPOwner(b)
	if ownerA == nil || ownerB == nil {
		t.Fatal("missing device owners")
	}
	old := testLeaseSession(t, a, 5454)
	other := testLeaseSession(t, b, 5454)
	unbound := testLeaseSession(t, next, 5454)
	lateDial := testLeaseSession(t, a, 5455)
	pc := &leaseConn{entered: make(chan struct{}), release: make(chan struct{})}
	if !old.attach(pc) {
		t.Fatal("attach")
	}
	local, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	if !natTable.AddForLocalConn(old.key, "remote", local) {
		t.Fatal("missing NAT entry")
	}
	sending := sessionConn{pc, old}
	if _, err := sending.WriteTo([]byte("first"), nil); err != nil {
		t.Fatal(err)
	}
	publish(a)
	if old.revoked.Load() || currentUDPOwner(a) != ownerA {
		t.Fatal("unchanged binding was revoked")
	}
	done := make(chan error, 1)
	go func() { done <- old.reply(pc, []byte("before"), nil) }()
	<-pc.entered
	updated := make(chan struct{})
	go func() { publish(next); close(updated) }()
	deadline := time.Now().Add(2 * time.Second)
	for !old.revoked.Load() && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	select {
	case <-updated:
		t.Error("returned while reply was in flight")
	default:
	}
	close(pc.release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case <-updated:
	case <-time.After(2 * time.Second):
		t.Fatal("update blocked")
	}
	if !old.revoked.Load() || !unbound.revoked.Load() || other.revoked.Load() || currentUDPOwner(b) != ownerB || currentUDPOwner(a) != nil || currentUDPOwner(next) == nil {
		t.Fatal("wrong set of revoked sessions")
	}
	if !errors.Is(local.SetDeadline(time.Now()), net.ErrClosed) {
		t.Fatal("old local socket survived")
	}
	if lateDial.attach(&leaseConn{}) || old.enqueue(nil) {
		t.Fatal("late operation accepted")
	}
	if err := old.reply(pc, nil, nil); !errors.Is(err, net.ErrClosed) {
		t.Fatal("stale reply", err)
	}
	if _, err := sending.WriteTo(nil, nil); !errors.Is(err, net.ErrClosed) {
		t.Fatal("stale write", err)
	}
	if pc.sent.Load() != 1 || pc.replies.Load() != 1 || pc.closed.Load() != 1 {
		t.Fatal("unexpected I/O")
	}
	replacement := testLeaseSession(t, a, 5454)
	old.finish()
	got, loaded := natTable.GetOrCreate(old.key, func() C.PacketSender { return nil })
	if !loaded || got != replacement {
		t.Fatal("old cleanup removed replacement")
	}
	publish(a)
	if currentUDPOwner(a) == ownerA || !replacement.revoked.Load() || other.revoked.Load() {
		t.Fatal("address reuse was not isolated")
	}
}

type stalledUDP struct {
	C.PacketConn
	started, closed, unblock chan struct{}
}

func (c *stalledUDP) WriteTo([]byte, net.Addr) (int, error) {
	close(c.started)
	select {
	case <-c.closed:
	case <-c.unblock:
	}
	return 0, net.ErrClosed
}
func (c *stalledUDP) Close() error { close(c.closed); return nil }

func TestUDPBlockedWrite(t *testing.T) {
	s := testLeaseSession(t, netip.MustParseAddr("192.0.2.107"), 5682)
	pc := &stalledUDP{started: make(chan struct{}), closed: make(chan struct{}), unblock: make(chan struct{})}
	if !s.attach(pc) {
		t.Fatal("attach failed")
	}
	sent := make(chan error, 1)
	go func() { _, err := (sessionConn{pc, s}).WriteTo(nil, nil); sent <- err }()
	<-pc.started
	stopped := make(chan struct{})
	go func() { s.finish(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(time.Second):
		close(pc.unblock)
		<-stopped
		t.Fatal("revocation waits for write before closing socket")
	}
	if !errors.Is(<-sent, net.ErrClosed) {
		t.Fatal("write survived close")
	}
	testLeaseSession(t, s.source, 5682)
}
