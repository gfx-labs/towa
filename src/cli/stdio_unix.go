//go:build !windows

package cli

import "os"

func closeStdioFile(f *os.File) error {
	return f.Close()
}

func isStdioAbort(error) bool {
	return false
}
