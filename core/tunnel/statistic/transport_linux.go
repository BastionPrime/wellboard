package statistic

import (
	"golang.org/x/sys/unix"
	"net"
)

func boundDevice(conn *net.TCPConn) string {
	raw, err := conn.SyscallConn()
	if err != nil {
		return ""
	}
	var name string
	var readErr error
	err = raw.Control(func(fd uintptr) {
		name, readErr = unix.GetsockoptString(int(fd), unix.SOL_SOCKET, unix.SO_BINDTODEVICE)
	})
	if err != nil || readErr != nil {
		return ""
	}
	return name
}
