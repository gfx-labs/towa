package hooks_test

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/agent/hooks"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/transcript"
)

// long is a timeout no passing test reaches.
const long = time.Minute

const hookHelperFlag = "--towa-hook-helper"

func TestMain(m *testing.M) {
	if len(os.Args) >= 3 && os.Args[1] == hookHelperFlag {
		runHookHelper(os.Args[2], os.Args[3:])
		return
	}
	os.Exit(m.Run())
}

func runHookHelper(mode string, args []string) {
	switch mode {
	case "sleep":
		ostest.SleepForever()
	case "record":
		data, err := io.ReadAll(os.Stdin)
		if err == nil && len(args) >= 1 {
			err = os.WriteFile(args[0], data, 0o600)
			if err == nil {
				if cwd, wdErr := os.Getwd(); wdErr == nil {
					err = os.WriteFile(args[0]+".pwd", []byte(cwd+"\n"), 0o600)
				}
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_, _ = os.Stdout.WriteString(`{"decision":"allow"}` + "\n")
	case "mark":
		_, _ = io.Copy(io.Discard, os.Stdin)
		if len(args) >= 1 {
			f, err := os.OpenFile(args[0], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			_, _ = f.WriteString("ran\n")
			_ = f.Close()
		}
		_, _ = os.Stdout.WriteString(`{"decision":"allow"}` + "\n")
	case "echo":
		_, _ = io.Copy(io.Discard, os.Stdin)
		if len(args) >= 1 && args[0] != "" {
			_, _ = os.Stdout.WriteString(args[0] + "\n")
		}
	case "echo-err-exit3":
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = os.Stdout.WriteString(`{"decision":"allow"}` + "\n")
		_, _ = os.Stderr.WriteString("broken\n")
		os.Exit(3)
	case "err-exit3":
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = os.Stderr.WriteString("broken\n")
		os.Exit(3)
	case "kill":
		_, _ = io.Copy(io.Discard, os.Stdin)
		ostest.KillSelf()
	case "big":
		_, _ = io.Copy(io.Discard, os.Stdin)
		_, _ = fmt.Printf(`{"decision":"allow"}%4096s`, "")
	case "spawn-hold", "leave-holding":
		cmd := exec.Command(os.Args[0], hookHelperFlag, "sleep")
		if mode == "leave-holding" {
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		}
		if err := cmd.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(args[0], []byte(strconv.Itoa(cmd.Process.Pid)+"\n"), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			_ = cmd.Process.Kill()
			os.Exit(1)
		}
		if mode == "spawn-hold" {
			ostest.SleepForever()
		}
		_, _ = os.Stdout.WriteString(`{"decision":"allow"}` + "\n")
	}
}

func helperHook(event, mode string, extra ...string) config.Hook {
	cmd := append([]string{os.Args[0], hookHelperFlag, mode}, extra...)
	return config.Hook{Event: event, Command: cmd, Timeout: long}
}

func session(t *testing.T) hooks.Session {
	t.Helper()
	return hooks.Session{ID: "sess-1", Cwd: t.TempDir()}
}

func hook(event string, command ...string) config.Hook {
	return config.Hook{Event: event, Command: command, Timeout: long}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(data)
}

func TestEachEventSendsItsJSONAndRunsInTheSessionDirectory(t *testing.T) {
	dir := t.TempDir()
	s := session(t)
	input := jsontext.Value(`{"command":"ls"}`)
	parts := []transcript.Part{{Text: "hello"}}
	out := func(name string) string { return filepath.Join(dir, name+".json") }

	r := hooks.New([]config.Hook{
		helperHook(config.HookPreTool, "record", out("pre")),
		helperHook(config.HookPostTool, "record", out("post")),
		helperHook(config.HookPrompt, "record", out("prompt")),
		helperHook(config.HookStop, "record", out("stop")),
	})

	d, err := r.PreTool(t.Context(), s, "call-1", "Bash", input)
	require.NoError(t, err)
	require.Equal(t, hooks.Decision{Action: hooks.Allow, Input: input}, d)
	d, err = r.PostTool(t.Context(), s, "call-1", "Bash", input, transcript.OutcomeFailed, parts)
	require.NoError(t, err)
	require.Equal(t, hooks.Decision{Action: hooks.Allow}, d)
	d, err = r.Prompt(t.Context(), s, parts)
	require.NoError(t, err)
	require.Equal(t, hooks.Decision{Action: hooks.Allow}, d)
	d, err = r.Stop(t.Context(), s, "end_turn")
	require.NoError(t, err)
	require.Equal(t, hooks.Decision{Action: hooks.Allow}, d)

	head := `"session_id":"sess-1","cwd":` + strconv.Quote(s.Cwd)
	tool := `"tool":{"name":"Bash","call_id":"call-1","input":{"command":"ls"}}`
	require.JSONEq(t, `{"event":"pre_tool",`+head+`,`+tool+`}`, readFile(t, out("pre")))
	require.JSONEq(t, `{"event":"post_tool",`+head+`,`+tool+`,"result":{"outcome":"failed","parts":[{"text":"hello"}]}}`,
		readFile(t, out("post")))
	require.JSONEq(t, `{"event":"prompt",`+head+`,"prompt":[{"text":"hello"}]}`, readFile(t, out("prompt")))
	require.JSONEq(t, `{"event":"stop",`+head+`,"stop_reason":"end_turn"}`, readFile(t, out("stop")))

	ran, err := filepath.EvalSymlinks(strings.TrimSpace(readFile(t, out("pre")+".pwd")))
	require.NoError(t, err)
	want, err := filepath.EvalSymlinks(s.Cwd)
	require.NoError(t, err)
	require.Equal(t, want, ran)
}

func TestOnlyHooksForTheEventAndToolRun(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	path := func(name string) string { return filepath.Join(dir, name) }

	bash := helperHook(config.HookPreTool, "mark", path("bash"))
	bash.Tools = []string{"Bash", "shell"}
	edit := helperHook(config.HookPreTool, "mark", path("edit"))
	edit.Tools = []string{"Edit"}
	r := hooks.New([]config.Hook{
		bash, edit,
		helperHook(config.HookPreTool, "mark", path("any")),
		helperHook(config.HookPostTool, "mark", path("post")),
		helperHook(config.HookPrompt, "mark", log),
	})

	_, err := r.PreTool(t.Context(), session(t), "c", "shell", jsontext.Value(`{}`))
	require.NoError(t, err)
	require.FileExists(t, path("bash"))
	require.FileExists(t, path("any"))
	require.NoFileExists(t, path("edit"))
	require.NoFileExists(t, path("post"))
	require.NoFileExists(t, log)

	// No hook is configured for stop: that is an allow with nothing run.
	d, err := r.Stop(t.Context(), session(t), "end_turn")
	require.NoError(t, err)
	require.Equal(t, hooks.Allow, d.Action)
}

func TestADenyStopsTheHooksAfterIt(t *testing.T) {
	dir := t.TempDir()
	later := filepath.Join(dir, "later")
	r := hooks.New([]config.Hook{
		helperHook(config.HookPreTool, "echo", `{"decision":"deny","reason":"rm is not allowed here"}`),
		helperHook(config.HookPreTool, "mark", later),
	})

	d, err := r.PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{"command":"rm -rf /"}`))
	require.NoError(t, err)
	require.Equal(t, hooks.Decision{Action: hooks.Deny, Reason: "rm is not allowed here"}, d)
	require.NoFileExists(t, later)
}

func TestAChangedInputReachesTheNextHookAndTheCaller(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen.json")
	r := hooks.New([]config.Hook{
		helperHook(config.HookPreTool, "echo", `{"decision":"allow","input":{"command":"ls -la"}}`),
		helperHook(config.HookPreTool, "record", seen),
	})

	d, err := r.PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{"command":"ls"}`))
	require.NoError(t, err)
	require.Equal(t, hooks.Allow, d.Action)
	require.JSONEq(t, `{"command":"ls -la"}`, string(d.Input))
	require.Contains(t, readFile(t, seen), `"input":{"command":"ls -la"}`)
}

// Every way a hook can go wrong denies, and says which way it was.
func TestAFailedHookDeniesAndNeverAllows(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		name string
		mode string
		arg  string
		kind hooks.Kind
	}{
		// The answer on stdout says allow. The exit status wins.
		{"non-zero exit with an allow printed", "echo-err-exit3", "", hooks.KindExit},
		{"killed by host", "kill", "", hooks.KindExit},
		{"no output", "echo", "", hooks.KindOutput},
		{"not JSON", "echo", "allow", hooks.KindOutput},
		{"two answers", "echo", `{"decision":"allow"}{"decision":"allow"}`, hooks.KindOutput},
		{"unknown decision", "echo", `{"decision":"approve"}`, hooks.KindOutput},
		{"no decision", "echo", `{}`, hooks.KindOutput},
		{"unknown member", "echo", `{"decision":"allow","continue":true}`, hooks.KindOutput},
		{"deny without a reason", "echo", `{"decision":"deny"}`, hooks.KindOutput},
		{"deny with an input", "echo", `{"decision":"deny","reason":"no","input":{}}`, hooks.KindOutput},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := hooks.New([]config.Hook{helperHook(config.HookPreTool, c.mode, c.arg)})
			d, err := r.PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`))
			var herr *hooks.Error
			require.ErrorAs(t, err, &herr)
			require.Equal(t, c.kind, herr.Kind)
			require.Equal(t, hooks.Deny, d.Action)
			require.Equal(t, herr.Error(), d.Reason)
			require.Nil(t, d.Input)
		})
	}

	t.Run("exit status and stderr are reported", func(t *testing.T) {
		r := hooks.New([]config.Hook{helperHook(config.HookStop, "err-exit3")})
		_, err := r.Stop(t.Context(), session(t), "end_turn")
		var herr *hooks.Error
		require.ErrorAs(t, err, &herr)
		require.Equal(t, 3, herr.ExitCode)
		require.Equal(t, "broken\n", herr.Stderr)
		require.Equal(t, 0, herr.Index)
		require.Equal(t, config.HookStop, herr.Event)
	})

	t.Run("a command that does not exist", func(t *testing.T) {
		r := hooks.New([]config.Hook{hook(config.HookPrompt, filepath.Join(dir, "no-such-command"))})
		d, err := r.Prompt(t.Context(), session(t), []transcript.Part{{Text: "hi"}})
		var herr *hooks.Error
		require.ErrorAs(t, err, &herr)
		require.Equal(t, hooks.KindStart, herr.Kind)
		require.True(t, errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound), "unexpected error: %v", err)
		require.Equal(t, hooks.Deny, d.Action)
	})

	t.Run("an input from a hook that is not pre_tool", func(t *testing.T) {
		r := hooks.New([]config.Hook{helperHook(config.HookPostTool, "echo", `{"decision":"allow","input":{}}`)})
		d, err := r.PostTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`), transcript.OutcomeCompleted, nil)
		var herr *hooks.Error
		require.ErrorAs(t, err, &herr)
		require.Equal(t, hooks.KindOutput, herr.Kind)
		require.Equal(t, hooks.Deny, d.Action)
	})

	t.Run("output over the limit", func(t *testing.T) {
		// A valid answer padded with spaces past the limit: cutting it
		// off would leave something that still parses.
		h := helperHook(config.HookPreTool, "big")
		h.MaxOutputBytes = 64
		d, err := hooks.New([]config.Hook{h}).PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`))
		var herr *hooks.Error
		require.ErrorAs(t, err, &herr)
		require.Equal(t, hooks.KindOutput, herr.Kind)
		require.Equal(t, hooks.Deny, d.Action)

		h.MaxOutputBytes = 8192
		d, err = hooks.New([]config.Hook{h}).PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`))
		require.NoError(t, err)
		require.Equal(t, hooks.Allow, d.Action)
	})
}

