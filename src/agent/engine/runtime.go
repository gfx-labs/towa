// Package engine has the sessions and runs them without knowing the protocol
// their clients speak. A Host holds them, a Conn is what one client can do
// with them, and a Client is how the engine reaches it. A message starts a
// turn, a turn ends when the model does, and the background work it leaves
// behind starts turns of its own. The package that serves a protocol decides
// what of this its client is shown, and when a request of the client is
// answered.
package engine

import (
	"context"
	"errors"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// TurnFunc runs one turn and says how it ended. It returns when ctx is
// cancelled, with the cancelled stop reason or with an error. A failure the
// client can act on is a *loop.StopError.
type TurnFunc func(ctx context.Context, turn loop.Turn) (loop.Result, error)

// Runtime belongs to one open session. Close runs after its turns stop,
// including when it was opened with an error.
type Runtime struct {
	Turn  TurnFunc
	Close func(context.Context) error
	// Mapper describes replay with this runtime's tools and model metadata.
	// Nil replays with an empty mapper. A supplied mapper stays immutable until Close.
	Mapper *loop.Mapper
	// Jobs is the session's background work. Nil for a runtime that has
	// none.
	Jobs *jobs.Set
}

// Finish runs turn, and then the turns its background work starts, until no
// work is left. It returns how the last one ended.
func (r Runtime) Finish(ctx context.Context, turn loop.Turn) (loop.Result, error) {
	result, err := r.Turn(ctx, turn)
	if err != nil {
		return result, err
	}
	return r.follow(ctx, result, func() loop.Turn { return turn })
}

// follow runs the turns that follow one the model ended: each time some
// background work has something to tell the model, one that tells it. next
// returns the session's turn as it is by then. Between turns the client is
// told that the session waits.
//
// It stops when the client's next prompt cancels ctx, which leaves the work
// to the turns of that prompt.
func (r Runtime) follow(ctx context.Context, result loop.Result, next func() loop.Turn) (loop.Result, error) {
	for r.goesOn(result) {
		turn := next()
		turn.Prompt, turn.After = nil, result.Progress
		if turn.After == nil {
			// A slash command took the place of the turn that waited. The
			// turn that follows it starts the limits over before the wait.
			turn.After = &loop.Progress{}
		} else if err := r.wait(ctx, turn); err != nil {
			return result, err
		}
		if errors.Is(context.Cause(ctx), loop.ErrNextPrompt) {
			return result, nil
		}
		// A turn also follows when ctx ended or the time is up: it records
		// that and how the work it stopped ended.
		var err error
		if result, err = r.Turn(ctx, turn); err != nil {
			return result, err
		}
	}
	return result, nil
}

// goesOn reports whether the model ended the turn and left work behind.
func (r Runtime) goesOn(result loop.Result) bool {
	return r.Jobs != nil && result.Stop == nil && result.StopReason == event.StopReasonEndTurn &&
		(r.Jobs.Running() || r.Jobs.Unreported())
}

// wait waits until background work has something to tell the model or none
// is left. It returns early when ctx ends or limits.max_wall is reached.
func (r Runtime) wait(ctx context.Context, turn loop.Turn) error {
	if r.Jobs.Unreported() {
		return nil
	}
	waiting := func(on bool) error {
		// A cancelled client is still told that the wait is over.
		err := turn.Update(context.WithoutCancel(ctx), event.Update{Waiting: &on})
		if err != nil {
			// The client cannot be reached, so nobody waits for the work.
			r.Jobs.StopAll()
		}
		return err
	}
	if err := waiting(true); err != nil {
		return err
	}
	until := ctx
	if deadline, ok := turn.After.Deadline(); ok {
		var cancel context.CancelFunc
		until, cancel = context.WithDeadline(ctx, deadline)
		defer cancel()
	}
	// Why it returned does not matter here: what follows looks at ctx and
	// at the work.
	_ = r.Jobs.Next(until)
	return waiting(false)
}
