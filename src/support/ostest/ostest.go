// Package ostest provides cross-platform helpers for tests.
package ostest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TempDir creates a temporary directory via t.TempDir and resolves symlinks or
// Windows short path aliases so paths match canonical tool output.
func TempDir(t testing.TB) string {
	t.Helper()
	dir := t.TempDir()
	resolved, err := filepath.EvalSymlinks(dir)
	if err == nil {
		return resolved
	}
	return dir
}

// ShortTempDir creates a temporary directory with a short prefix and registers
// its removal with t.Cleanup.
func ShortTempDir(t testing.TB, prefix string) string {
	t.Helper()
	dir, err := os.MkdirTemp("", prefix)
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// SleepForever blocks without triggering Go's deadlock detector in child helper
// processes.
func SleepForever() {
	for {
		time.Sleep(time.Hour)
	}
}
