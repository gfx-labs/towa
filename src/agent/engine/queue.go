package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// errClosed is a message to a session that is closed.
var errClosed = errors.New("engine: the session is closed")

// queue runs the turns of one session, one at a time.
//
// Messages and cancels come from handlers that run concurrently, so they can
// reach the session in any order. Each has an arrival number, the order in
// which the client sent them, and the numbers decide the outcome: a cancel or
// a message cancels every message that arrived before it.
type queue struct {
	logger  *slog.Logger
	runtime Runtime
	stop    context.CancelFunc

	// slot holds a token while a message is being answered.
	slot chan struct{}

	mu sync.Mutex
	// cancelBefore is the highest arrival of a cancel or message seen so
	// far. A message that arrived before it is cancelled.
	cancelBefore uint64
	// answers holds the cancel function of each message that is being
	// answered or waits to be, by arrival.
	answers map[uint64]context.CancelCauseFunc
	closed  bool

	closeOnce sync.Once
	closeDone chan struct{}
	closeErr  error
}

// newQueue returns a queue that attach gives its runtime. The logger names
// the session.
func newQueue(logger *slog.Logger) *queue {
	return &queue{
		logger: logger, slot: make(chan struct{}, 1), answers: map[uint64]context.CancelCauseFunc{}, closeDone: make(chan struct{}),
	}
}

// attach gives the queue its runtime and what ends the context the runtime
// was opened with. It is called once, before the first message.
func (q *queue) attach(runtime Runtime, stop context.CancelFunc) { q.runtime, q.stop = runtime, stop }

// message is something the client asks the session to answer.
type message struct {
	// turn returns a turn with the session's settings as they are when it
	// is called, and the message's prompt. It is called before every turn
	// that answers the message.
	turn func() loop.Turn
	// command answers the message in place of a turn, given the turn it
	// would have been. Nil runs the turn.
	command func(ctx context.Context, turn loop.Turn) (loop.Result, error)
}

// answer answers a message, once the answers to earlier ones have stopped:
// it runs a turn, and then the turns that background work starts. It returns
// when nothing is left to do for the message, with how the last turn ended.
// That is the cancelled stop reason when a later cancel supersedes it or ctx
// ends. A later message does the same to a turn that runs, while background
// work goes on and is left to that message.
func (q *queue) answer(ctx context.Context, arrival uint64, m message) (loop.Result, error) {
	cancelled := loop.Result{StopReason: event.StopReasonCancelled}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	q.mu.Lock()
	switch {
	case q.closed:
		q.mu.Unlock()
		return loop.Result{}, errClosed
	case arrival < q.cancelBefore:
		q.mu.Unlock()
		return cancelled, nil
	}
	q.cancelBefore = arrival
	// Every message still here arrived earlier: a later one would have
	// raised cancelBefore above this arrival.
	for _, cancelEarlier := range q.answers {
		cancelEarlier(loop.ErrNextPrompt)
	}
	q.answers[arrival] = cancel
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		delete(q.answers, arrival)
		q.mu.Unlock()
	}()

	select {
	case q.slot <- struct{}{}:
	case <-ctx.Done():
		return cancelled, nil
	}
	defer func() { <-q.slot }()
	// The select can take the slot although ctx has ended.
	if ctx.Err() != nil {
		return cancelled, nil
	}

	result, err := q.run(ctx, m)
	if err != nil && ctx.Err() != nil {
		// A cancelled model request or tool surfaces as an error. It is kept
		// here in case it was not the cancellation'q.
		q.logger.DebugContext(ctx, "cancelled turn returned an error", "err", err)
		return cancelled, nil
	}
	return result, err
}

func (q *queue) run(ctx context.Context, m message) (loop.Result, error) {
	run := q.runtime.Turn
	if m.command != nil {
		run = m.command
	}
	result, err := run(ctx, m.turn())
	if err != nil {
		return result, err
	}
	return q.runtime.follow(ctx, result, m.turn)
}

// cancel cancels the messages that arrived before arrival, including ones
// whose handler has not reached answer yet, and the background work. The
// work is stopped here and not only by the turn: a message that was
// superseded leaves it to the next one, which the cancel may keep from
// running.
func (q *queue) cancel(arrival uint64) {
	q.mu.Lock()
	latest := arrival > q.cancelBefore
	if latest {
		q.cancelBefore = arrival
	}
	for n, cancelAnswer := range q.answers {
		if n < arrival {
			cancelAnswer(nil)
		}
	}
	q.mu.Unlock()
	if latest && q.runtime.Jobs != nil {
		q.runtime.Jobs.Cancel()
	}
}

// cancelOne cancels the message with the given arrival, as a cancel for it
// alone would.
func (q *queue) cancelOne(arrival uint64) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if cancelAnswer := q.answers[arrival]; cancelAnswer != nil {
		cancelAnswer(nil)
	}
}

// isClosed reports whether beginClose was called.
func (q *queue) isClosed() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.closed
}

// beginClose cancels every message and closes the runtime once the running
// turn has stopped, then calls release. It does not wait for them. It keeps
// the slot, so nothing runs in a closed session. Only the first call counts.
func (q *queue) beginClose(ctx context.Context, release func() error) {
	q.closeOnce.Do(func() {
		q.mu.Lock()
		q.closed = true
		for _, cancelAnswer := range q.answers {
			cancelAnswer(nil)
		}
		q.mu.Unlock()
		if q.stop != nil {
			q.stop()
		}
		// Finish cleanup even if the caller stops waiting for it.
		go func() {
			q.slot <- struct{}{}
			if q.runtime.Close != nil {
				q.closeErr = q.runtime.Close(context.WithoutCancel(ctx))
			}
			q.closeErr = errors.Join(q.closeErr, release())
			close(q.closeDone)
		}()
	})
}

// waitClosed waits until what beginClose started is done.
func (q *queue) waitClosed(ctx context.Context) error {
	select {
	case <-q.closeDone:
		return q.closeErr
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// finished reports that closing has completed, with or without an error.
// Until then the session is still draining.
func (q *queue) finished() bool {
	select {
	case <-q.closeDone:
		return true
	default:
		return false
	}
}
