package statistic

import (
	"net"
	"net/netip"
	"syscall"
	"testing"
	"time"

	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/component/iface"
	"golang.org/x/sys/unix"
)

func TestSourceDevice(t *testing.T) {
	addr := netip.MustParseAddr("192.0.2.5")
	devices := map[string]*iface.Interface{
		"first":  {Name: "first", Flags: net.FlagUp, Addresses: []netip.Prefix{netip.PrefixFrom(addr, 24), netip.MustParsePrefix("2001:db8::5/64")}},
		"second": {Name: "second", Addresses: []netip.Prefix{netip.PrefixFrom(addr, 24)}},
	}
	for input, want := range map[string]string{"192.0.2.5": "first", "192.0.2.6": "", "::ffff:192.0.2.5": "first", "2001:db8::5": "first", "0.0.0.0": "", "127.0.0.1": ""} {
		if got := sourceDevice(netip.MustParseAddr(input), devices); got != want {
			t.Fatalf("%s got %s", input, got)
		}
	}
	devices["second"].Flags = net.FlagUp
	if sourceDevice(addr, devices) != "" {
		t.Fatal("ambiguous address attributed to an interface")
	}
}

func TestTransportBoundSocket(t *testing.T) {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	d := net.Dialer{Timeout: time.Second, Control: func(_, _ string, raw syscall.RawConn) error {
		var inner error
		if err := raw.Control(func(fd uintptr) { inner = unix.BindToDevice(int(fd), "lo") }); err != nil {
			return err
		}
		return inner
	}}
	c, err := d.Dial("tcp4", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if name, src := tcpTransport(N.NewDeadlineConn(c)); name != "lo" || src != "bound" {
		t.Fatal(name, src)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if name, src := tcpTransport(a); name != "" || src != "" {
		t.Fatal("invented evidence")
	}
}
