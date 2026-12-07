//go:build !windows

package conformance

import "path/filepath"

const binaryExt = ""

func absPath(elems ...string) string {
	return filepath.Join(append([]string{"/"}, elems...)...)
}
