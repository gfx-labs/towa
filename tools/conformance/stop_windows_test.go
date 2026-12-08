//go:build windows

package conformance

import (
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	createNewProcessGroup = 0x00000200
	ctrlBreakEvent        = 1
	errorInvalidFunction  = syscall.Errno(1)
	errorInvalidHandle    = syscall.Errno(6)
)

var procGenerateConsoleCtrlEvent = syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")

func prepareSocketCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNewProcessGroup}
}

func (p *socketProcess) stop(t *testing.T) {
	t.Helper()
	select {
	case <-p.done:
		return
	default:
	}
	r, _, callErr := procGenerateConsoleCtrlEvent.Call(uintptr(ctrlBreakEvent), uintptr(p.cmd.Process.Pid))
	if r == 0 {
		_ = p.cmd.Process.Kill()
		<-p.done
		if errors.Is(callErr, errorInvalidHandle) || errors.Is(callErr, errorInvalidFunction) {
			t.Skip("Windows console control events require a console handle")
		}
		require.NoError(t, callErr)
	}
	select {
	case <-p.done:
		require.NoError(t, p.err, "stderr:\n%s", strings.Join(p.stderr.lines(), "\n"))
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Fatal("socket daemon did not stop after CTRL_BREAK_EVENT")
	}
}
