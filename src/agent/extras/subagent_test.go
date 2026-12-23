package extras_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/extras"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/agent/loop/looptest"
	"github.com/gfx-labs/towa/src/agent/subagent"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/stretchr/testify/require"
)

// Invoke the wrapper inside a real dispatched call's permission context.
// Parent and child use distinct real loops and recorded clients.
func TestSubagentToolChargesSuccessfulAndFailedChildUsage(t *testing.T) {
	for _, failChild := range []bool{false, true} {
		name := "completed"
		if failChild {
			name = "permission_failure_after_usage"
		}
		t.Run(name, func(t *testing.T) {
			parentFixture := looptest.Replay(t, looptest.ReadTurn)
			childScenario := looptest.ReadTurn
			if failChild {
				childScenario.Requests = 1
			}
			childFixture := looptest.Replay(t, childScenario)
			parentID := acp.SessionId(uuid.NewV7().String())
			options := parentFixture.Options
			parentResolve := options.Resolve
			options.Resolve = func(ctx context.Context, name string) (loop.Resolved, error) {
				require.Equal(t, "current-selection", name)
				return parentResolve(ctx, "")
			}
			parentLoop, err := loop.New(options)
			require.NoError(t, err)
			spawner, err := subagent.New(subagent.Options{Config: config.Subagents{MaxDepth: 1, MaxConcurrent: 1}})
			require.NoError(t, err)
			var childLoop *loop.Loop
			childRunner := childRuntime(func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
				require.Equal(t, parentID, turn.ParentID)
				require.NotEqual(t, parentID, turn.SessionID)
				childOptions := childFixture.Options
				childOptions.Store = parentFixture.Store
				resolve := childOptions.Resolve
				childOptions.Resolve = func(ctx context.Context, name string) (loop.Resolved, error) {
					require.Equal(t, "current-selection", name)
					return resolve(ctx, "")
				}
				var openErr error
				childLoop, openErr = loop.New(childOptions)
				if openErr != nil {
					return loop.Result{}, openErr
				}
				return childLoop.Run(ctx, turn)
			})
			tool, err := extras.Subagent(spawner, childRunner, jobs.NewSet())
			require.NoError(t, err)
			input, err := json.Marshal(map[string]string{"prompt": looptest.ReadTurn.Prompt, "description": "Read launch code"})
			require.NoError(t, err)
			var output struct {
				Final     string        `json:"final"`
				SessionID acp.SessionId `json:"session_id"`
				Usage     *acp.Usage    `json:"usage"`
				Charged   bool          `json:"charged"`
				Error     *struct {
					Kind subagent.Kind `json:"kind"`
				} `json:"error"`
			}
			var outcome transcript.Outcome
			invoked := false
			childPermissionError := errors.New("child permission transport failed")
			parentTurn := parentFixture.Turn(parentID, func(context.Context, acp.SessionUpdate) error { return nil })
			parentTurn.Model = "current-selection"
			parentTurn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ acp.ToolCallUpdate) (bool, error) {
				current, ok := loop.Current(ctx)
				require.True(t, ok)
				if current.Turn.SessionID != parentID {
					require.Same(t, childLoop, current.Loop)
					if failChild {
						return false, childPermissionError
					}
					return true, nil
				}
				require.Same(t, parentLoop, current.Loop)
				require.False(t, invoked)
				invoked = true
				result, err := tool.Run(ctx, tools.Call{ID: "child", Input: jsontext.Value(input), Env: tools.Env{SessionID: parentID, Cwd: current.Turn.Cwd}})
				require.NoError(t, err)
				require.Len(t, result.Parts, 1)
				require.NoError(t, json.Unmarshal([]byte(result.Parts[0].Text), &output))
				outcome = result.Outcome
				return true, nil
			}
			result, err := parentLoop.Run(t.Context(), parentTurn)
			require.NoError(t, err)
			require.True(t, invoked)
			if failChild {
				require.Equal(t, transcript.OutcomeFailed, outcome)
				require.NotNil(t, output.Error)
				require.Equal(t, subagent.KindFailed, output.Error.Kind)
				require.Empty(t, output.Final)
			} else {
				require.Equal(t, transcript.OutcomeCompleted, outcome)
				require.Nil(t, output.Error)
				require.Contains(t, output.Final, "7421")
			}
			childID, err := uuid.Parse(string(output.SessionID))
			require.NoError(t, err)
			parentUUID, err := uuid.Parse(string(parentID))
			require.NoError(t, err)
			var inputTokens, outputTokens, childInputTokens int64
			for _, id := range []uuid.UUID{parentUUID, childID} {
				entries, err := parentFixture.Store.History(t.Context(), id, store.Range{})
				require.NoError(t, err)
				for entry, err := range entries {
					require.NoError(t, err)
					if usage := entry.Item.Usage; usage != nil {
						inputTokens += usage.InputTokens
						outputTokens += usage.OutputTokens
						if id == childID {
							childInputTokens += usage.InputTokens
						}
					}
				}
			}
			require.Positive(t, childInputTokens)
			require.True(t, output.Charged)
			require.NotNil(t, output.Usage)
			require.Equal(t, int(childInputTokens), *output.Usage.InputTokens)
			require.NotNil(t, result.Usage)
			require.Equal(t, int(inputTokens), *result.Usage.InputTokens)
			require.Equal(t, int(outputTokens), *result.Usage.OutputTokens)
		})
	}
}

