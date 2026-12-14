//go:build windows

package cli

import (
	"os/exec"
	"strconv"
	"syscall"
)

// isolateProcessGroup starts cmd in a new process group, so a Ctrl+C in the
// console is handled by Ringmaster rather than delivered to node directly.
func isolateProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// killProcessGroup kills cmd and every process it started. Windows has no
// process-group signal, so taskkill walks the process tree.
func killProcessGroup(cmd *exec.Cmd) {
	kill := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(cmd.Process.Pid))
	if err := kill.Run(); err != nil {
		_ = cmd.Process.Kill()
	}
}
