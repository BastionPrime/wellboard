package outbound

import (
	"golang.org/x/sys/unix"
	"net"
)

func observedUDPPort(pc net.PacketConn) uint16 {
	conn, ok := pc.(*net.UDPConn)
	if !ok || conn == nil {
		return 0
	}
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || addr == nil || addr.Port <= 0 || addr.Port > 65535 {
		return 0
	}
	raw, err := conn.SyscallConn()
	if err != nil {
		return 0
	}
	var port uint16
	err = raw.Control(func(fd uintptr) {
		mark, e := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_MARK)
		if e != nil || mark&0x20000 == 0 {
			return
		}
		for _, opt := range []int{unix.SO_REUSEPORT, unix.SO_REUSEADDR} {
			if n, e := unix.GetsockoptInt(int(fd), unix.SOL_SOCKET, opt); e != nil || n != 0 {
				return
			}
		}
		port = uint16(addr.Port)
	})
	if err != nil {
		return 0
	}
	return port
}
