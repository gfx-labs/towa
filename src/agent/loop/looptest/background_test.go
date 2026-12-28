package looptest_test

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/agent/loop/looptest"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// background is a session whose first tool call also starts background work
// that goes on until it is stopped.
type background struct {
	runtime engine.Runtime
	turn    loop.Turn
	set     *jobs.Set
	// waiting is what the client was told about the session waiting, and
	// waits is called each time it starts to.
	waiting []bool
	waits   func()
}

func newBackground(t *testing.T, limits config.Limits) *background {
	f := looptest.Replay(t, looptest.ReadTurn)
	b := &background{set: jobs.NewSet(), waits: func() {}}
	options := f.Options
	options.Jobs, options.Limits = b.set, limits
	l, err := loop.New(options)
	require.NoError(t, err)
	b.runtime = engine.Runtime{Turn: l.Run, Jobs: b.set}
	b.turn = f.Turn(event.SessionID(uuid.NewV7().String()), func(_ context.Context, u event.Update) error {
		if u.Waiting != nil {
			b.waiting = append(b.waiting, *u.Waiting)
			if *u.Waiting {
				b.waits()
			}
		}
		return nil
	})
	b.turn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ event.ToolUpdate) (bool, error) {
		_, err := b.set.StartAgent(context.WithoutCancel(ctx), "call", "work", func(ctx context.Context, _ *jobs.Job) (transcript.Outcome, string) {
			<-ctx.Done()
			return transcript.OutcomeCancelled, "stopped"
		})
		return true, err
	}
	return b
}

// The client's next prompt takes the place of an answer that only waits for
// background work: it ends as the model ended it and the work goes on. A
// cancel of the answer that waits next stops the work.
func TestBackgroundWorkGoesOnPastTheNextPromptAndStopsOnACancel(t *testing.T) {
	b := newBackground(t, config.Limits{})
	run := func(cause error, turn loop.Turn) loop.Result {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		b.waiting, b.waits = nil, func() { cancel(cause) }
		result, err := b.runtime.Finish(ctx, turn)
		require.NoError(t, err)
		require.Equal(t, []bool{true, false}, b.waiting)
		return result
	}

	result := run(loop.ErrNextPrompt, b.turn)
	require.Equal(t, event.StopReasonEndTurn, result.StopReason)
	require.Contains(t, result.Final, "7421")
	require.True(t, b.set.Running())

	// The turn that follows a slash command has no prompt of its own.
	b.turn.After = &loop.Progress{}
	result = run(nil, b.turn)
	require.Equal(t, event.StopReasonCancelled, result.StopReason)
	require.False(t, b.set.Running())
}

// The time limit is for the whole answer: it ends one that waits, and the
// work it waits for.
func TestTheTimeLimitEndsTheWaitForBackgroundWork(t *testing.T) {
	b := newBackground(t, config.Limits{MaxWall: 2 * time.Second})
	result, err := b.runtime.Finish(t.Context(), b.turn)
	require.NoError(t, err)
	require.Equal(t, []bool{true, false}, b.waiting)
	require.NotNil(t, result.Stop)
	require.Equal(t, config.KeyMaxWall, result.Stop.Limit)
	require.Contains(t, result.Final, "7421", "the answer so far is kept")
	require.False(t, b.set.Running())
}
