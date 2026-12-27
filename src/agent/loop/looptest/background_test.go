package looptest_test

import (
	"context"
	"testing"
	"uuid"

	"github.com/stretchr/testify/require"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/agent/loop/looptest"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
)

// The client's next prompt takes the place of a turn that only waits for
// background work: the turn ends as the model ended it and the work goes on.
// A cancel of the turn that waits next stops the work.
func TestBackgroundWorkGoesOnPastTheNextPromptAndStopsOnACancel(t *testing.T) {
	f := looptest.Replay(t, looptest.ReadTurn)
	set := jobs.NewSet()
	options := f.Options
	options.Jobs = set
	l, err := loop.New(options)
	require.NoError(t, err)

	run := func(cause error, change func(*loop.Turn)) loop.Result {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		var waiting []bool
		turn := f.Turn(acp.SessionId(uuid.NewV7().String()), func(_ context.Context, u acp.SessionUpdate) error {
			if u.SessionInfoUpdate == nil {
				return nil
			}
			added, ok, err := harness.FromMeta(u.SessionInfoUpdate.Meta)
			require.NoError(t, err)
			require.True(t, ok)
			waiting = append(waiting, *added.Waiting)
			if *added.Waiting {
				cancel(cause)
			}
			return nil
		})
		change(&turn)
		result, err := l.Run(ctx, turn)
		require.NoError(t, err)
		require.Equal(t, []bool{true, false}, waiting)
		return result
	}

	result := run(loop.ErrNextPrompt, func(turn *loop.Turn) {
		turn.Permit = func(ctx context.Context, _ string, _ tools.Effect, _ acp.ToolCallUpdate) (bool, error) {
			_, err := set.StartAgent(context.WithoutCancel(ctx), "call", "work", func(ctx context.Context, _ *jobs.Job) (transcript.Outcome, string) {
				<-ctx.Done()
				return transcript.OutcomeCancelled, "stopped"
			})
			return true, err
		}
	})
	require.Equal(t, acp.StopReasonEndTurn, result.StopReason)
	require.Contains(t, result.Final, "7421")
	require.True(t, set.Running())

	result = run(nil, func(turn *loop.Turn) { turn.Prompt, turn.Wait = nil, true })
	require.Equal(t, acp.StopReasonCancelled, result.StopReason)
	require.False(t, set.Running())
}
