// Package procgroup starts a command as the leader of its own process group
// (or Windows job object) and signals the whole group, so that a command and
// everything it started can be stopped together.
package procgroup

import "os/exec"

// Start configures cmd to lead a new process group (or Windows job object) and
// starts it. Close must be called once Wait returns.
func Start(cmd *exec.Cmd) (*Group, error) {
	return startGroup(cmd)
}

// Terminate asks every process in the group to end politely. It returns
// errors.ErrUnsupported when the host cannot deliver a polite signal without a
// console, and nil when no process remains in the group.
func (g *Group) Terminate() error {
	if g == nil {
		return nil
	}
	return g.terminate()
}

// Kill forcefully stops every process in the group. A group with nobody left in
// it is not an error.
func (g *Group) Kill() error {
	if g == nil {
		return nil
	}
	return g.kill()
}

// Close releases operating system handles held for the group. Call it only
// after Wait has returned.
func (g *Group) Close() error {
	if g == nil {
		return nil
	}
	return g.close()
}
