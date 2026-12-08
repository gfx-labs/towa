//go:build windows

package auth

import "io/fs"

func checkFileMode(string, fs.FileInfo) error { return nil }
