//go:build windows

package ostest

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"
)

// AbsPath returns an OS-appropriate absolute path for tests from elems.
func AbsPath(elems ...string) string {
	return filepath.Join(append([]string{`C:\`}, elems...)...)
}

// ShellToolNames returns the exposed core shell tool names on the host OS.
func ShellToolNames() (run, output, stop string) {
	return "powershell", "powershell_output", "powershell_stop"
}

// ShellCommand returns the command matching the host OS shell.
func ShellCommand(_, powershell string) string {
	return powershell
}

// Symlink creates a symbolic link, skipping on Windows when symlink creation is
// unavailable without Developer Mode or elevation.
func Symlink(t testing.TB, oldname, newname string) {
	t.Helper()
	if err := os.Symlink(oldname, newname); err != nil {
		t.Skipf("symlinks unavailable on Windows: %v", err)
	}
}

// RequirePerm asserts POSIX permission bits on Unix hosts and is a no-op on Windows.
func RequirePerm(testing.TB, fs.FileInfo, fs.FileMode, ...any) {}

// RequireSocketMode asserts Unix socket file type on Windows hosts.
func RequireSocketMode(t testing.TB, info fs.FileInfo, _ fs.FileMode) {
	t.Helper()
	require.Equal(t, fs.ModeSocket, info.Mode().Type())
}

// SupportsPOSIXPerms reports whether the host enforces POSIX permission bits.
func SupportsPOSIXPerms() bool {
	return false
}

// SkipIfOwnerReadUnpreventable skips tests whose setup relies on chmod 0000
// preventing the current user from reading the file.
func SkipIfOwnerReadUnpreventable(t testing.TB) {
	t.Helper()
	t.Skip("permissions cannot prevent owner read")
}

// SkipIfBreakawayDenied skips tests when a Windows job object forbids breakaway.
func SkipIfBreakawayDenied(t testing.TB, isError bool, text string) {
	t.Helper()
	if isError && strings.Contains(strings.ToLower(text), "access is denied") {
		t.Skip("parent job forbids breakaway processes")
	}
}

// DuplicateBlobMinSyncs returns the minimum fsync count when storing an
// already-present blob.
func DuplicateBlobMinSyncs() int64 {
	return 1
}

// DetachSysProcAttr returns process attributes that place a child outside its
// parent's job object.
func DetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB | windows.DETACHED_PROCESS,
	}
}

// Alive reports whether pid is still running.
func Alive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h) //nolint:errcheck // read-only probe
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == uint32(windows.STATUS_PENDING)
}

// Kill forcefully terminates pid.
func Kill(pid int) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h) //nolint:errcheck // best-effort cleanup
	return windows.TerminateProcess(h, 1)
}

// KillSelf terminates the current helper process.
func KillSelf() {
	_ = windows.TerminateProcess(windows.CurrentProcess(), 1)
	SleepForever()
}
