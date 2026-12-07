//go:build windows

package shell

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/gfx-labs/towa/src/config"
)

func defaultProgram() string {
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		return pwsh
	}
	return "powershell.exe"
}

// PowerShellProgram returns the PowerShell executable for Windows: a configured
// PowerShell binary when set, or pwsh with fallback to powershell.exe.
func PowerShellProgram(configured string) string {
	if configured != "" && isPowerShell(configured) {
		return configured
	}
	return defaultProgram()
}

// GitBashProgram returns the Git Bash (or configured non-PowerShell) executable
// on Windows, or "" when Git Bash is not installed. WSL bash.exe stubs are ignored.
func GitBashProgram(configured string) string {
	if configured != "" && !isPowerShell(configured) {
		if strings.ContainsAny(configured, `/\`) {
			return configured
		}
		if executableStem(configured) != "bash" {
			if p, err := exec.LookPath(configured); err == nil {
				return p
			}
			return configured
		}
	}

	if gitPath, err := exec.LookPath("git"); err == nil {
		if resolved, err := filepath.EvalSymlinks(gitPath); err == nil {
			gitPath = resolved
		}
		cmdDir := filepath.Dir(gitPath)
		for _, root := range []string{
			filepath.Dir(cmdDir),
			filepath.Dir(filepath.Dir(cmdDir)),
		} {
			if bash := findBashInGitRoot(root); bash != "" {
				return bash
			}
		}
	}

	for _, root := range gitInstallRoots() {
		if bash := findBashInGitRoot(root); bash != "" {
			return bash
		}
	}

	if p, err := exec.LookPath("bash"); err == nil && !isWSLBash(p) && isRegularFile(p) {
		return p
	}
	return ""
}

func gitInstallRoots() []string {
	var roots []string
	addSub := func(base string, elems ...string) {
		if base == "" {
			return
		}
		roots = append(roots, filepath.Join(append([]string{base}, elems...)...))
	}
	progFiles := os.Getenv("ProgramFiles")
	if progFiles == "" {
		progFiles = `C:\Program Files`
	}
	addSub(progFiles, "Git")
	addSub(os.Getenv("ProgramW6432"), "Git")
	addSub(os.Getenv("ProgramFiles(x86)"), "Git")
	addSub(os.Getenv("LOCALAPPDATA"), "Programs", "Git")
	addSub(os.Getenv("USERPROFILE"), "scoop", "apps", "git", "current")
	return roots
}

func findBashInGitRoot(root string) string {
	if root == "" {
		return ""
	}
	for _, rel := range [][]string{
		{"bin", "bash.exe"},
		{"usr", "bin", "bash.exe"},
	} {
		candidate := filepath.Join(append([]string{root}, rel...)...)
		if isRegularFile(candidate) && !isWSLBash(candidate) {
			return candidate
		}
	}
	return ""
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func isWSLBash(path string) bool {
	clean := filepath.Clean(path)
	if abs, err := filepath.Abs(clean); err == nil {
		clean = abs
	}
	sysRoot := os.Getenv("SystemRoot")
	if sysRoot == "" {
		sysRoot = os.Getenv("WINDIR")
	}
	if sysRoot == "" {
		sysRoot = `C:\Windows`
	}
	stubs := []string{
		filepath.Join(sysRoot, "System32", "bash.exe"),
		filepath.Join(sysRoot, "Sysnative", "bash.exe"),
		filepath.Join(sysRoot, "SysWOW64", "bash.exe"),
	}
	if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
		stubs = append(stubs, filepath.Join(localAppData, "Microsoft", "WindowsApps", "bash.exe"))
	}
	for _, stub := range stubs {
		if strings.EqualFold(clean, filepath.Clean(stub)) {
			return true
		}
	}
	return false
}

func normalizeProgram(program string) string {
	if !strings.ContainsAny(program, `/\`) && executableStem(program) == "bash" {
		if gitBash := GitBashProgram(""); gitBash != "" {
			return gitBash
		}
	}
	return program
}

func preparePosixCommand(cmd *exec.Cmd, in Input) {
	if n := len(cmd.Args); n > 0 {
		if !strings.ContainsAny(cmd.Args[n-1], " \t\"") && strings.ContainsAny(cmd.Args[n-1], "*?[") {
			// Ensure Go's EscapeArg quotes single-token wildcard commands so
			// MSYS2 startup does not expand globs before bash -c runs.
			cmd.Args[n-1] = " " + cmd.Args[n-1]
		}
	}
	if in.Login {
		env := os.Environ()
		if config.Getenv(env, "CHERE_INVOKING") == "" {
			cmd.Env = setEnvVar(env, "CHERE_INVOKING", "1")
		}
	}
}

func setEnvVar(environ []string, name, value string) []string {
	for i, kv := range environ {
		k, _, ok := strings.Cut(kv, "=")
		if ok && strings.EqualFold(k, name) {
			environ[i] = name + "=" + value
			return environ
		}
	}
	return append(environ, name+"="+value)
}
