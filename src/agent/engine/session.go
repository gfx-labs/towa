package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// ErrClosed is a message to a session that is closed.
var ErrClosed = errors.New("engine: the session is closed")

// Session runs the turns of one conversation, one at a time.
//
// Messages and cancels come from handlers that run concurrently, so they can
// reach the session in any order. Each has an arrival number, the order in
// which the client sent them, and the numbers decide the outcome: a cancel or
// a message cancels every message that arrived before it.
type Session struct {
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

// NewSession returns a session that Attach gives its runtime. The logger
// names the session.
func NewSession(logger *slog.Logger) *Session {
	return &Session{
		logger: logger, slot: make(chan struct{}, 1), answers: map[uint64]context.CancelCauseFunc{}, closeDone: make(chan struct{}),
	}
}

// Attach gives the session its runtime and what ends the context the
// runtime was opened with. It is called once, before the first message.
func (s *Session) Attach(runtime Runtime, stop context.CancelFunc) { s.runtime, s.stop = runtime, stop }

// Runtime is what Attach gave the session.
func (s *Session) Runtime() Runtime { return s.runtime }

// Message is something the client asks the session to answer.
type Message struct {
	// Turn returns a turn with the session's settings as they are when it
	// is called, and the message's prompt. It is called before every turn
	// that answers the message.
	Turn func() loop.Turn
	// Command answers the message in place of a turn, given the turn it
	// would have been. Nil runs the turn.
	Command func(ctx context.Context, turn loop.Turn) (loop.Result, error)
}

// Answer answers a message, once the answers to earlier ones have stopped:
// it runs a turn, and then the turns that background work starts. It returns
// when nothing is left to do for the message, with how the last turn ended.
// That is the cancelled stop reason when a later cancel supersedes it or ctx
// ends. A later message does the same to a turn that runs, while background
// work goes on and is left to that message.
func (s *Session) Answer(ctx context.Context, arrival uint64, m Message) (loop.Result, error) {
	cancelled := loop.Result{StopReason: event.StopReasonCancelled}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return loop.Result{}, ErrClosed
	case arrival < s.cancelBefore:
		s.mu.Unlock()
		return cancelled, nil
	}
	s.cancelBefore = arrival
	// Every message still here arrived earlier: a later one would have
	// raised cancelBefore above this arrival.
	for _, cancelEarlier := range s.answers {
		cancelEarlier(loop.ErrNextPrompt)
	}
	s.answers[arrival] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.answers, arrival)
		s.mu.Unlock()
	}()

	select {
	case s.slot <- struct{}{}:
	case <-ctx.Done():
		return cancelled, nil
	}
	defer func() { <-s.slot }()
	// The select can take the slot although ctx has ended.
	if ctx.Err() != nil {
		return cancelled, nil
	}

	result, err := s.answer(ctx, m)
	if err != nil && ctx.Err() != nil {
		// A cancelled model request or tool surfaces as an error. It is kept
		// here in case it was not the cancellation's.
		s.logger.DebugContext(ctx, "cancelled turn returned an error", "err", err)
		return cancelled, nil
	}
	return result, err
}

func (s *Session) answer(ctx context.Context, m Message) (loop.Result, error) {
	run := s.runtime.Turn
	if m.Command != nil {
		run = m.Command
	}
	result, err := run(ctx, m.Turn())
	if err != nil {
		return result, err
	}
	return s.runtime.follow(ctx, result, m.Turn)
}

// Cancel cancels the messages that arrived before arrival, including ones
// whose handler has not reached Answer yet, and the background work. The
// work is stopped here and not only by the turn: a message that was
// superseded leaves it to the next one, which the cancel may keep from
// running.
func (s *Session) Cancel(arrival uint64) {
	s.mu.Lock()
	latest := arrival > s.cancelBefore
	if latest {
		s.cancelBefore = arrival
	}
	for n, cancelAnswer := range s.answers {
		if n < arrival {
			cancelAnswer(nil)
		}
	}
	s.mu.Unlock()
	if latest && s.runtime.Jobs != nil {
		s.runtime.Jobs.Cancel()
	}
}

// CancelOne cancels the message with the given arrival, as a Cancel for it
// alone would.
func (s *Session) CancelOne(arrival uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancelAnswer := s.answers[arrival]; cancelAnswer != nil {
		cancelAnswer(nil)
	}
}

// Closed reports whether BeginClose was called.
func (s *Session) Closed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// BeginClose cancels every message and closes the runtime once the running
// turn has stopped, then calls release. It does not wait for them. It keeps
// the slot, so nothing runs in a closed session. Only the first call counts.
func (s *Session) BeginClose(ctx context.Context, release func() error) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, cancelAnswer := range s.answers {
			cancelAnswer(nil)
		}
		s.mu.Unlock()
		if s.stop != nil {
			s.stop()
		}
		// Finish cleanup even if the caller stops waiting for it.
		go func() {
			s.slot <- struct{}{}
			if s.runtime.Close != nil {
				s.closeErr = s.runtime.Close(context.WithoutCancel(ctx))
			}
			s.closeErr = errors.Join(s.closeErr, release())
			close(s.closeDone)
		}()
	})
}

// WaitClosed waits until what BeginClose started is done.
func (s *Session) WaitClosed(ctx context.Context) error {
	select {
	case <-s.closeDone:
		return s.closeErr
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Finished reports that closing has completed, with or without an error.
// Until then the session is still draining.
func (s *Session) Finished() bool {
	select {
	case <-s.closeDone:
		return true
	default:
		return false
	}
}
