package enginev1_test

import (
	"context"
	"encoding/json/v2"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/enginev1"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/store/dir"
	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/core"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

func TestForkAndArchiveStoredSession(t *testing.T) {
	root := t.TempDir()
	st, err := dir.New(dir.Options{Root: root, Compression: dir.CompressionZstd})
	require.NoError(t, err)
	options := agentOptions(storedTurn(st))
	options.Store = st
	host, err := enginev1.NewHost(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, host.Close(context.Background())) })
	w, _ := connect(t, host)
	source := start(t, w)
	w.Send(prompt(`1`, source, "source"))
	_, sent := w.Await(`1`)
	live, _ := shown(t, sent)
	w.Send(request(`2`, "session/fork", `{"sessionId":"`+source+`","cwd":`+strconv.Quote(absTestPath("fork"))+`,"mcpServers":[]}`))
	got, _ := w.Await(`2`)
	require.Nil(t, got[`2`].Error)
	var fork acp.UnstableForkSessionResponse
	require.NoError(t, json.Unmarshal(got[`2`].Result, &fork))
	id := string(fork.SessionId)
	require.NotEqual(t, source, id)
	w.Send(prompt(`3`, id, "fork"), prompt(`4`, source, "original"))
	got, _ = w.Await(`3`, `4`)
	require.JSONEq(t, endTurn, string(got[`3`].Result))
	require.JSONEq(t, endTurn, string(got[`4`].Result))

	// Another connection archives the live fork. The old connection loses
	// ownership, the fork is hidden by default, and history is retained.
	other, _ := connect(t, host)
	other.Send(initialize, request(`1`, "session/archive", `{"sessionId":"`+id+`"}`))
	got, _ = other.Await(`"init"`, `1`)
	require.Nil(t, got[`1`].Error)
	other.Send(request(`2`, "session/list", `{}`), request(`3`, "session/list", `{"archived":"only"}`), request(`4`, "session/list", `{"archived":"include"}`), request(`5`, "session/list", `{"archived":"unknown"}`))
	got, _ = other.Await(`2`, `3`, `4`, `5`)
	var listing acp.ListSessionsResponse
	require.NoError(t, json.Unmarshal(got[`2`].Result, &listing))
	require.Len(t, listing.Sessions, 1)
	require.Equal(t, source, string(listing.Sessions[0].SessionId))
	require.NoError(t, json.Unmarshal(got[`3`].Result, &listing))
	require.Len(t, listing.Sessions, 1)
	require.Equal(t, id, string(listing.Sessions[0].SessionId))
	require.True(t, *listing.Sessions[0].Archived)
	require.NoError(t, json.Unmarshal(got[`4`].Result, &listing))
	require.Len(t, listing.Sessions, 2)
	require.Equal(t, acp.NewInvalidParams(nil).Code, got[`5`].Error.Code)
	w.Send(prompt(`5`, id, "archived"))
	denied, _ := w.Await(`5`)
	require.Equal(t, acp.NewResourceNotFound(nil).Code, denied[`5`].Error.Code)
	other.Send(request(`6`, "session/unarchive", `{"sessionId":"`+id+`"}`), request(`7`, "session/status", `{"sessionId":"`+id+`"}`))
	got, _ = other.Await(`6`, `7`)
	require.Nil(t, got[`6`].Error)
	require.JSONEq(t, `{"status":"saved"}`, string(got[`7`].Result))
	other.Send(loadRequest(`8`, id, absTestPath("fork")))
	got, sent = other.Await(`8`)
	require.Nil(t, got[`8`].Error)
	replayed, _ := shown(t, sent)
	require.Len(t, replayed, 2*(1+len(live)))
	require.Equal(t, append([]string{userChunk(t, "source")}, live...), replayed[:1+len(live)])

	// Idempotence and a missing session's error are protocol requirements.
	other.Send(request(`9`, "session/unarchive", `{"sessionId":"`+id+`"}`), request(`10`, "session/archive", `{"sessionId":"`+uuid.NewV7().String()+`"}`))
	got, _ = other.Await(`9`, `10`)
	require.Nil(t, got[`9`].Error)
	require.Equal(t, acp.NewResourceNotFound(nil).Code, got[`10`].Error.Code)
}

