//go:build !windows

package listen

import (
	"errors"
	"io/fs"
	"os"
	"syscall"
)

func chmodSocket(path string, mode fs.FileMode) error {
	return os.Chmod(path, mode)
}

func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED)
}