// Two subagent calls of one response run at the same time: neither child
// goes on until both have started.
func TestSubagentCallsOfOneResponseRunTogether(t *testing.T) {
	parent := looptest.Replay(t, looptest.ReadTurn)
	children := make(chan *looptest.Fixture, 2)
	for range cap(children) {
		children <- looptest.Replay(t, looptest.ReadTurn)
	}
	spawner, err := subagent.New(subagent.Options{Config: config.Subagents{MaxDepth: 1, MaxConcurrent: 2}})
	require.NoError(t, err)
	var started atomic.Int64
	both := make(chan struct{})
	tool, err := extras.Subagent(spawner, childRuntime(func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
		if started.Add(1) == 2 {
			close(both)
		}
		select {
		case <-both:
		case <-time.After(5 * time.Second):
			return loop.Result{}, errors.New("the other child did not start")
		}
		child := <-children
		turn.Cwd = child.Cwd
		return child.Loop.Run(ctx, turn)
	}), jobs.NewSet())
	require.NoError(t, err)

	parentID := acp.SessionId(uuid.NewV7().String())
	turn := parent.Turn(parentID, func(context.Context, acp.SessionUpdate) error { return nil })
	var done loop.Dispatched
	turn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ acp.ToolCallUpdate) (bool, error) {
		if current, _ := loop.Current(ctx); current.Turn.SessionID != parentID {
			return true, nil
		}
		// The parent's recorded call supplies the turn the calls belong to.
		input, err := json.Marshal(map[string]string{"prompt": looptest.ReadTurn.Prompt})
		require.NoError(t, err)
		done = loop.Dispatcher{
			Tools: tools.Set{Tools: []tools.Tool{tool}}, Env: tools.Env{SessionID: parentID, Cwd: parent.Cwd},
			Update: func(acp.SessionToolCallUpdate) {}, Logger: slog.New(slog.DiscardHandler),
		}.Run(ctx, []transcript.ToolCall{
			{ID: "one", Name: extras.NameSubagent, Input: input}, {ID: "two", Name: extras.NameSubagent, Input: input},
		})
		return true, nil
	}
	_, err = parent.Loop.Run(t.Context(), turn)
	require.NoError(t, err)
	require.Len(t, done.Results, 2)
	for _, result := range done.Results {
		require.Equal(t, transcript.OutcomeCompleted, result.Outcome, "%v", result.Parts)
		require.Contains(t, result.Parts[0].Text, "7421")
	}
}

