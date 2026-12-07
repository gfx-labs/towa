//go:build windows

package dir_test

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/support/filelock"
)

func holdBusyWorkDir(t *testing.T, root, busy string) io.Closer {
	t.Helper()
	idx := filepath.Join(root, ".index")
	require.NoError(t, os.MkdirAll(idx, 0o700))
	key := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(busy), "."), ".creating")
	f, err := os.OpenFile(filepath.Join(idx, "work."+key+".lock"), os.O_RDWR|os.O_CREATE, 0o600)
	require.NoError(t, err)
	require.NoError(t, filelock.TryLock(f, filelock.Exclusive))
	return f
}
