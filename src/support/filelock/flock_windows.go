//go:build windows

package filelock

import (
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

// lockOffset locks one sentinel byte past ordinary file contents. Windows
// file locks are mandatory on the locked range, and callers such as store/dir
// read byte 0 from a second handle while an exclusive lock is held.
const (
	lockOffsetLow  = 0xfffffffe
	lockOffsetHigh = 0x7fffffff
)

// Lock blocks until f holds the lock. Closing the last descriptor of the
// open file releases it.
func Lock(f *os.File, mode Mode) error {
	flags, err := lockFlags(mode)
	if err != nil {
		return err
	}
	return lockFile(f, flags)
}

// TryLock takes the lock without waiting. It returns an error wrapping
// ErrHeld when another open file holds it.
func TryLock(f *os.File, mode Mode) error {
	flags, err := lockFlags(mode)
	if err != nil {
		return err
	}
	err = lockFile(f, flags|windows.LOCKFILE_FAIL_IMMEDIATELY)
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) || errors.Is(err, windows.ERROR_IO_PENDING) {
		return fmt.Errorf("%w: %s", ErrHeld, f.Name())
	}
	return err
}

func lockFlags(mode Mode) (uint32, error) {
	switch mode {
	case Shared:
		return 0, nil
	case Exclusive:
		return windows.LOCKFILE_EXCLUSIVE_LOCK, nil
	default:
		return 0, fmt.Errorf("filelock: mode %d is not valid", mode)
	}
}

func lockFile(f *os.File, flags uint32) error {
	ol := &windows.Overlapped{
		Offset:     lockOffsetLow,
		OffsetHigh: lockOffsetHigh,
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, ol)
}
