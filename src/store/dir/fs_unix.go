//go:build linux || darwin

package dir

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"uuid"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/support/filelock"
)

// leaseName is the file in a session's directory whose lock is the lease.
// It holds the pid of the process that took it, for the error another
// process gets. The kernel drops the lock when that process ends however
// it ends, so a lease is never left behind.
const leaseName = "lease"

type logHandle struct {
	file   *os.File
	format logFormat
}

func (h *logHandle) Close() error { return h.file.Close() }

// lockRoot orders changes to the root namespace, including making an
// index. It is never acquired while holding a session log lock.
func (s *Store) lockRoot(how filelock.Mode) (io.Closer, error) {
	f, err := os.Open(s.root)
	if err != nil {
		return nil, err
	}
	if err := filelock.Lock(f, how); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// lockDir takes an exclusive lock on a directory without waiting.
func lockDir(_, path string) (io.Closer, error) {
	d, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err := filelock.TryLock(d, filelock.Exclusive); err != nil {
		return nil, errors.Join(err, d.Close())
	}
	return d, nil
}

// openLog opens a session's log, whichever format it is in, and takes a
// lock on it, which closing the handle drops. The log is the lock for the
// whole session directory.
func (s *Store) openLog(id uuid.UUID, flag int, lock filelock.Mode) (*logHandle, error) {
	dir := s.SessionDir(id)
	var f *os.File
	var format logFormat
	for _, candidate := range s.formats {
		opened, err := os.OpenFile(logPath(dir, candidate), flag, 0)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, closeAfter(err, f)
		}
		if f != nil {
			err := &CorruptError{Path: dir, Err: errors.New("the session has a log in two formats")}
			return nil, closeAfter(closeAfter(err, f), opened)
		}
		f, format = opened, candidate
	}
	if f == nil {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", store.ErrNotFound, id)
		}
		return nil, &CorruptError{Path: dir, Err: errors.New("the session has no log")}
	}
	if err := filelock.Lock(f, lock); err != nil {
		return nil, closeAfter(fmt.Errorf("store/dir: lock %s: %w", f.Name(), err), f)
	}
	// Delete holds the lock until the files are gone, so a log with no name
	// left belongs to a session that was deleted while this call waited.
	info, err := f.Stat()
	if err != nil {
		return nil, closeAfter(err, f)
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); ok && stat.Nlink == 0 {
		return nil, closeAfter(fmt.Errorf("%w: %s", store.ErrNotFound, id), f)
	}
	return &logHandle{file: f, format: format}, nil
}

func (s *Store) lockForDelete(id uuid.UUID) (io.Closer, error) {
	return s.openLog(id, os.O_RDONLY, filelock.Exclusive)
}

func openRead(dir, name string) (*os.File, error) {
	return os.Open(filepath.Join(dir, name))
}

func (s *Store) leaseFile(id uuid.UUID) (string, error) {
	return filepath.Join(s.SessionDir(id), leaseName), nil
}

// syncDir makes the names in a directory durable.
func (s *Store) syncDir(path string) error {
	if s.noSync {
		return nil
	}
	d, err := os.Open(path)
	if err != nil {
		return err
	}
	if err := s.sync(d); err != nil {
		return errors.Join(err, d.Close())
	}
	return d.Close()
}

// cannotLink reports an error that says the file system will not link the
// two names, whatever the file: they are on two file systems, or it has no
// hard links.
func cannotLink(err error) bool {
	return errors.Is(err, syscall.EXDEV) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.ENOTSUP)
}
