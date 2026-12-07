package config

import (
	"path/filepath"
	"slices"
	"strings"
)

type envDirCandidate struct {
	key string
	sub []string
}

// LookupEnv returns the value of name in environ and whether it is set.
// The last assignment wins, matching process environment semantics.
func LookupEnv(environ []string, name string) (string, bool) {
	for _, kv := range slices.Backward(environ) {
		k, v, ok := strings.Cut(kv, "=")
		if ok && sameEnvName(k, name) {
			return v, true
		}
	}
	return "", false
}

// Getenv returns the value of name in environ, or "" when it is not set.
func Getenv(environ []string, name string) string {
	v, _ := LookupEnv(environ, name)
	return v
}

// HomeDir returns the user's home directory from environ.
func HomeDir(environ []string) string {
	if home := Getenv(environ, "HOME"); home != "" {
		return home
	}
	return fallbackHomeDir(environ)
}

// UserConfigDir returns the user's configuration directory from environ,
// or "" when no base directory can be derived.
func UserConfigDir(environ []string) string {
	if dir := Getenv(environ, "XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "towa")
	}
	if home := Getenv(environ, "HOME"); home != "" {
		return filepath.Join(home, ".config", "towa")
	}
	return fallbackUserConfigDir(environ)
}

// UserStateDir returns the base directory for user state (without the leaf
// subdirectory such as "auth" or "sessions"), or "" when none can be derived.
// When requireAbs is true, candidate environment values must be absolute paths.
func UserStateDir(environ []string, requireAbs bool) string {
	candidates := append([]envDirCandidate{
		{key: "XDG_STATE_HOME", sub: []string{"towa"}},
		{key: "HOME", sub: []string{".local", "state", "towa"}},
	}, fallbackStateCandidates()...)
	for _, c := range candidates {
		val := Getenv(environ, c.key)
		if val == "" || (requireAbs && !filepath.IsAbs(val)) {
			continue
		}
		return filepath.Join(append([]string{val}, c.sub...)...)
	}
	return ""
}
