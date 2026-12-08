//go:build !windows

package config

import "strings"

func sameEnvName(a, b string) bool {
	return a == b
}

func cutEnvPrefix(name, prefix string) (string, bool) {
	return strings.CutPrefix(name, prefix)
}

func fallbackHomeDir([]string) string {
	return ""
}

func fallbackUserConfigDir([]string) string {
	return ""
}

func fallbackStateCandidates() []envDirCandidate {
	return nil
}

// DefaultSystemDir returns the host's default directory for system-wide configuration.
func DefaultSystemDir() string {
	return "/etc/towa"
}
