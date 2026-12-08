//go:build windows

package dir_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"uuid"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/support/filelock"
)

func holdBusyWorkDir(t *testing.T, root, _ string, busyID uuid.UUID) io.Closer {
	t.Helper()
	idx := filepath.Join(root, ".index")
	require.NoError(t, os.MkdirAll(idx, 0o700))
	f, err := os.OpenFile(filepath.Join(idx, "work."+busyID.String()+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(t, err)
	require.NoError(t, filelock.TryLock(f, filelock.Exclusive))
	return f
}
