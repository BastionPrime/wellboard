package tunnel

import (
	"net"
	"net/netip"
	"sync"
	"sync/atomic"

	C "github.com/metacubex/mihomo/constant"
)

type udpOwner struct{ id string }
type udpOwners map[netip.Addr]*udpOwner

var udpBindings atomic.Pointer[udpOwners]

func currentUDPOwner(source netip.Addr) *udpOwner {
	if owners := udpBindings.Load(); owners != nil {
		return (*owners)[source.Unmap()]
	}
	return nil
}

type queuedUDP struct {
	packet C.PacketAdapter
	owner  *udpOwner
}

type udpSession struct {
	C.PacketSender
	key     string
	source  netip.Addr
	revoked atomic.Bool
	once    sync.Once
	gate    sync.RWMutex
	connMu  sync.Mutex
	pc      C.PacketConn
}

func (s *udpSession) enqueue(packet C.PacketAdapter) bool {
	s.gate.RLock()
	defer s.gate.RUnlock()
	if s.revoked.Load() {
		return false
	}
	s.Send(packet)
	return true
}

func (s *udpSession) attach(pc C.PacketConn) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.revoked.Load() {
		return false
	}
	s.pc = pc
	return true
}

type sessionConn struct {
	C.PacketConn
	session *udpSession
}

func (c sessionConn) WriteTo(data []byte, addr net.Addr) (int, error) {
	c.session.gate.RLock()
	defer c.session.gate.RUnlock()
	if c.session.revoked.Load() {
		return 0, net.ErrClosed
	}
	return c.PacketConn.WriteTo(data, addr)
}

func (s *udpSession) reply(w C.WriteBack, data []byte, addr net.Addr) error {
	s.gate.RLock()
	defer s.gate.RUnlock()
	if s.revoked.Load() {
		return net.ErrClosed
	}
	_, err := w.WriteBack(data, addr)
	return err
}

// Keep the address reserved until in-flight writes and TProxy sockets are drained.
func (s *udpSession) finish() {
	s.revoked.Store(true)
	s.once.Do(func() {
		s.connMu.Lock()
		pc := s.pc
		s.pc = nil
		s.connMu.Unlock()
		// Close must interrupt a blocked WriteTo before waiting for its read lock.
		if pc != nil {
			_ = pc.Close()
		}
		s.gate.Lock()
		s.gate.Unlock()
		s.Close()
		closeAllLocalCoon(s.key)
		natTable.Delete(s.key)
	})
}

func udpDevices(r []C.Rule) map[netip.Addr]string {
	if len(r) > 0 {
		if first, ok := r[0].(*C.CompiledRule); ok {
			return first.Devices
		}
	}
	return nil
}

// Called under configMux. Never wait for socket I/O while publishing rules.
func retireChangedUDP(before, after []C.Rule) []*udpSession {
	old, next := udpDevices(before), udpDevices(after)
	if len(old) == 0 && len(next) == 0 {
		return nil
	}
	changed := false
	for ip, id := range old {
		if next[ip] != id {
			changed = true
			break
		}
	}
	if !changed && len(old) == len(next) {
		return nil
	}
	owners := make(udpOwners, len(next))
	for ip, id := range next {
		owner := currentUDPOwner(ip)
		if owner == nil || owner.id != id {
			owner = &udpOwner{id: id}
		}
		owners[ip] = owner
	}
	udpBindings.Store(&owners)
	var retired []*udpSession
	natTable.RangeSenders(func(_ string, sender C.PacketSender) bool {
		if s, ok := sender.(*udpSession); ok && old[s.source] != next[s.source] {
			s.revoked.Store(true)
			retired = append(retired, s)
		}
		return true
	})
	return retired
}
