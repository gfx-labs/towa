//go:build !windows

package cli

import "os"

func closeStdioFile(f *os.File) error {
	return f.Close()
}

func defaultSystemDir() string {
	return "/etc/towa"
}

func isStdioAbort(error) bool {
	return false
}
