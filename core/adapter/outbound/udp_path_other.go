//go:build !linux

package outbound

import "net"

func observedUDPPort(net.PacketConn) uint16 { return 0 }
