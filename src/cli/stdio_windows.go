//go:build windows

package cli

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

func closeStdioFile(f *os.File) error {
	// Cancel any pending synchronous ReadFile/WriteFile on the handle so
	// Serve unblocks promptly when a context stops stdio.
	_ = windows.CancelIoEx(windows.Handle(f.Fd()), nil)
	return f.Close()
}

func isStdioAbort(err error) bool {
	return errors.Is(err, windows.ERROR_OPERATION_ABORTED)
}
