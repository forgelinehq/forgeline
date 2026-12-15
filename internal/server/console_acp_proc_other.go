//go:build windows

package server

import (
	"os/exec"
	"time"
)

func ownProcessGroup(cmd *exec.Cmd) { cmd.WaitDelay = 5 * time.Second }
