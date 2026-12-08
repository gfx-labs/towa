//go:build linux || darwin

package dir_test

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"testing"
	"uuid"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/store/dir"
	"github.com/gfx-labs/towa/src/transcript"
)

// The environment variables that turn the test binary into the process of
// TestFailedAppendLeavesNoTornRecord, whose file size limit is lowered.
const (
	envLimitRoot    = "TOWA_TEST_LIMIT_ROOT"
	envLimitSession = "TOWA_TEST_LIMIT_SESSION"
	envLimitBytes   = "TOWA_TEST_LIMIT_BYTES"
)

func handleRLimitMain() (bool, error) {
	root := os.Getenv(envLimitRoot)
	if root == "" {
		return false, nil
	}
	return true, appendOverLimit(root)
}

// appendOverLimit appends the entries on standard input with the process's
// file size limit lowered. It succeeds when the limit is what failed the
// append.
func appendOverLimit(root string) error {
	id, err := uuid.Parse(os.Getenv(envLimitSession))
	if err != nil {
		return err
	}
	size, err := strconv.ParseUint(os.Getenv(envLimitBytes), 10, 64)
	if err != nil {
		return err
	}
	var entries []transcript.Entry
	if err := json.UnmarshalRead(os.Stdin, &entries); err != nil {
		return err
	}
	s, err := dir.New(dir.Options{Root: root, Compression: dir.CompressionNone})
	if err != nil {
		return err
	}
	// Without this the kernel's signal for the limit ends the process.
	signal.Ignore(syscall.SIGXFSZ)
	var limit syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		return err
	}
	full := limit
	limit.Cur = size
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &limit); err != nil {
		return err
	}
	failed := s.Append(context.Background(), id, entries)
	if err := syscall.Setrlimit(syscall.RLIMIT_FSIZE, &full); err != nil {
		return err
	}
	switch {
	case failed == nil:
		return fmt.Errorf("append under a file size limit of %d bytes was not refused", size)
	case !errors.Is(failed, syscall.EFBIG):
		return fmt.Errorf("append under a file size limit of %d bytes: %w", size, failed)
	}
	return nil
}

// The write of an append is made to fail part way by the process's file
// size limit, which is a real short write followed by a real error. The
// limit is the whole process's, and the test binary writes files of its
// own, so another process makes that append.
func TestFailedAppendLeavesNoTornRecord(t *testing.T) {
	for _, c := range compressions {
		t.Run(string(c), func(t *testing.T) {
			root := t.TempDir()
			s := open(t, root, c)
			sess := newSession(t, s)
			id := sess.meta.ID
			whole := []transcript.Entry{sess.user("one"), sess.text("two")}
			require.NoError(t, s.Append(t.Context(), id, whole))
			path := logFile(t, s, id)
			before, err := os.ReadFile(path)
			require.NoError(t, err)

			more, err := json.Marshal([]transcript.Entry{sess.user("three"), sess.text("four")})
			require.NoError(t, err)
			cmd := exec.CommandContext(t.Context(), os.Args[0])
			// Room for the start of the next record and no more.
			cmd.Env = append(os.Environ(), envLimitRoot+"="+root, envLimitSession+"="+id.String(),
				envLimitBytes+"="+strconv.Itoa(len(before)+10))
			cmd.Stdin = bytes.NewReader(more)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))

			after, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, before, after)
			next := sess.user("five")
			require.NoError(t, s.Append(t.Context(), id, []transcript.Entry{next}))
			_, entries := load(t, s, id)
			same(t, append(whole, next), entries)
		})
	}
}