// waitForPID reads the pid a script wrote, once it has been written.
func waitForPID(t *testing.T, path string) int {
	t.Helper()
	var pid int
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(data)))
		return err == nil
	}, long, 5*time.Millisecond)
	return pid
}

func TestATimeoutKillsTheWholeProcessGroupAndDenies(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	h := helperHook(config.HookPreTool, "spawn-hold", pidFile)
	h.Timeout = 300 * time.Millisecond

	start := time.Now()
	d, err := hooks.New([]config.Hook{h}).PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`))
	var herr *hooks.Error
	require.ErrorAs(t, err, &herr)
	require.Equal(t, hooks.KindTimeout, herr.Kind)
	require.Equal(t, hooks.Deny, d.Action)
	require.Less(t, time.Since(start), long/2)

	child := waitForPID(t, pidFile)
	require.Eventually(t, func() bool { return !ostest.Alive(child) }, long, 5*time.Millisecond)
}

func TestCancellingKillsTheWholeProcessGroupAndDenies(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	r := hooks.New([]config.Hook{helperHook(config.HookStop, "spawn-hold", pidFile)})

	ctx, cancel := context.WithCancel(t.Context())
	type outcome struct {
		d   hooks.Decision
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		d, err := r.Stop(ctx, session(t), "end_turn")
		done <- outcome{d, err}
	}()
	child := waitForPID(t, pidFile)
	require.True(t, ostest.Alive(child))
	cancel()

	got := <-done
	var herr *hooks.Error
	require.ErrorAs(t, got.err, &herr)
	require.Equal(t, hooks.KindCancelled, herr.Kind)
	require.ErrorIs(t, got.err, context.Canceled)
	require.Equal(t, hooks.Deny, got.d.Action)
	require.Eventually(t, func() bool { return !ostest.Alive(child) }, long, 5*time.Millisecond)
}

// A hook that answers and exits, but leaves a process holding its output,
// has not finished: the answer could still grow. It ends at the timeout.
func TestAProcessLeftHoldingTheOutputIsATimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	h := helperHook(config.HookPreTool, "leave-holding", pidFile)
	h.Timeout = 300 * time.Millisecond

	d, err := hooks.New([]config.Hook{h}).PreTool(t.Context(), session(t), "c", "Bash", jsontext.Value(`{}`))
	var herr *hooks.Error
	require.ErrorAs(t, err, &herr)
	require.Equal(t, hooks.KindTimeout, herr.Kind)
	require.Equal(t, hooks.Deny, d.Action)
	child := waitForPID(t, pidFile)
	require.Eventually(t, func() bool { return !ostest.Alive(child) }, long, 5*time.Millisecond)
}
