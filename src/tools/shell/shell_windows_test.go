//go:build windows

package shell_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/tools/fsops"
	"github.com/gfx-labs/towa/src/tools/shell"
	"github.com/gfx-labs/towa/src/transcript"
)

const envBreakawayRole = "TOWA_SHELL_TEST_ROLE"

func TestMain(m *testing.M) {
	switch os.Getenv(envBreakawayRole) {
	case "":
		os.Exit(m.Run())
	case "spawn-detached":
		cmd := exec.Command(os.Args[0])
		cmd.Env = append(os.Environ(), envBreakawayRole+"=hold-pipe")
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		cmd.SysProcAttr = ostest.DetachSysProcAttr()
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println(cmd.Process.Pid)
		os.Exit(0)
	case "hold-pipe":
		ostest.SleepForever()
	}
}

func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func TestRunReportsOutputAndExitStatus(t *testing.T) {
	for _, program := range []string{"", "powershell.exe", "pwsh"} {
		if program == "pwsh" {
			if _, err := exec.LookPath("pwsh"); err != nil {
				continue
			}
		}
		name := program
		if name == "" {
			name = "default"
		}
		t.Run(name, func(t *testing.T) {
			cfg, s := toolsConfig(t), &stream{}
			e := env(t, s)
			require.NoError(t, os.Mkdir(filepath.Join(e.Cwd, "sub"), 0o755))

			res, err := shell.Run(context.Background(), e, cfg, shell.Input{
				Program: program,
				Dir:     "sub",
				Command: "Write-Output 'out'; [Console]::Error.WriteLine('err'); (Get-Location).Path; exit 3",
			})
			require.NoError(t, err)
			require.Equal(t, shell.EndExited, res.End)
			require.Equal(t, 3, res.ExitCode)
			want := "out\r\nerr\r\n" + filepath.Join(e.Cwd, "sub") + "\r\n"
			if res.Output == "out\nerr\n"+filepath.Join(e.Cwd, "sub")+"\n" {
				want = res.Output
			}
			require.Equal(t, want, res.Output)
			require.Equal(t, res.Output, s.String())
			require.Equal(t, transcript.OutcomeFailed, res.Outcome())

			res, err = shell.Run(context.Background(), e, cfg, shell.Input{
				Program: program,
				Command: "cmd /c exit 7",
			})
			require.NoError(t, err)
			require.Equal(t, 7, res.ExitCode)
			require.Equal(t, transcript.OutcomeFailed, res.Outcome())

			res, err = shell.Run(context.Background(), e, cfg, shell.Input{
				Program: program,
				Command: "Write-Error 'boom'",
			})
			require.NoError(t, err)
			require.NotZero(t, res.ExitCode)
			require.Equal(t, transcript.OutcomeFailed, res.Outcome())

			res, err = shell.Run(context.Background(), e, cfg, shell.Input{
				Program: program,
				Command: "[Console]::Out.Write('aéb')",
			})
			require.NoError(t, err)
			require.Zero(t, res.ExitCode)
			require.Equal(t, "aéb", res.Output)
		})
	}
}

