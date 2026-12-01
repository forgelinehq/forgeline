//go:build !windows

package main

import (
	"os"
	"syscall"
)

// reexec replaces this process with the program at exe, with the same arguments and environment. The process keeps its
// id, so a supervisor sees no restart. It returns only if that fails.
func reexec(exe string) error {
	return syscall.Exec(exe, os.Args, os.Environ())
}
