//go:build unix

package netutil

import "syscall"

const (
	ipTOSCS5Realtime = 0xA0 // DSCP CS5 (40) -> maps to Wi-Fi WMM AC_VI realtime queue
)

// LowLatencyControl configures TCP_NODELAY and DSCP CS5 IP_TOS on new sockets so
// realtime frame traffic is not delayed by Nagle or routed to best-effort queues.
func LowLatencyControl(network, address string, c syscall.RawConn) error {
	_ = c.Control(func(fd uintptr) {
		_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_TCP, syscall.TCP_NODELAY, 1)
		_ = syscall.SetsockoptInt(int(fd), syscall.IPPROTO_IP, syscall.IP_TOS, ipTOSCS5Realtime)
	})
	return nil
}
