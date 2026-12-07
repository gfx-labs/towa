package shell

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// maxEncodedCommandLen caps the base64 -EncodedCommand argument below the
// 32,767-character Windows CreateProcess command-line limit before falling back
// to a temporary .ps1 script passed via -File.
const maxEncodedCommandLen = 24000

// resolveProgram returns the shell binary to run: explicit override, configured
// program, or the host default (bash on Unix; pwsh then powershell.exe on
// Windows).
func resolveProgram(configured, override string) string {
	program := override
	if program == "" {
		program = configured
	}
	if program != "" {
		return normalizeProgram(program)
	}
	return defaultProgram()
}

func executableStem(program string) string {
	if i := strings.LastIndexAny(program, `/\`); i >= 0 {
		program = program[i+1:]
	}
	base := strings.ToLower(program)
	switch filepath.Ext(base) {
	case ".exe", ".cmd":
		base = strings.TrimSuffix(base, filepath.Ext(base))
	}
	return base
}

func isPowerShell(program string) bool {
	stem := executableStem(program)
	return stem == "pwsh" || stem == "powershell"
}

func powershellScript(command string) string {
	var b strings.Builder
	b.WriteString("$ProgressPreference = 'SilentlyContinue'\n")
	b.WriteString("$utf8 = New-Object System.Text.UTF8Encoding $false\n")
	b.WriteString("$OutputEncoding = $utf8\n")
	b.WriteString("try { [Console]::InputEncoding = $utf8; [Console]::OutputEncoding = $utf8 } catch {}\n")
	b.WriteString("$null | Out-Null\n")
	b.WriteString("$global:LASTEXITCODE = 0\n")
	b.WriteString(command)
	if !strings.HasSuffix(command, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString("if ($LASTEXITCODE) { exit $LASTEXITCODE }\n")
	b.WriteString("if (-not $?) { exit 1 }\n")
	b.WriteString("exit 0\n")
	return b.String()
}

func encodeUTF16LEBase64(s string) string {
	units := utf16.Encode([]rune(s))
	buf := make([]byte, 2*len(units))
	for i, u := range units {
		binary.LittleEndian.PutUint16(buf[2*i:], u)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func prepareCommand(program string, in Input) (*exec.Cmd, func(), error) {
	noop := func() {}
	if !isPowerShell(program) {
		args := []string{"-c", in.Command}
		if in.Login {
			args = append([]string{"-l"}, args...)
		}
		cmd := exec.Command(program, args...) //nolint:gosec // configured or requested shell
		preparePosixCommand(cmd, in)
		return cmd, noop, nil
	}

	script := powershellScript(in.Command)
	args := []string{"-NoLogo"}
	if !in.Login {
		args = append(args, "-NoProfile")
	}
	args = append(args, "-NonInteractive", "-ExecutionPolicy", "Bypass")

	encoded := encodeUTF16LEBase64(script)
	if len(encoded) <= maxEncodedCommandLen {
		args = append(args, "-EncodedCommand", encoded)
		return exec.Command(program, args...), noop, nil //nolint:gosec // configured or requested shell
	}

	f, err := os.CreateTemp("", "towa-ps-*.ps1")
	if err != nil {
		return nil, noop, err
	}
	path := f.Name()
	// Windows PowerShell 5.1 defaults -File scripts without a BOM to the ANSI
	// code page instead of UTF-8.
	content := make([]byte, 0, 3+len(script))
	content = append(content, 0xEF, 0xBB, 0xBF)
	content = append(content, script...)
	_, writeErr := f.Write(content)
	if err := errors.Join(writeErr, f.Close()); err != nil {
		_ = os.Remove(path)
		return nil, noop, err
	}
	args = append(args, "-File", path)
	return exec.Command(program, args...), func() { _ = os.Remove(path) }, nil //nolint:gosec // configured or requested shell
}
