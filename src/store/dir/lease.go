package dir

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"uuid"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/support/filelock"
)

// lease is a held lease: closing the file drops the lock.
type lease struct {
	f      *os.File
	path   string
	unlink bool
}

func (l lease) Close() error {
	err := l.f.Close()
	if l.unlink && l.path != "" {
		_ = os.Remove(l.path)
	}
	return err
}

// Lease implements store.Store.
func (s *Store) Lease(ctx context.Context, id uuid.UUID) (io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s.takeLease(id)
}

func (s *Store) takeLease(id uuid.UUID) (lease, error) {
	dir := s.SessionDir(id)
	if _, err := os.Lstat(filepath.Join(dir, metaName)); errors.Is(err, fs.ErrNotExist) {
		return lease{}, fmt.Errorf("%w: %s", store.ErrNotFound, id)
	}
	path, err := s.leaseFile(id)
	if err != nil {
		return lease{}, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return lease{}, fmt.Errorf("%w: %s", store.ErrNotFound, id)
		}
		return lease{}, err
	}
	if err := filelock.TryLock(f, filelock.Exclusive); err != nil {
		if errors.Is(err, filelock.ErrHeld) {
			return lease{}, errors.Join(&store.LeasedError{ID: id, PID: leaseHolder(f)}, f.Close())
		}
		return lease{}, errors.Join(err, f.Close())
	}
	if _, err := os.Lstat(filepath.Join(dir, metaName)); errors.Is(err, fs.ErrNotExist) {
		return lease{}, closeAfter(fmt.Errorf("%w: %s", store.ErrNotFound, id), f)
	}
	pid := []byte(strconv.Itoa(os.Getpid()) + "\n")
	if err := f.Truncate(0); err != nil {
		return lease{}, errors.Join(err, f.Close())
	}
	if _, err := f.WriteAt(pid, 0); err != nil {
		return lease{}, errors.Join(err, f.Close())
	}
	return lease{f: f, path: path}, nil
}

// leaseHolder reads the pid a lease's holder wrote, or zero.
func leaseHolder(f *os.File) int {
	buf := make([]byte, 32)
	n, _ := f.ReadAt(buf, 0)
	pid, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		return 0
	}
	return pid
}
