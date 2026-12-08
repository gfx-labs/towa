package shell

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/stretchr/testify/require"
)

func decodeUTF16LE(t *testing.T, encoded string) string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	require.NoError(t, err)
	require.Zero(t, len(raw)%2)
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(raw[2*i:])
	}
	return string(utf16.Decode(units))
}

func TestPrepareCommandPowerShell(t *testing.T) {
	t.Run("encoded command", func(t *testing.T) {
		cmd, cleanup, err := prepareCommand(`C:\Program Files\PowerShell\7\pwsh.exe`, Input{
			Command: "Write-Output 'hi' # trailing comment",
		})
		require.NoError(t, err)
		defer cleanup()

		require.Equal(t, []string{
			cmd.Path,
			"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-EncodedCommand",
		}, cmd.Args[:len(cmd.Args)-1])
		script := decodeUTF16LE(t, cmd.Args[len(cmd.Args)-1])
		require.Contains(t, script, "Write-Output 'hi' # trailing comment\n")
		require.Contains(t, script, "if ($LASTEXITCODE) { exit $LASTEXITCODE }")
	})

	t.Run("login keeps profile", func(t *testing.T) {
		cmd, cleanup, err := prepareCommand("powershell.exe", Input{Command: "Get-Date", Login: true})
		require.NoError(t, err)
		defer cleanup()
		require.NotContains(t, cmd.Args, "-NoProfile")
		require.Contains(t, cmd.Args, "-EncodedCommand")
	})

	t.Run("long command falls back to utf8 bom script file", func(t *testing.T) {
		longCmd := "Write-Output '" + strings.Repeat("é", 12000) + "'"
		cmd, cleanup, err := prepareCommand("pwsh", Input{Command: longCmd})
		require.NoError(t, err)
		require.Greater(t, len(cmd.Args), 2)
		require.Equal(t, "-File", cmd.Args[len(cmd.Args)-2])

		path := cmd.Args[len(cmd.Args)-1]
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(string(data), "\xEF\xBB\xBF"))
		require.Contains(t, string(data), longCmd)

		cleanup()
		_, err = os.Stat(path)
		require.ErrorIs(t, err, os.ErrNotExist)
	})
}
