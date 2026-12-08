//go:build windows

package conformance

import "path/filepath"

const binaryExt = ".exe"

func absPath(elems ...string) string {
	return filepath.Join(append([]string{`C:\`}, elems...)...)
}
