//go:build !unix && !windows

package netutil

import "syscall"

// LowLatencyControl is a no-op fallback on platforms without unix/windows raw socket controls.
func LowLatencyControl(network, address string, c syscall.RawConn) error {
	return nil
}
