//go:build linux || darwin

package ostest

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

// AbsPath returns an OS-appropriate absolute path for tests from elems.
func AbsPath(elems ...string) string {
	return filepath.Join(append([]string{"/"}, elems...)...)
}

// ShellToolNames returns the exposed core shell tool names on the host OS.
func ShellToolNames() (run, output, stop string) {
	return "bash", "bash_output", "bash_stop"
}

// ShellCommand returns the command matching the host OS shell.
func ShellCommand(unix, _ string) string {
	return unix
}

// Symlink creates a symbolic link, skipping only when the host OS denies it.
func Symlink(t testing.TB, oldname, newname string) {
	t.Helper()
	require.NoError(t, os.Symlink(oldname, newname))
}

// RequirePerm asserts POSIX permission bits on Unix hosts.
func RequirePerm(t testing.TB, info fs.FileInfo, want fs.FileMode, msgAndArgs ...any) {
	t.Helper()
	require.Equal(t, want, info.Mode().Perm(), msgAndArgs...)
}

// RequireSocketMode asserts Unix socket type and mode bits on Unix hosts.
func RequireSocketMode(t testing.TB, info fs.FileInfo, perm fs.FileMode) {
	t.Helper()
	require.Equal(t, fs.ModeSocket|perm, info.Mode())
}

// SupportsPOSIXPerms reports whether the host enforces POSIX permission bits.
func SupportsPOSIXPerms() bool {
	return true
}

// SkipIfOwnerReadUnpreventable skips tests whose setup relies on chmod 0000
// preventing the current user from reading the file.
func SkipIfOwnerReadUnpreventable(t testing.TB) {
	t.Helper()
	if os.Getuid() == 0 {
		t.Skip("permissions cannot prevent owner read")
	}
}

// SkipIfBreakawayDenied skips tests when a Windows job object forbids breakaway.
func SkipIfBreakawayDenied(testing.TB, bool, string) {}

// DuplicateBlobMinSyncs returns the minimum fsync count when storing an
// already-present blob.
func DuplicateBlobMinSyncs() int64 {
	return 3
}

// DetachSysProcAttr returns process attributes that place a child outside its
// parent's process group.
func DetachSysProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setsid: true}
}

// Alive reports whether pid is still running. Zombies count as dead.
func Alive(pid int) bool {
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	stat, err := readProcState(pid)
	return err != nil || stat != 'Z'
}

// Kill forcefully terminates pid.
func Kill(pid int) error {
	return syscall.Kill(pid, syscall.SIGKILL)
}

// KillSelf terminates the current helper process with a signal or termination call.
func KillSelf() {
	_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
	SleepForever()
}
