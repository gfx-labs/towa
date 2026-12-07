//go:build !windows

package shell

func defaultProgram() string {
	return "bash"
}
