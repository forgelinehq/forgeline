//go:build !windows

package server

import (
	"os/exec"
	"syscall"
	"time"
)

// ownProcessGroup starts the agent in a group of its own and kills the whole group when the run is cancelled, so the shell
// or MCP programs it started do not outlive it on the server.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second // a child that keeps the pipes open must not hold the run
}
