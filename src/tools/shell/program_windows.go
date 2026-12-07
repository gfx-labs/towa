//go:build windows

package shell

import "os/exec"

func defaultProgram() string {
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		return pwsh
	}
	return "powershell.exe"
}
