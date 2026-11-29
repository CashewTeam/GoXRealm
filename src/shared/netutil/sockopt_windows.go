//go:build windows

package netutil

import "syscall"

const (
	ipTOSCS5Realtime = 0xA0 // DSCP CS5 (40) -> maps to Wi-Fi WMM AC_VI realtime queue
)

// LowLatencyControl configures TCP_NODELAY and DSCP CS5 IP_TOS on new Windows sockets.
func LowLatencyControl(network, address string, c syscall.RawConn) error {
	_ = c.Control(func(fd uintptr) {
		h := syscall.Handle(fd)
		_ = syscall.SetsockoptInt(h, syscall.IPPROTO_TCP, syscall.TCP_NODELAY, 1)
		_ = syscall.SetsockoptInt(h, syscall.IPPROTO_IP, syscall.IP_TOS, ipTOSCS5Realtime)
	})
	return nil
}