func TestForkSettings(t *testing.T) {
	const before, after, override, client = "default set by test", "new fork default", "request override", "client instructions"
	loaded, err := configtest.Load(config.Sources{Environ: []string{"TOWA_FORK__PROMPT=" + before}})
	require.NoError(t, err)
	cwd := t.TempDir()
	marker := filepath.Join(cwd, "marker")
	require.NoError(t, os.WriteFile(filepath.Join(cwd, "notes.txt"), []byte("notes from disk\n"), 0o600))
	st, err := dir.New(dir.Options{Root: t.TempDir(), Compression: dir.CompressionNone})
	require.NoError(t, err)
	env := tools.Env{Cwd: cwd}
	all, err := core.Tools(env, loaded.Config.Tools, core.Deps{Reads: &core.ReadTracker{}, Jobs: jobs.NewSet()})
	require.NoError(t, err)
	type observed struct {
		blocks []string
		tools  []transcript.ToolResult
	}
	turns := make(chan observed, 1)
	o := agentOptions(func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
		blocks, err := agentctx.Build(agentctx.Prompt{WorkDir: turn.Cwd, Client: turn.SystemPrompt, Fork: turn.ForkPrompt})
		if err != nil {
			return loop.Result{}, err
		}
		var seen observed
		for _, b := range blocks {
			seen.blocks = append(seen.blocks, b.Text)
		}
		shellName, _, _ := ostest.ShellToolNames()
		shellCmd := ostest.ShellCommand("printf done > marker", "[IO.File]::WriteAllText('marker', 'done')")
		d := loop.Dispatcher{Tools: tools.Set{Tools: all}, Env: env, Permit: turn.Permit, Update: func(event.ToolUpdate) {}, Logger: slog.New(slog.DiscardHandler)}
		run := d.Run(ctx, []transcript.ToolCall{
			{ID: "read", Name: "read", Input: []byte(`{"file_path":"notes.txt"}`)},
			{ID: "exec", Name: shellName, Input: []byte(`{"command":` + strconv.Quote(shellCmd) + `}`)},
		})
		if run.Err != nil {
			return loop.Result{}, run.Err
		}
		seen.tools = run.Results
		turns <- seen
		return loop.Result{StopReason: event.StopReasonEndTurn}, nil
	})
	o.Store, o.Fork, o.Supports.SystemPrompt = st, loaded.Config.Fork, true
	host, err := enginev1.NewHost(o)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, host.Close(context.Background())) })
	w, served := connect(t, host)
	w.Send(initialize, request(`"new"`, "session/new", `{"cwd":`+strconv.Quote(cwd)+`,"mcpServers":[]}`))
	got, _ := w.Await(`"init"`, `"new"`)
	require.Nil(t, got[`"init"`].Error)
	var init acp.InitializeResponse
	require.NoError(t, json.Unmarshal(got[`"init"`].Result, &init))
	require.NotNil(t, init.AgentCapabilities.SessionCapabilities.Fork)
	capability, present, err := harness.FromMeta(init.AgentCapabilities.SessionCapabilities.Fork.Meta)
	require.NoError(t, err)
	require.True(t, present)
	require.NotNil(t, capability.Fork)
	require.True(t, capability.Fork.Prompt)
	require.True(t, capability.Fork.ReadOnly)
	require.Nil(t, got[`"new"`].Error)
	var source acp.NewSessionResponse
	require.NoError(t, json.Unmarshal(got[`"new"`].Result, &source))
	params := func(id acp.SessionId) string {
		return `{"sessionId":` + strconv.Quote(string(id)) + `,"cwd":` + strconv.Quote(cwd) + `,"mcpServers":[]`
	}
	fork := func(id acp.SessionId, extra string) acp.SessionId {
		t.Helper()
		w.Send(request(`1`, "session/fork", params(id)+extra+`}`))
		got, _ := w.Await(`1`)
		require.Nil(t, got[`1`].Error)
		var resp acp.UnstableForkSessionResponse
		require.NoError(t, json.Unmarshal(got[`1`].Result, &resp))
		return acp.SessionId(resp.SessionId)
	}
	check := func(id acp.SessionId, readOnly bool) []string {
		t.Helper()
		w.Send(prompt(`2`, string(id), "go"))
		got, _ := w.Await(`2`)
		require.Nil(t, got[`2`].Error)
		require.JSONEq(t, endTurn, string(got[`2`].Result))
		seen := <-turns
		require.Len(t, seen.tools, 2)
		require.Equal(t, transcript.OutcomeCompleted, seen.tools[0].Outcome)
		require.Contains(t, seen.tools[0].Parts[0].Text, "notes from disk")
		if readOnly {
			require.Equal(t, transcript.OutcomeFailed, seen.tools[1].Outcome)
			require.NotEmpty(t, seen.tools[1].Parts[0].Text)
			require.NoFileExists(t, marker)
		} else {
			require.Equal(t, transcript.OutcomeCompleted, seen.tools[1].Outcome)
			require.FileExists(t, marker)
			require.NoError(t, os.Remove(marker))
		}
		return seen.blocks
	}
	require.NotContains(t, strings.Join(check(source.SessionId, false), "\n"), before)
	plain := fork(source.SessionId, "")
	require.Contains(t, strings.Join(check(plain, false), "\n"), before)
	for _, invalid := range []string{`null`, `{"prompt":true}`, `{"prompt":null}`, `{"readOnly":"true"}`} {
		w.Send(request(`3`, "session/fork", params(source.SessionId)+`,"_meta":{"towa":{"fork":`+invalid+`}}}`))
		got, _ := w.Await(`3`)
		require.NotNil(t, got[`3`].Error)
		require.Equal(t, acp.NewInvalidParams(nil).Code, got[`3`].Error.Code)
	}
	for _, mode := range []string{"append", "override"} {
		id := fork(source.SessionId, `,"_meta":{"towa":{"fork":{"prompt":"`+override+`"}}},"systemPrompt":{"mode":"`+mode+`","content":[{"type":"text","text":"`+client+`"}]}`)
		blocks := check(id, false)
		require.Contains(t, blocks[len(blocks)-1], override)
		require.Contains(t, strings.Join(blocks[:len(blocks)-1], "\n"), client)
		require.NotContains(t, strings.Join(blocks, "\n"), before)
	}
	locked := fork(source.SessionId, `,"_meta":{"towa":{"fork":{"readOnly":true}}}`)
	require.Contains(t, strings.Join(check(locked, true), "\n"), before)
	reload := func(cfg config.Fork) {
		t.Helper()
		w.Close()
		require.NoError(t, <-served)
		require.NoError(t, host.Reload(t.Context(), nil, o.Session, cfg))
		w, served = connect(t, host)
		w.Send(initialize)
		got, _ := w.Await(`"init"`)
		require.Nil(t, got[`"init"`].Error)
	}
	reload(config.Fork{Prompt: after, ReadOnly: true})
	disabled := fork(locked, `,"_meta":{"towa":{"fork":{"prompt":"","readOnly":false}}}`)
	text := strings.Join(check(disabled, false), "\n")
	require.NotContains(t, text, before)
	require.NotContains(t, text, after)
	reload(config.Fork{Prompt: after})
	require.Contains(t, strings.Join(check(fork(locked, ""), false), "\n"), after)
	for _, method := range []string{"session/load", "session/resume"} {
		w.Send(request(`5`, method, params(locked)+`}`))
		got, _ := w.Await(`5`)
		require.Nil(t, got[`5`].Error)
		text := strings.Join(check(locked, true), "\n")
		require.Contains(t, text, before)
		require.NotContains(t, text, after)
		w.Send(closeSession(`4`, string(locked)))
		got, _ = w.Await(`4`)
		require.Nil(t, got[`4`].Error)
	}
}

