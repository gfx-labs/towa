//go:build !windows

package conformance

import (
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func prepareSocketCmd(*exec.Cmd) {}

func (p *socketProcess) stop(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
	default:
		require.NoError(t, p.cmd.Process.Signal(syscall.SIGTERM))
	}
	select {
	case <-p.done:
		require.NoError(t, p.err, "stderr:\n%s", strings.Join(p.stderr.lines(), "\n"))
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Fatal("socket daemon did not stop after SIGTERM")
	}
}