func TestConfinementAndValidation(t *testing.T) {
	cfg := toolsConfig(t)
	e := env(t, nil)
	outsideDir := filepath.VolumeName(e.Cwd) + `\`

	res, err := shell.Run(context.Background(), e, cfg, shell.Input{
		Command: "(Get-Location).Path",
		Dir:     outsideDir,
	})
	require.NoError(t, err)
	require.Equal(t, outsideDir, strings.TrimSpace(res.Output))

	confined := cfg
	confined.Files.Confine = true
	_, err = shell.Run(context.Background(), e, confined, shell.Input{
		Command: "Write-Output ok",
		Dir:     outsideDir,
	})
	var outside *fsops.Error
	require.ErrorAs(t, err, &outside)
	require.Equal(t, fsops.KindOutside, outside.Kind)

	_, err = shell.Run(context.Background(), e, cfg, shell.Input{
		Command: "Write-Output ok",
		Timeout: cfg.Shell.MaxTimeout + time.Second,
	})
	var bad *shell.Error
	require.ErrorAs(t, err, &bad)
	require.Equal(t, shell.KindTimeout, bad.Kind)
}

func TestCancelAndTimeoutKillProcessTree(t *testing.T) {
	cfg, s := toolsConfig(t), &stream{}
	e := env(t, s)
	cmd := fmt.Sprintf(`$p = Start-Process -PassThru -WindowStyle Hidden %s -ArgumentList '-NoLogo','-NoProfile','-NonInteractive','-Command','Start-Sleep -Seconds 300'; [Console]::Out.WriteLine($p.Id); [Console]::Out.Flush(); Wait-Process -Id $p.Id`,
		psQuote(filepath.Join(os.Getenv("SYSTEMROOT"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")))

	res := cancelWhen(t, cfg, e, shell.Input{
		Command:     cmd,
		CancelGrace: time.Second,
	}, func() bool {
		pid, err := strconv.Atoi(strings.TrimSpace(s.String()))
		return err == nil && pid > 0 && ostest.Alive(pid)
	})
	child, err := strconv.Atoi(strings.TrimSpace(res.Output))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ostest.Kill(child) })
	require.Equal(t, shell.EndCancelled, res.End)
	require.True(t, res.Started)
	require.Equal(t, transcript.OutcomeUnknown, res.Outcome())
	require.False(t, res.PipeHeld)
	require.Eventually(t, func() bool { return !ostest.Alive(child) }, 10*time.Second, 10*time.Millisecond)

	s2 := &stream{}
	e.Progress = s2.progress
	res, err = shell.Run(context.Background(), e, cfg, shell.Input{
		Command: cmd,
		Timeout: time.Second,
	})
	require.NoError(t, err)
	child2, err := strconv.Atoi(strings.TrimSpace(res.Output))
	require.NoError(t, err)
	t.Cleanup(func() { _ = ostest.Kill(child2) })
	require.Equal(t, shell.EndTimedOut, res.End)
	require.Equal(t, transcript.OutcomeFailed, res.Outcome())
	require.Eventually(t, func() bool { return !ostest.Alive(child2) }, 10*time.Second, 10*time.Millisecond)
}

func TestAProcessLeftBehindDoesNotHoldTheRun(t *testing.T) {
	cfg := toolsConfig(t)
	cfg.Shell.PipeWait = 200 * time.Millisecond
	e := env(t, nil)
	t.Setenv(envBreakawayRole, "spawn-detached")

	res, err := shell.Run(context.Background(), e, cfg, shell.Input{
		Command: "& " + psQuote(os.Args[0]),
	})
	if res.ExitCode != 0 && strings.Contains(strings.ToLower(res.Output), "access is denied") {
		t.Skip("parent job forbids breakaway processes")
	}
	require.NoError(t, err)
	child, err := strconv.Atoi(strings.TrimSpace(res.Output))
	if errors.Is(err, strconv.ErrSyntax) {
		t.Fatalf("unexpected child pid output: %q", res.Output)
	}
	require.NoError(t, err)
	t.Cleanup(func() { _ = ostest.Kill(child) })
	require.Equal(t, shell.EndExited, res.End)
	require.True(t, res.PipeHeld)
	require.Less(t, res.Duration, 10*time.Second)
}

func TestLongCommandUsesFileFallback(t *testing.T) {
	cfg := toolsConfig(t)
	e := env(t, nil)
	payload := strings.Repeat("é", 12500)
	res, err := shell.Run(context.Background(), e, cfg, shell.Input{
		Command: fmt.Sprintf("$s = %s; [Console]::Out.Write($s.Length)", psQuote(payload)),
	})
	require.NoError(t, err)
	require.Zero(t, res.ExitCode)
	require.Equal(t, strconv.Itoa(len([]rune(payload))), strings.TrimSpace(res.Output))
}

func TestCancelBeforeStartRunsNothing(t *testing.T) {
	cfg := toolsConfig(t)
	e := env(t, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, err := shell.Run(ctx, e, cfg, shell.Input{Command: "Set-Content ran 'x'"})
	require.NoError(t, err)
	require.False(t, res.Started)
	require.Equal(t, transcript.OutcomeCancelled, res.Outcome())
	require.NoFileExists(t, filepath.Join(e.Cwd, "ran"))
}

func TestOutputLimitsAndTruncate(t *testing.T) {
	cfg, s := toolsConfig(t), &stream{}
	cfg.MaxOutputBytes = 2000
	e := env(t, s)
	res, err := shell.Run(context.Background(), e, cfg, shell.Input{
		Command: "1..500 | ForEach-Object { [Console]::Out.Write($_.ToString('D5') + \"`n\") }",
	})
	require.NoError(t, err)
	const total = 500 * 6
	require.Len(t, res.Output, 1000)
	require.Len(t, res.Tail, 1000)
	require.True(t, strings.HasPrefix(res.Output, "00001\n"))
	require.True(t, strings.HasSuffix(res.Tail, "\n00500\n"))
	require.Equal(t, int64(total-2000), res.DroppedBytes)
	require.Len(t, s.String(), total)

	res, err = shell.Run(context.Background(), e, cfg, shell.Input{
		Command:        "1..500 | ForEach-Object { [Console]::Out.Write($_.ToString('D5') + \"`n\") }",
		MaxOutputBytes: 200,
	})
	require.NoError(t, err)
	require.Len(t, res.Output, 100)
	require.Len(t, res.Tail, 100)
	require.Equal(t, int64(total-200), res.DroppedBytes)

	for _, limit := range []int64{2001, -1} {
		_, err = shell.Run(context.Background(), e, cfg, shell.Input{Command: "Write-Output ok", MaxOutputBytes: limit})
		var bad *shell.Error
		require.ErrorAs(t, err, &bad)
		require.Equal(t, shell.KindOutputLimit, bad.Kind)
		require.Equal(t, int64(2000), bad.LimitBytes)
	}
	_, err = shell.Run(context.Background(), e, cfg, shell.Input{Command: "Write-Output ok", CancelGrace: -time.Second})
	var bad *shell.Error
	require.ErrorAs(t, err, &bad)
	require.Equal(t, shell.KindGrace, bad.Kind)
}

