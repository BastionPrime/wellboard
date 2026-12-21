//go:build !linux

package statistic

import "net"

func boundDevice(*net.TCPConn) string { return "" }
