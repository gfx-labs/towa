//go:build windows

package config

import (
	"os"
	"path/filepath"
	"strings"
)

func sameEnvName(a, b string) bool {
	return strings.EqualFold(a, b)
}

func cutEnvPrefix(name, prefix string) (string, bool) {
	if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
		return name[len(prefix):], true
	}
	return "", false
}

func fallbackHomeDir(environ []string) string {
	return Getenv(environ, "USERPROFILE")
}

func fallbackUserConfigDir(environ []string) string {
	if dir := Getenv(environ, "APPDATA"); dir != "" {
		return filepath.Join(dir, "towa")
	}
	if prof := Getenv(environ, "USERPROFILE"); prof != "" {
		return filepath.Join(prof, ".config", "towa")
	}
	return ""
}

func fallbackStateCandidates() []envDirCandidate {
	return []envDirCandidate{
		{key: "LOCALAPPDATA", sub: []string{"towa"}},
		{key: "USERPROFILE", sub: []string{".local", "state", "towa"}},
	}
}

// DefaultSystemDir returns the host's default directory for system-wide configuration.
func DefaultSystemDir() string {
	if dir := os.Getenv("ProgramData"); dir != "" {
		return filepath.Join(dir, "towa")
	}
	return filepath.Join(`C:\ProgramData`, "towa")
}
