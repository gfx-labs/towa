//go:build !windows

package agentctx

import "strings"

func cutHomePrefix(path string) (string, bool) {
	if path == "~" {
		return "", true
	}
	return strings.CutPrefix(path, "~/")
}
