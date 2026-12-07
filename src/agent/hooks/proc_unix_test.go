//go:build !windows

package hooks_test

import (
	"bytes"
	"fmt"
	"os"
	"syscall"
)

// alive reports whether the process exists. Zombies left under container PID 1
// count as dead.
func alive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	stat, err := readProcState(pid)
	return err != nil || stat != 'Z'
}

func readProcState(pid int) (byte, error) {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return 0, err
	}
	// The state follows the command name, which is in parentheses and may
	// itself hold a parenthesis.
	end := bytes.LastIndexByte(stat, ')')
	if end < 0 || end+2 >= len(stat) {
		return 0, fmt.Errorf("unexpected /proc/%d/stat", pid)
	}
	return stat[end+2], nil
}

func killSelf() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	select {}
}