// A background child and its parent exchange messages while the child runs.
// A question the parent leaves unanswered does not hold the child up, and a
// message the child never read is given back with its result.
func TestABackgroundSubagentAndItsParentExchangeMessages(t *testing.T) {
	parent := looptest.Replay(t, looptest.ReadTurn)
	spawner, err := subagent.New(subagent.Options{Config: config.Subagents{MaxDepth: 1}})
	require.NoError(t, err)
	jobSet := jobs.NewSet()
	send := func(ctx context.Context, own *jobs.Set, input string) (transcript.Outcome, string) {
		tool, err := extras.MessageAgent(own, false)
		require.NoError(t, err)
		result, err := tool.Run(ctx, tools.Call{Input: jsontext.Value(input)})
		require.NoError(t, err)
		return result.Outcome, result.Parts[0].Text
	}
	replies, end := make(chan string), make(chan struct{})
	tool, err := extras.Subagent(spawner, childRuntime(func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
		for range 2 {
			_, reply := send(ctx, turn.Jobs, `{"to":"parent","message":"which port?","wait_for_reply":true}`)
			replies <- reply
		}
		<-end
		return loop.Result{StopReason: acp.StopReasonEndTurn, Final: "done"}, nil
	}), jobSet)
	require.NoError(t, err)

	asked := false
	turn := parent.Turn(acp.SessionId(uuid.NewV7().String()), func(context.Context, acp.SessionUpdate) error { return nil })
	turn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ acp.ToolCallUpdate) (bool, error) {
		asked = true
		current, _ := loop.Current(ctx)
		started, err := tool.Run(ctx, tools.Call{
			Input: jsontext.Value(`{"prompt":"work","run_in_background":true}`), Env: tools.Env{SessionID: current.Turn.SessionID},
		})
		require.NoError(t, err)
		require.Contains(t, started.Parts[0].Text, "agent1")

		require.NoError(t, jobSet.Next(ctx))
		questions := jobSet.TakeMessages()
		require.Len(t, questions, 1)
		require.Contains(t, questions[0].Text, "which port?")
		outcome, _ := send(ctx, jobSet, `{"to":"agent1","message":"port 7421"}`)
		require.Equal(t, transcript.OutcomeCompleted, outcome)
		require.Contains(t, <-replies, "port 7421")

		// The second question is read, and the parent ends its response.
		require.NoError(t, jobSet.Next(ctx))
		require.Len(t, jobSet.TakeMessages(), 1)
		waited := make(chan error, 1)
		go func() { waited <- jobSet.Next(ctx) }()
		require.NotContains(t, <-replies, "port")

		outcome, _ = send(ctx, jobSet, `{"to":"agent1","message":"too late"}`)
		require.Equal(t, transcript.OutcomeCompleted, outcome)
		close(end)
		require.NoError(t, <-waited)
		ended := jobSet.Take()
		require.Len(t, ended, 1)
		outcome, report := ended[0].Report()
		require.Equal(t, transcript.OutcomeCompleted, outcome)
		require.Contains(t, report, "too late")

		outcome, _ = send(ctx, jobSet, `{"to":"agent1","message":"hello"}`)
		require.Equal(t, transcript.OutcomeFailed, outcome, "the subagent has ended")
		return true, nil
	}
	_, err = parent.Loop.Run(t.Context(), turn)
	require.NoError(t, err)
	require.True(t, asked)
}

// A parent that waits for its child cannot reply, so the child's wait is
// refused at once.
func TestAForegroundSubagentCannotWaitForAReply(t *testing.T) {
	parent := looptest.Replay(t, looptest.ReadTurn)
	spawner, err := subagent.New(subagent.Options{Config: config.Subagents{MaxDepth: 1}})
	require.NoError(t, err)
	jobSet := jobs.NewSet()
	tool, err := extras.Subagent(spawner, childRuntime(func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
		message, err := extras.MessageAgent(turn.Jobs, true)
		require.NoError(t, err)
		result, err := message.Run(ctx, tools.Call{Input: jsontext.Value(`{"to":"parent","message":"which port?","wait_for_reply":true}`)})
		require.NoError(t, err)
		require.Equal(t, transcript.OutcomeFailed, result.Outcome)
		return loop.Result{StopReason: acp.StopReasonEndTurn, Final: "done"}, nil
	}), jobSet)
	require.NoError(t, err)
	turn := parent.Turn(acp.SessionId(uuid.NewV7().String()), func(context.Context, acp.SessionUpdate) error { return nil })
	turn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ acp.ToolCallUpdate) (bool, error) {
		current, _ := loop.Current(ctx)
		result, err := tool.Run(ctx, tools.Call{Input: jsontext.Value(`{"prompt":"work"}`), Env: tools.Env{SessionID: current.Turn.SessionID}})
		require.NoError(t, err)
		require.Equal(t, transcript.OutcomeCompleted, result.Outcome)
		require.False(t, jobSet.Unreported(), "the result is in the call, and nothing was sent")
		return true, nil
	}
	_, err = parent.Loop.Run(t.Context(), turn)
	require.NoError(t, err)
}

type childRuntime func(context.Context, loop.Turn) (loop.Result, error)

func (run childRuntime) Run(ctx context.Context, turn loop.Turn) (loop.Result, error) {
	return run(ctx, turn)
}
