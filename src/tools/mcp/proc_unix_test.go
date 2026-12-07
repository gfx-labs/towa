//go:build !windows

package mcp

import (
	"syscall"
)

func detachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// alive reports whether a process exists. A zombie counts as gone: it runs
// nothing, and its parent in the test is the server that was killed.
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	stat, err := readProcState(pid)
	return err != nil || stat != 'Z'
}

func killPID(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}
