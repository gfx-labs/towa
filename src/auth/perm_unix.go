//go:build !windows

package auth

import (
	"fmt"
	"io/fs"
)

func checkFileMode(path string, info fs.FileInfo) error {
	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		return fmt.Errorf("%s has mode %04o: a token file must be readable by its owner only", path, perm)
	}
	return nil
}
