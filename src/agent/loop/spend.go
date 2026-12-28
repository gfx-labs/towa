package loop

import (
	"context"

	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

type spendKey struct{}

// Spend adds usage to the turn that dispatched the tool whose context ctx
// is. A tool that makes model requests of its own, such as one that runs a
// subagent, calls it with each request's usage, and the turn's token limits
// then count it before the next request. It may be called from tools that
// run at the same time. It reports false outside a call the loop
// dispatched, where there is no turn to charge.
func Spend(ctx context.Context, u transcript.Usage) bool {
	add, ok := ctx.Value(spendKey{}).(func(context.Context, transcript.Usage))
	if ok {
		add(ctx, u)
	}
	return ok
}

func (tn *turn) add(u transcript.Usage) {
	tn.spentMu.Lock()
	defer tn.spentMu.Unlock()
	tn.spent.Add(u)
}

// spend counts usage the turn's tools reported and tells the client.
func (tn *turn) spend(ctx context.Context, u transcript.Usage) {
	tn.add(u)
	tn.tokenUsage(ctx, u)
}

// tokenUsage sends a token_usage update to a client that advertised them.
func (tn *turn) tokenUsage(ctx context.Context, u transcript.Usage) {
	update := TokenUsage(u)
	if tn.t.Sendable != nil && tn.t.Sendable(update) {
		tn.send(ctx, update)
	}
}

// usage counts one model request of the turn and shows the client its usage
// with the session's cost so far.
func (tn *turn) usage(ctx context.Context, u transcript.Usage) {
	tn.add(u)
	tn.tokenUsage(ctx, u)
	if update, ok := tn.mapper.Usage(u, tn.cost.Add(u)); ok {
		tn.send(ctx, event.Update{Context: &update})
	}
}

func (tn *turn) snapshot() Spent {
	tn.spentMu.Lock()
	defer tn.spentMu.Unlock()
	return tn.spent
}
