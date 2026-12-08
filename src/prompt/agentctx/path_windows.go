//go:build windows

package agentctx

import "strings"

func cutHomePrefix(path string) (string, bool) {
	if path == "~" {
		return "", true
	}
	if sub, ok := strings.CutPrefix(path, "~/"); ok {
		return sub, true
	}
	return strings.CutPrefix(path, `~\`)
}
