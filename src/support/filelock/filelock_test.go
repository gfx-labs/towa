package filelock_test

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/support/filelock"
)

const (
	envHoldFile = "TOWA_FILELOCK_TEST_FILE"
	envHoldMode = "TOWA_FILELOCK_TEST_MODE"
)

func TestMain(m *testing.M) {
	if path := os.Getenv(envHoldFile); path != "" {
		if err := holdFromChild(path, os.Getenv(envHoldMode)); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func holdFromChild(path, modeName string) error {
	mode := filelock.Exclusive
	if modeName == "shared" {
		mode = filelock.Shared
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer f.Close() //nolint:errcheck // test child exiting
	if err := filelock.Lock(f, mode); err != nil {
		return err
	}
	if _, err := fmt.Fprintln(os.Stdout, "locked"); err != nil {
		return err
	}
	_, err = io.Copy(io.Discard, os.Stdin)
	return err
}

func spawnHolder(t *testing.T, path, mode string) func() {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), os.Args[0])
	cmd.Env = append(os.Environ(), envHoldFile+"="+path, envHoldMode+"="+mode)
	stdin, err := cmd.StdinPipe()
	require.NoError(t, err)
	stdout, err := cmd.StdoutPipe()
	require.NoError(t, err)
	cmd.Stderr = os.Stderr
	require.NoError(t, cmd.Start())

	release := func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}
	t.Cleanup(release)

	line, err := bufio.NewReader(stdout).ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, "locked\n", line)
	return release
}

func TestSharedAndExclusiveLocks(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	require.NoError(t, os.WriteFile(path, []byte("holder-data"), 0o600))

	// Multiple shared locks coexist across processes.
	releaseShared := spawnHolder(t, path, "shared")
	f, err := os.OpenFile(path, os.O_RDWR, 0o600)
	require.NoError(t, err)
	require.NoError(t, filelock.TryLock(f, filelock.Shared))
	require.ErrorIs(t, filelock.TryLock(f, filelock.Exclusive), filelock.ErrHeld)
	require.NoError(t, f.Close())
	releaseShared()

	// An exclusive lock blocks both shared and exclusive TryLocks, while a
	// second open handle can still read byte 0.
	releaseExclusive := spawnHolder(t, path, "exclusive")
	second, err := os.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = second.Close() })

	require.ErrorIs(t, filelock.TryLock(second, filelock.Shared), filelock.ErrHeld)
	require.ErrorIs(t, filelock.TryLock(second, filelock.Exclusive), filelock.ErrHeld)

	got, err := io.ReadAll(second)
	require.NoError(t, err)
	require.Equal(t, "holder-data", string(got))

	releaseExclusive()

	require.NoError(t, filelock.TryLock(second, filelock.Exclusive))
}
