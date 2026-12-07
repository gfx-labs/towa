//go:build linux || darwin

package procgroup

import (
	"os/exec"
	"syscall"
)

// Group is a running command and any descendant processes it started inside
// the group. Call Close after Wait returns to release any operating system
// handle held for it.
type Group struct {
	pid int
}

func startGroup(cmd *exec.Cmd) (*Group, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	} else {
		attr := *cmd.SysProcAttr
		attr.Setpgid = true
		cmd.SysProcAttr = &attr
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return &Group{pid: cmd.Process.Pid}, nil
}

func (g *Group) terminate() error { return g.signal(syscall.SIGTERM) }

func (g *Group) kill() error { return g.signal(syscall.SIGKILL) }

func (g *Group) close() error { return nil }

func (g *Group) signal(sig syscall.Signal) error {
	err := syscall.Kill(-g.pid, sig)
	if gone(err) {
		return nil
	}
	return err
}
