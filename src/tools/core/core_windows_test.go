//go:build windows

package core_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/core"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/tools/shell"
	"github.com/gfx-labs/towa/src/transcript"
)

func TestWindowsExposesGitBashAlongsidePowerShell(t *testing.T) {
	gitBash := shell.GitBashProgram("")
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		require.NotEmpty(t, gitBash, "Git Bash should be detected on GitHub Actions windows-latest")
	}
	if gitBash == "" {
		t.Skip("Git Bash is not installed")
	}

	loaded, err := configtest.Load(config.Sources{})
	require.NoError(t, err)
	env := tools.Env{SessionID: "win-dual", Cwd: ostest.TempDir(t)}
	jobSet := jobs.NewSet()
	defer func() { _ = jobSet.Close() }()
	set := assemble(t, env, loaded.Config.Tools, core.Deps{Reads: new(core.ReadTracker), Jobs: jobSet})

	for _, name := range []string{"powershell", "powershell_output", "powershell_stop", "bash", "bash_output", "bash_stop"} {
		_, ok := set.Set.Lookup(name)
		require.True(t, ok, "expected tool %q", name)
	}

	res := run(t, set, env, "powershell", map[string]any{
		"command": `[Console]::Out.Write("ps:" + $PSVersionTable.PSVersion.Major)`,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome, res.Parts[0].Text)
	require.True(t, strings.HasPrefix(res.Parts[0].Text, "ps:"), res.Parts[0].Text)

	res = run(t, set, env, "bash", map[string]any{
		"command": `printf 'bash:%s' "$(uname -s)"`,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome, res.Parts[0].Text)
	require.True(t, strings.HasPrefix(res.Parts[0].Text, "bash:"), res.Parts[0].Text)

	// Setting tools.shell.program to one shell keeps the sibling tool using the other.
	cfgPS := loaded.Config.Tools
	cfgPS.Shell.Program = "powershell.exe"
	setPS := assemble(t, env, cfgPS, core.Deps{Reads: new(core.ReadTracker), Jobs: jobs.NewSet()})
	res = run(t, setPS, env, "bash", map[string]any{
		"command": `printf 'bash:%s' "$(uname -s)"`,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome, res.Parts[0].Text)
	require.True(t, strings.HasPrefix(res.Parts[0].Text, "bash:"), res.Parts[0].Text)

	cfgBash := loaded.Config.Tools
	cfgBash.Shell.Program = gitBash
	setBash := assemble(t, env, cfgBash, core.Deps{Reads: new(core.ReadTracker), Jobs: jobs.NewSet()})
	res = run(t, setBash, env, "powershell", map[string]any{
		"command": `[Console]::Out.Write("ps:" + $PSVersionTable.PSVersion.Major)`,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome, res.Parts[0].Text)
	require.True(t, strings.HasPrefix(res.Parts[0].Text, "ps:"), res.Parts[0].Text)

	// Background jobs started by bash report through bash_output on the same job set.
	res = run(t, set, env, "bash", map[string]any{
		"command":           "echo bg-from-bash; exit 0",
		"run_in_background": true,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome)
	res = run(t, set, env, "bash_output", map[string]any{
		"job_id": "bg1",
		"block":  true,
	})
	require.Equal(t, transcript.OutcomeCompleted, res.Outcome)
	require.Contains(t, res.Parts[0].Text, "bg-from-bash")
}

func TestWindowsGitBashDiscoverySkipsWSLBashAndFindsGitInstall(t *testing.T) {
	loaded, err := configtest.Load(config.Sources{})
	require.NoError(t, err)
	env := tools.Env{Cwd: ostest.TempDir(t)}

	root := ostest.TempDir(t)
	fakeWin := filepath.Join(root, "Windows")
	fakeSys32 := filepath.Join(fakeWin, "System32")
	fakeGit := filepath.Join(root, "GitOnPath")
	fakeProgramFiles := filepath.Join(root, "ProgramFiles")
	emptyDir := filepath.Join(root, "Empty")
	fakeLocal := filepath.Join(root, "LocalAppData")
	fakeUser := filepath.Join(root, "UserProfile")
	for _, dir := range []string{fakeSys32, emptyDir, fakeLocal, fakeUser} {
		require.NoError(t, os.MkdirAll(dir, 0o755))
	}
	require.NoError(t, os.WriteFile(filepath.Join(fakeSys32, "bash.exe"), []byte("wsl"), 0o600))

	t.Setenv("SystemRoot", fakeWin)
	t.Setenv("WINDIR", fakeWin)
	t.Setenv("ProgramFiles", emptyDir)
	t.Setenv("ProgramW6432", emptyDir)
	t.Setenv("ProgramFiles(x86)", emptyDir)
	t.Setenv("LOCALAPPDATA", fakeLocal)
	t.Setenv("USERPROFILE", fakeUser)
	t.Setenv("PATH", fakeSys32)

	assertTools := func(want, absent []string) {
		t.Helper()
		set := assemble(t, env, loaded.Config.Tools, core.Deps{Reads: new(core.ReadTracker), Jobs: jobs.NewSet()})
		for _, name := range want {
			_, ok := set.Set.Lookup(name)
			require.True(t, ok, "expected tool %q", name)
		}
		for _, name := range absent {
			_, ok := set.Set.Lookup(name)
			require.False(t, ok, "unexpected tool %q", name)
		}
	}

	// Only WSL System32\bash.exe is present: expose powershell* only.
	assertTools(
		[]string{"powershell", "powershell_output", "powershell_stop"},
		[]string{"bash", "bash_output", "bash_stop"},
	)

	// Derive Git Bash from git.exe on PATH even when WSL System32\bash.exe precedes it on PATH.
	require.NoError(t, os.MkdirAll(filepath.Join(fakeGit, "cmd"), 0o755))
	require.NoError(t, os.MkdirAll(filepath.Join(fakeGit, "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fakeGit, "cmd", "git.exe"), []byte("git"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(fakeGit, "bin", "bash.exe"), []byte("git-bash"), 0o600))
	t.Setenv("PATH", fakeSys32+string(os.PathListSeparator)+filepath.Join(fakeGit, "cmd"))
	assertTools(
		[]string{"powershell", "powershell_output", "powershell_stop", "bash", "bash_output", "bash_stop"},
		nil,
	)

	// Remove git from PATH and discover via %ProgramFiles%\Git\bin\bash.exe.
	t.Setenv("PATH", fakeSys32)
	require.NoError(t, os.MkdirAll(filepath.Join(fakeProgramFiles, "Git", "bin"), 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(fakeProgramFiles, "Git", "bin", "bash.exe"), []byte("git-bash"), 0o600))
	t.Setenv("ProgramFiles", fakeProgramFiles)
	assertTools(
		[]string{"powershell", "powershell_output", "powershell_stop", "bash", "bash_output", "bash_stop"},
		nil,
	)
}
