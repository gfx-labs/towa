//go:build windows

package dir

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"uuid"

	"golang.org/x/sys/windows"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/support/filelock"
)

type logHandle struct {
	file   *os.File
	lock   *lockFile
	format logFormat
}

func (h *logHandle) Close() error {
	return errors.Join(h.file.Close(), h.lock.Close())
}

// lockFile holds a lock file under .index so Windows never keeps an open
// handle on a session directory or file that is about to be renamed or removed.
type lockFile struct {
	f      *os.File
	path   string
	unlink bool
}

func (l *lockFile) Close() error {
	if l == nil || l.f == nil {
		return nil
	}
	err := l.f.Close()
	if l.unlink && l.path != "" {
		// Another opener without FILE_SHARE_DELETE keeps it alive until it closes.
		_ = os.Remove(l.path)
	}
	return err
}

func (s *Store) ensureIndex() (string, error) {
	dir := filepath.Join(s.root, indexDir)
	if err := os.MkdirAll(dir, dirMode); err != nil {
		return "", err
	}
	return dir, nil
}

// lockRoot orders changes to the root namespace, including making an index. It
// is never acquired while holding a session lock.
func (s *Store) lockRoot(how filelock.Mode) (io.Closer, error) {
	if _, err := os.Stat(s.root); err != nil {
		return nil, err
	}
	idx, err := s.ensureIndex()
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(idx, "root.lock"), os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, err
	}
	if err := filelock.Lock(f, how); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return f, nil
}

// sessionLockKey normalizes a session working directory name (.creating,
// .deleting, or final id) to one lock key so Delete's pre-rename lock matches
// Sweep's post-rename probe.
func sessionLockKey(name string) string {
	name = strings.TrimPrefix(name, ".")
	for _, suffix := range []string{creatingSuffix, deletingSuffix} {
		if trimmed, ok := strings.CutSuffix(name, suffix); ok {
			return trimmed
		}
	}
	return name
}

// lockDir takes an exclusive lock on a session work directory without waiting.
func lockDir(root, path string) (io.Closer, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	idx := filepath.Join(root, indexDir)
	if err := os.MkdirAll(idx, dirMode); err != nil {
		return nil, err
	}
	lockPath := filepath.Join(idx, "work."+sessionLockKey(filepath.Base(path))+".lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, err
	}
	if err := filelock.TryLock(f, filelock.Exclusive); err != nil {
		return nil, errors.Join(err, f.Close())
	}
	return &lockFile{f: f, path: lockPath, unlink: true}, nil
}

func (s *Store) acquireSessionLock(id uuid.UUID, lock filelock.Mode) (*lockFile, error) {
	if _, err := os.Stat(s.SessionDir(id)); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", store.ErrNotFound, id)
		}
		return nil, err
	}
	idx, err := s.ensureIndex()
	if err != nil {
		return nil, err
	}
	lockPath := filepath.Join(idx, "session."+id.String()+".lock")
	f, err := os.OpenFile(lockPath, os.O_RDWR|os.O_CREATE, fileMode)
	if err != nil {
		return nil, err
	}
	if err := filelock.Lock(f, lock); err != nil {
		return nil, errors.Join(fmt.Errorf("store/dir: lock %s: %w", lockPath, err), f.Close())
	}
	return &lockFile{f: f, path: lockPath}, nil
}

func (s *Store) openLog(id uuid.UUID, flag int, lock filelock.Mode) (*logHandle, error) {
	lf, err := s.acquireSessionLock(id, lock)
	if err != nil {
		return nil, err
	}
	dir := s.SessionDir(id)
	var f *os.File
	var format logFormat
	for _, candidate := range s.formats {
		var opened *os.File
		if flag == os.O_RDONLY {
			opened, err = openRead(dir, candidate.fileName())
		} else {
			opened, err = os.OpenFile(logPath(dir, candidate), flag, 0)
		}
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, errors.Join(closeAfter(err, f), lf.Close())
		}
		if f != nil {
			err := &CorruptError{Path: dir, Err: errors.New("the session has a log in two formats")}
			return nil, errors.Join(closeAfter(closeAfter(err, f), opened), lf.Close())
		}
		f, format = opened, candidate
	}
	if f == nil {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			lf.unlink = true
			return nil, errors.Join(fmt.Errorf("%w: %s", store.ErrNotFound, id), lf.Close())
		}
		return nil, errors.Join(&CorruptError{Path: dir, Err: errors.New("the session has no log")}, lf.Close())
	}
	return &logHandle{file: f, lock: lf, format: format}, nil
}

func (s *Store) lockForDelete(id uuid.UUID) (io.Closer, error) {
	lf, err := s.acquireSessionLock(id, filelock.Exclusive)
	if err != nil {
		return nil, err
	}
	dir := s.SessionDir(id)
	found := false
	for _, candidate := range s.formats {
		if _, err := os.Lstat(logPath(dir, candidate)); err == nil {
			if found {
				return nil, errors.Join(&CorruptError{Path: dir, Err: errors.New("the session has a log in two formats")}, lf.Close())
			}
			found = true
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, errors.Join(err, lf.Close())
		}
	}
	if !found {
		if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
			lf.unlink = true
			return nil, errors.Join(fmt.Errorf("%w: %s", store.ErrNotFound, id), lf.Close())
		}
		return nil, errors.Join(&CorruptError{Path: dir, Err: errors.New("the session has no log")}, lf.Close())
	}
	lf.unlink = true
	return lf, nil
}

// openRead opens dir/name with FILE_SHARE_DELETE on Windows (via os.OpenRoot)
// so concurrent renames or unlinks do not hit a sharing violation.
func openRead(dir, name string) (*os.File, error) {
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	f, openErr := r.Open(name)
	closeErr := r.Close()
	if openErr != nil {
		return nil, openErr
	}
	if closeErr != nil {
		return nil, errors.Join(closeErr, f.Close())
	}
	return f, nil
}

func (s *Store) leaseFile(id uuid.UUID) (string, error) {
	idx, err := s.ensureIndex()
	if err != nil {
		return "", err
	}
	return filepath.Join(idx, "lease."+id.String()+".lock"), nil
}

// syncDir is a no-op on Windows, where FlushFileBuffers on a directory
// handle returns ERROR_ACCESS_DENIED.
func (s *Store) syncDir(string) error {
	return nil
}

func cannotLink(err error) bool {
	return errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) ||
		errors.Is(err, windows.ERROR_INVALID_FUNCTION) ||
		errors.Is(err, windows.ERROR_NOT_SUPPORTED) ||
		errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_TOO_MANY_LINKS)
}
