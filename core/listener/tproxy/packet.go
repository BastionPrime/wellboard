package tproxy

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"

	"github.com/metacubex/mihomo/adapter/inbound"
	"github.com/metacubex/mihomo/common/pool"
	C "github.com/metacubex/mihomo/constant"
	"github.com/metacubex/mihomo/log"
)

type packet struct {
	pc         net.PacketConn
	lAddr      netip.AddrPort
	sessionKey string
	buf        []byte
	tunnel     C.Tunnel
	additions  []inbound.Addition
}

func (c *packet) Data() []byte {
	return c.buf
}

// WriteBack opens a new socket binding `addr` to write UDP packet back
func (c *packet) WriteBack(b []byte, addr net.Addr) (n int, err error) {
	rAddr := addr.(*net.UDPAddr).AddrPort() // tunnel's handleUDPToLocal will ensure addr is *net.UDPAddr
	tc, err := createOrGetLocalConn(rAddr, c.lAddr, c.sessionKey, c.tunnel, c.additions...)
	if err != nil {
		return
	}
	if err = tc.SetWriteDeadline(time.Now().Add(time.Second)); err != nil {
		return 0, err
	}
	n, err = tc.Write(b)
	return
}

// LocalAddr returns the source IP/Port of UDP Packet
func (c *packet) LocalAddr() net.Addr {
	return net.UDPAddrFromAddrPort(c.lAddr)
}

func (c *packet) Drop() {
	_ = pool.Put(c.buf)
	c.buf = nil
}

func (c *packet) InAddr() net.Addr {
	return c.pc.LocalAddr()
}

// this function listen at rAddr and write to lAddr
// for here, rAddr is the ip/port client want to access
// lAddr is the ip/port client opened
func createOrGetLocalConn(rAddr, lAddr netip.AddrPort, local string, tunnel C.Tunnel, additions ...inbound.Addition) (*net.UDPConn, error) {
	remote := rAddr.String()
	natTable := tunnel.NatTable()
	localConn := natTable.GetForLocalConn(local, remote)
	// localConn not exist
	if localConn == nil {
		cond, loaded := natTable.GetOrCreateLockForLocalConn(local, remote)
		if loaded {
			cond.L.Lock()
			defer cond.L.Unlock()
			if localConn = natTable.GetForLocalConn(local, remote); localConn == nil {
				return nil, fmt.Errorf("local UDP socket not ready")
			}
		} else {
			if cond == nil {
				return nil, fmt.Errorf("cond is nil, nat entry not exist")
			}
			defer func() {
				natTable.DeleteLockForLocalConn(local, remote)
				cond.Broadcast()
			}()
			conn, err := listenLocalConn(rAddr, lAddr, tunnel, additions...)
			if err != nil {
				log.Errorln("listenLocalConn failed with error: %s, packet loss (rAddr[%T]=%s lAddr[%T]=%s)", err.Error(), rAddr, remote, lAddr, local)
				return nil, err
			}
			if !natTable.AddForLocalConn(local, remote, conn) {
				conn.Close()
				return nil, net.ErrClosed
			}
			localConn = conn
		}
	}
	return localConn, nil
}

// this function listen at rAddr
// and send what received to program itself, then send to real remote
func listenLocalConn(rAddr, lAddr netip.AddrPort, tunnel C.Tunnel, additions ...inbound.Addition) (*net.UDPConn, error) {
	lc, err := dialUDP("udp", rAddr, lAddr)
	if err != nil {
		return nil, err
	}
	go readLocalPackets(lc, rAddr, lAddr, tunnel, additions...)
	return lc, nil
}

func readLocalPackets(lc *net.UDPConn, rAddr, lAddr netip.AddrPort, tunnel C.Tunnel, additions ...inbound.Addition) {
	log.Debugln("TProxy listenLocalConn rAddr=%s lAddr=%s", rAddr, lAddr)
	for {
		buf := pool.Get(pool.UDPBufferSize)
		br, err := lc.Read(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				log.Debugln("TProxy local conn listener exit.. rAddr=%s lAddr=%s", rAddr, lAddr)
				pool.Put(buf)
				return
			}
		}
		// since following localPackets are pass through this socket which listen rAddr
		// I choose current listener as packet's packet conn
		handlePacketConn(lc, tunnel, buf[:br], lAddr, rAddr, additions...)
	}
}
