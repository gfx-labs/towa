//go:build linux || darwin

package dir_test

import (
	"io"
	"os"
	"syscall"
	"testing"
	"uuid"

	"github.com/stretchr/testify/require"
)

func holdBusyWorkDir(t *testing.T, _, busy string, _ uuid.UUID) io.Closer {
	t.Helper()
	held, err := os.Open(busy)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(held.Fd()), syscall.LOCK_EX))
	return held
}
