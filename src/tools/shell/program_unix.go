//go:build !windows

package shell

import "os/exec"

func defaultProgram() string {
	return "bash"
}

func normalizeProgram(program string) string {
	return program
}

func preparePosixCommand(*exec.Cmd, Input) {}
