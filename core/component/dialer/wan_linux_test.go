package dialer

import (
	"context"
	"errors"
	"golang.org/x/sys/unix"
	"net"
	"net/netip"
	"testing"
)

func TestWildcardWAN(t *testing.T) {
	pc, e := ListenPacket(context.Background(), "udp4", "0.0.0.0:0", netip.MustParseAddrPort("192.0.2.1:443"), WithRoutingMark(0x60000), WithInterface("lo"))
	if errors.Is(e, unix.EPERM) {
		t.Skip(e)
	}
	if e != nil {
		t.Fatal(e)
	}
	defer pc.Close()
	raw, e := pc.(*net.UDPConn).SyscallConn()
	if e != nil {
		t.Fatal(e)
	}
	if e = raw.Control(func(fd uintptr) {
		mark, e := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK)
		iface, err := unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
		if mark != 0x60000 || iface != "lo" || e != nil || err != nil {
			t.Error(mark, iface, e, err)
		}
	}); e != nil {
		t.Fatal(e)
	}
}
