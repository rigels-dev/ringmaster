//go:build !windows

package cli

import (
	"os/exec"
	"syscall"
)

// isolateProcessGroup starts cmd in its own process group, so
// killProcessGroup reaches every process it spawns.
func isolateProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup kills cmd and everything in its process group.
func killProcessGroup(cmd *exec.Cmd) {
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
