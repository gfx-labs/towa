//go:build windows

package listen

import (
	"errors"
	"io/fs"
	"syscall"

	"golang.org/x/sys/windows"
)

func chmodSocket(string, fs.FileMode) error {
	return nil
}

func isConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, windows.WSAECONNREFUSED)
}