func TestForkDropsLastTurns(t *testing.T) {
	st, err := dir.New(dir.Options{Root: t.TempDir(), Compression: dir.CompressionZstd})
	require.NoError(t, err)
	options := agentOptions(storedTurn(st))
	options.Store = st
	host, err := enginev1.NewHost(options)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, host.Close(context.Background())) })
	w, _ := connect(t, host)
	source := start(t, w)
	w.Send(prompt(`1`, source, "one"))
	w.Await(`1`)
	w.Send(prompt(`2`, source, "two"))
	w.Await(`2`)
	// A message the harness stored during the second turn is not a turn.
	id, err := uuid.Parse(source)
	require.NoError(t, err)
	poke := transcript.Item{User: &transcript.User{Parts: []transcript.Part{{Text: "[auto] keep going"}}, Harness: true}}
	require.NoError(t, st.Append(t.Context(), id, []transcript.Entry{transcript.NewEntry(uuid.Nil(), time.Now(), poke)}))
	w.Send(prompt(`3`, source, "three"))
	w.Await(`3`)

	fork := func(rpc string, meta string) (string, *acp.RequestError) {
		w.Send(request(rpc, "session/fork", `{"sessionId":"`+source+`","cwd":`+strconv.Quote(absTestPath("fork"))+`,"mcpServers":[],"_meta":{"towa":{"fork":`+meta+`}}}`))
		got, _ := w.Await(rpc)
		if got[rpc].Error != nil {
			return "", got[rpc].Error
		}
		var resp acp.UnstableForkSessionResponse
		require.NoError(t, json.Unmarshal(got[rpc].Result, &resp))
		return string(resp.SessionId), nil
	}
	other, _ := connect(t, host)
	other.Send(initialize)
	other.Await(`"init"`)
	users := func(rpc, id string) []string {
		other.Send(loadRequest(rpc, id, absTestPath("fork")))
		got, sent := other.Await(rpc)
		require.Nil(t, got[rpc].Error)
		replayed, _ := shown(t, sent)
		var out []string
		for _, text := range []string{"one", "two", "[auto] keep going", "three"} {
			if slices.Contains(replayed, userChunk(t, text)) {
				out = append(out, text)
			}
		}
		return out
	}
	kept, rerr := fork(`4`, `{"dropTurns":1,"prompt":""}`)
	require.Nil(t, rerr)
	require.Equal(t, []string{"one", "two"}, users(`1`, kept))
	kept, rerr = fork(`7`, `{"dropTurns":2,"prompt":""}`)
	require.Nil(t, rerr)
	require.Equal(t, []string{"one"}, users(`2`, kept))

	_, rerr = fork(`5`, `{"dropTurns":3}`)
	require.Equal(t, acp.NewInvalidParams(nil).Code, rerr.Code)
	_, rerr = fork(`6`, `{"dropTurns":1.5}`)
	require.Equal(t, acp.NewInvalidParams(nil).Code, rerr.Code)
}
