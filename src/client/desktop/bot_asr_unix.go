//go:build !windows

package desktop

import "os/exec"

func configureHiddenProcess(cmd *exec.Cmd) {
	// No-op on non-Windows hosts.
}
