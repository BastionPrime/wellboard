package statistic

import (
	"net"
	"net/netip"

	N "github.com/metacubex/mihomo/common/net"
	"github.com/metacubex/mihomo/component/iface"
)

func sourceDevice(ip netip.Addr, devices map[string]*iface.Interface) string {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.Zone() != "" {
		return ""
	}
	found := ""
	for _, dev := range devices {
		if dev == nil || dev.Flags&net.FlagUp == 0 || dev.Flags&net.FlagLoopback != 0 {
			continue
		}
		for _, prefix := range dev.Addresses {
			if prefix.Addr().Unmap() != ip {
				continue
			}
			if found != "" && found != dev.Name {
				return ""
			}
			found = dev.Name
		}
	}
	return found
}

func tcpTransport(conn net.Conn) (string, string) {
	tcp, ok := N.FindUpstream[*net.TCPConn](conn, nil)
	if !ok || tcp == nil {
		return "", ""
	}
	if name := boundDevice(tcp); name != "" {
		return name, "bound"
	}
	local, ok := tcp.LocalAddr().(*net.TCPAddr)
	if !ok || local == nil {
		return "", ""
	}
	devices, err := iface.Interfaces()
	if err != nil {
		return "", ""
	}
	if name := sourceDevice(local.AddrPort().Addr(), devices); name != "" {
		return name, "local_address"
	}
	return "", ""
}
