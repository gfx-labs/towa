package enginev1_test

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	metricnoop "go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/go-acp/acptest"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/enginev1"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/support/ostest"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

func absTestPath(elems ...string) string {
	return ostest.AbsPath(elems...)
}

var (
	workDir     = absTestPath("work")
	workDirJSON = strconv.Quote(workDir)
	newSession  = `{"jsonrpc":"2.0","id":"new","method":"session/new","params":{"cwd":` + workDirJSON + `,"mcpServers":[]}}`
)

const (
	initialize = `{"jsonrpc":"2.0","id":"init","method":"initialize","params":{"protocolVersion":1}}`
	cancelled  = `{"stopReason":"cancelled"}`
	endTurn    = `{"stopReason":"end_turn"}`
)

func prompt(id, session, text string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"session/prompt","params":{"sessionId":"` + session +
		`","prompt":[{"type":"text","text":"` + text + `"}]}}`
}

func cancel(session string) string {
	return `{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":"` + session + `"}}`
}

func closeSession(id, session string) string {
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"session/close","params":{"sessionId":"` + session + `"}}`
}

// serve runs the agent behind a real connection and returns the client's
// raw end of it.
func serve(t *testing.T, turn engine.TurnFunc) *acptest.Wire {
	t.Helper()
	return serveWith(t, turn, nil)
}

// serveWith is serve with the options changed by adjust.
func serveWith(t *testing.T, turn engine.TurnFunc, adjust func(*engine.Options)) *acptest.Wire {
	t.Helper()
	options := engine.Options{
		Version: "test",
		Open:    opens(turn),
		Logger:  slog.New(slog.DiscardHandler),
		Tracer:  tracenoop.NewTracerProvider().Tracer("test"),
		Meter:   metricnoop.NewMeterProvider().Meter("test"),
		Session: config.Session{Mode: config.SessionModeAuto},
	}
	if adjust != nil {
		adjust(&options)
	}
	host, err := engine.NewHost(options)
	require.NoError(t, err)
	agent := enginev1.NewAgent(host)
	w, in, out := acptest.New(t)
	conn := acp.NewAgentSideConnection(agent, out, in, nil)
	agent.SetClient(conn)
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = conn.Serve(context.Background())
	}()
	t.Cleanup(func() {
		w.Close()
		<-served
		require.NoError(t, agent.Close(context.Background()))
		require.NoError(t, host.Close(context.Background()))
	})
	return w
}

// start initializes the connection and creates a session.
func start(t *testing.T, w *acptest.Wire) string {
	t.Helper()
	w.Send(initialize, newSession)
	got, _ := w.Await(`"init"`, `"new"`)
	require.Nil(t, got[`"new"`].Error)
	var resp acp.NewSessionResponse
	require.NoError(t, json.Unmarshal(got[`"new"`].Result, &resp))
	require.NotEmpty(t, resp.SessionId)
	// The session's commands follow the response. Reading them here leaves
	// each test its own turn's messages.
	commandNotification(t, w, string(resp.SessionId))
	return string(resp.SessionId)
}

// untilCancelled is a turn that runs until it is cancelled. The channel gets
// each turn's prompt text as the turn starts.
func untilCancelled(started chan<- string) engine.TurnFunc {
	return func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
		started <- turn.Prompt[0].Text
		<-ctx.Done()
		return loop.Result{}, ctx.Err()
	}
}

func TestCancelEndsTheTurnAsCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 1)
		w := serve(t, untilCancelled(started))
		id := start(t, w)

		w.Send(prompt(`1`, id, "first"))
		<-started
		w.Send(cancel(id))

		// The turn returned context.Canceled. The client gets the stop
		// reason, not an error.
		got, _ := w.Await(`1`)
		require.Nil(t, got[`1`].Error)
		require.JSONEq(t, cancelled, string(got[`1`].Result))
	})
}

func TestNewPromptCancelsTheRunningTurn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var running atomic.Int32
		started := make(chan string, 2)
		w := serve(t, func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
			require.Equal(t, int32(1), running.Add(1), "two turns ran in one session at once")
			defer running.Add(-1)
			text := turn.Prompt[0].Text
			started <- text
			if text == "second" {
				return loop.Result{StopReason: event.StopReasonEndTurn}, nil
			}
			<-ctx.Done()
			return loop.Result{}, ctx.Err()
		})
		id := start(t, w)

		w.Send(prompt(`1`, id, "first"))
		require.Equal(t, "first", <-started)
		w.Send(prompt(`2`, id, "second"))

		got, _ := w.Await(`1`, `2`)
		require.JSONEq(t, cancelled, string(got[`1`].Result))
		require.JSONEq(t, endTurn, string(got[`2`].Result))
		require.Equal(t, "second", <-started)
	})
}

// A command takes over the turn that waited for background work, so a turn
// that waits follows it. A cancel stops the work.
func TestACommandLeavesATurnOpenForBackgroundWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		set := jobs.NewSet()
		_, err := set.StartAgent(t.Context(), "call", "work", func(ctx context.Context, _ *jobs.Job) (transcript.Outcome, string) {
			<-ctx.Done()
			return transcript.OutcomeCancelled, "stopped"
		})
		require.NoError(t, err)
		waits := make(chan struct{})
		w := serveWith(t, nil, func(o *engine.Options) {
			o.Open = func(context.Context, loop.Turn) (engine.Runtime, error) {
				return engine.Runtime{
					Turn: func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
						require.NotNil(t, turn.After)
						require.Empty(t, turn.Prompt)
						close(waits)
						<-ctx.Done()
						return loop.Result{}, ctx.Err()
					},
					Jobs: set,
				}, nil
			}
		})
		id := start(t, w)
		w.Send(prompt(`1`, id, "/mode"))
		go func() {
			<-waits
			w.Send(cancel(id))
		}()
		got, _ := w.Await(`1`)
		require.JSONEq(t, cancelled, string(got[`1`].Result))
		synctest.Wait()
		require.False(t, set.Running())
	})
}

// The client does not wait between messages. The three handlers run
// concurrently, and the order the messages were read in decides the outcome:
// the cancel is for the first prompt only.
func TestCancelAppliesOnlyToPromptsBeforeIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := serve(t, func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
			if turn.Prompt[0].Text == "second" {
				return loop.Result{StopReason: event.StopReasonEndTurn}, nil
			}
			<-ctx.Done()
			return loop.Result{}, ctx.Err()
		})
		id := start(t, w)

		w.Send(prompt(`1`, id, "first"), cancel(id), prompt(`2`, id, "second"))

		got, _ := w.Await(`1`, `2`)
		require.JSONEq(t, cancelled, string(got[`1`].Result))
		require.JSONEq(t, endTurn, string(got[`2`].Result))
	})
}

func TestCloseStopsTheTurnAndForgetsTheSession(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		started := make(chan string, 1)
		w := serve(t, untilCancelled(started))
		id := start(t, w)

		w.Send(prompt(`1`, id, "first"))
		<-started
		w.Send(closeSession(`2`, id))
		got, _ := w.Await(`1`, `2`)
		require.JSONEq(t, cancelled, string(got[`1`].Result))
		require.JSONEq(t, `{}`, string(got[`2`].Result))

		// The session is gone, and closing it again still succeeds.
		w.Send(prompt(`3`, id, "again"), closeSession(`4`, id))
		got, _ = w.Await(`3`, `4`)
		require.NotNil(t, got[`3`].Error)
		require.Equal(t, acp.NewResourceNotFound(nil).Code, got[`3`].Error.Code)
		require.JSONEq(t, `{"sessionId":"`+id+`"}`, string(got[`3`].Error.Data))
		require.JSONEq(t, `{}`, string(got[`4`].Result))
	})
}

func TestRejectedRequests(t *testing.T) {
	tests := []struct {
		name     string
		init     bool
		line     string
		wantCode int
	}{
		{"session/new before initialize", false, newSession, acp.NewInvalidRequest(nil).Code},
		{"prompt before initialize", false, prompt(`"new"`, "s", "hi"), acp.NewInvalidRequest(nil).Code},
		{"prompt for an unknown session", true, prompt(`"new"`, "nope", "hi"), acp.NewResourceNotFound(nil).Code},
		{
			"relative working directory", true,
			`{"jsonrpc":"2.0","id":"new","method":"session/new","params":{"cwd":"work","mcpServers":[]}}`,
			acp.NewInvalidParams(nil).Code,
		},
		{
			"MCP servers on an agent without MCP support", true,
			`{"jsonrpc":"2.0","id":"new","method":"session/new","params":{"cwd":` + workDirJSON + `,"mcpServers":[{"name":"fs","command":"/bin/mcp","args":[],"env":[]}]}}`,
			acp.NewInvalidParams(nil).Code,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := serve(t, endsTurn)
				if tt.init {
					w.Send(initialize)
					w.Await(`"init"`)
				}
				w.Send(tt.line)
				got, _ := w.Await(`"new"`)
				require.NotNil(t, got[`"new"`].Error)
				require.Equal(t, tt.wantCode, got[`"new"`].Error.Code)
			})
		})
	}
}

// A client decides what to do about a stopped turn from a typed field. It
// must get the same value back that the loop reported, through real JSON.
func TestStoppedTurnCarriesATypedReason(t *testing.T) {
	reset := time.Date(2026, 11, 11, 18, 0, 0, 0, time.UTC)

	t.Run("a failed turn carries it in the error data", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			want := harness.Stop{Kind: harness.StopRateLimit, ResetAt: reset, RetryAfterSeconds: 90, Account: "work", Model: "opus"}
			w := serve(t, func(context.Context, loop.Turn) (loop.Result, error) {
				return loop.Result{}, &loop.StopError{Stop: want, Err: errors.New("HTTP 429")}
			})
			id := start(t, w)

			w.Send(prompt(`1`, id, "hi"))
			got, _ := w.Await(`1`)
			require.NotNil(t, got[`1`].Error)
			addition, ok, err := harness.FromError(got[`1`].Error.Data)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, &want, addition.Stop)
		})
	})

	t.Run("a turn that hit a limit carries it in the response _meta", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			want := harness.Stop{Kind: harness.StopLimit, Limit: "limits.max_tool_calls"}
			w := serve(t, func(context.Context, loop.Turn) (loop.Result, error) {
				return loop.Result{StopReason: event.StopReasonMaxTurnRequests, Stop: &want}, nil
			})
			id := start(t, w)

			w.Send(prompt(`1`, id, "hi"))
			got, _ := w.Await(`1`)
			require.Nil(t, got[`1`].Error)
			var resp acp.PromptResponse
			require.NoError(t, json.Unmarshal(got[`1`].Result, &resp))
			require.Equal(t, acp.StopReasonMaxTurnRequests, resp.StopReason)
			addition, ok, err := harness.FromMeta(resp.Meta)
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, &want, addition.Stop)
		})
	})

	t.Run("a rejected credential answers as authentication required", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := serve(t, func(context.Context, loop.Turn) (loop.Result, error) {
				return loop.Result{}, &loop.StopError{Stop: harness.Stop{Kind: harness.StopAuth}}
			})
			id := start(t, w)

			w.Send(prompt(`1`, id, "hi"))
			got, _ := w.Await(`1`)
			require.NotNil(t, got[`1`].Error)
			require.Equal(t, acp.NewAuthRequired(nil).Code, got[`1`].Error.Code)
		})
	})
}

// updatesOf decodes the session updates among the agent's messages.
func updatesOf(t *testing.T, messages []acptest.Message) []acp.SessionNotification {
	t.Helper()
	var updates []acp.SessionNotification
	for _, m := range messages {
		if m.Method != acp.ClientMethodSessionUpdate {
			continue
		}
		var update acp.SessionNotification
		require.NoError(t, json.Unmarshal(m.Params, &update))
		updates = append(updates, update)
	}
	return updates
}