func TestGitBashExecutionAndProcessTree(t *testing.T) {
	gitBash := shell.GitBashProgram("")
	if os.Getenv("GITHUB_ACTIONS") == "true" {
		require.NotEmpty(t, gitBash, "Git Bash should be detected on GitHub Actions windows-latest")
	}
	if gitBash == "" {
		t.Skip("Git Bash is not installed")
	}

	cfg, s := toolsConfig(t), &stream{}
	e := env(t, s)
	sub := filepath.Join(e.Cwd, "sub")
	require.NoError(t, os.Mkdir(sub, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "a.txt"), []byte("a"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(sub, "b.txt"), []byte("b"), 0o600))

	res, err := shell.Run(context.Background(), e, cfg, shell.Input{
		Program: gitBash,
		Dir:     "sub",
		Login:   true,
		Command: `printf '%s:' *.txt "two words"`,
	})
	require.NoError(t, err)
	require.Equal(t, shell.EndExited, res.End)
	require.Zero(t, res.ExitCode, "output: %s", res.Output)
	require.Equal(t, "a.txt:b.txt:two words:", res.Output)

	s2 := &stream{}
	e.Progress = s2.progress
	res = cancelWhen(t, cfg, e, shell.Input{
		Program:     gitBash,
		Command:     `sleep 300 & p=$!; while [ ! -r "/proc/$p/winpid" ]; do sleep 0.01; done; cat "/proc/$p/winpid"; echo ""; wait`,
		CancelGrace: time.Second,
	}, func() bool {
		text := s2.String()
		if !strings.Contains(text, "\n") {
			return false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(text))
		return err == nil && pid > 0 && ostest.Alive(pid)
	})
	child, err := strconv.Atoi(strings.TrimSpace(res.Output))
	require.NoError(t, err, "output: %q", res.Output)
	t.Cleanup(func() { _ = ostest.Kill(child) })
	require.Equal(t, shell.EndCancelled, res.End)
	require.True(t, res.Started)
	require.False(t, res.PipeHeld)
	require.Eventually(t, func() bool { return !ostest.Alive(child) }, 10*time.Second, 10*time.Millisecond)
}
