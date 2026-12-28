package session

import (
	"context"
	"errors"
	"io"
	"maps"
	"sync"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// session is one conversation. At most one turn runs at a time.
//
// Prompt requests are handled concurrently, so two prompts and a cancel can
// reach the session in any order. Their arrival numbers, the order in which
// the connection read them, decide the outcome: a cancel or a prompt cancels
// every prompt that arrived before it.
type session struct {
	id  acp.SessionId
	cwd string
	// What session/new asked for. None of it changes afterwards.
	dirs         []string
	systemPrompt *acp.SystemPrompt
	mcpServers   []acp.McpServer
	fork         *config.Fork
	// perTurn are the changes the session's _meta overrides make to each
	// turn.
	perTurn     []func(*loop.Turn)
	overrides   map[string]any
	runtime     Runtime
	stopRuntime context.CancelFunc
	finishOpen  func()
	closeOnce   sync.Once
	closeDone   chan struct{}
	closeErr    error

	// slot holds a token while a turn runs.
	slot chan struct{}

	// setMu orders changes to config options with the updates about them.
	setMu sync.Mutex

	mu sync.Mutex
	// cancelBefore is the highest arrival of a cancel or prompt seen so far.
	// A prompt that arrived before it is cancelled.
	cancelBefore uint64
	// turns holds the cancel function of each prompt that is running or
	// waiting to run, by arrival.
	turns  map[uint64]context.CancelCauseFunc
	closed bool
	// values holds the value of every config option, the mode among them.
	values map[acp.SessionConfigId]Value
	title  string
	// allowed are the tools the client allowed for the rest of the session.
	allowed map[string]bool
	// announced is set once the client has been sent the commands.
	announced       bool
	announcePending bool
	// owner is the agent of the connection the session is live on. The
	// host's table lock guards it.
	owner *Agent
	// meta is the session as the store last had it. It is the zero value
	// without a store.
	meta store.Meta
	// lease keeps other processes from opening the session while this one
	// has it. Close drops it once the turn and runtime have stopped. Nil
	// without a store.
	lease io.Closer
}

func newSession(id acp.SessionId, cwd string) *session {
	return &session{
		id: id, cwd: cwd, slot: make(chan struct{}, 1), turns: map[uint64]context.CancelCauseFunc{},
		allowed: map[string]bool{}, closeDone: make(chan struct{}),
	}
}

// run runs turn for the prompt with the given arrival, once the turns of
// earlier prompts have stopped. It answers with the cancelled stop reason
// when a later cancel or prompt supersedes it, or when ctx ends.
func (s *session) run(ctx context.Context, arrival uint64, turn func(context.Context) (loop.Result, error)) (loop.Result, error) {
	cancelled := loop.Result{StopReason: event.StopReasonCancelled}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)

	s.mu.Lock()
	switch {
	case s.closed:
		s.mu.Unlock()
		return loop.Result{}, unknownSession(s.id)
	case arrival < s.cancelBefore:
		s.mu.Unlock()
		return cancelled, nil
	}
	s.cancelBefore = arrival
	// Every prompt still here arrived earlier: a later one would have
	// raised cancelBefore above this arrival.
	for _, cancelEarlier := range s.turns {
		cancelEarlier(loop.ErrNextPrompt)
	}
	s.turns[arrival] = cancel
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.turns, arrival)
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

	result, err := turn(ctx)
	if err != nil && ctx.Err() != nil {
		// A cancelled model request or tool surfaces as an error. The
		// protocol wants the cancelled stop reason, not an error.
		return cancelled, nil
	}
	return result, err
}

// cancel cancels the prompts that arrived before arrival, including ones
// whose handler has not reached run yet, and the background work. The work
// is stopped here and not only by the turn: a turn the next prompt already
// ended leaves it to that prompt, which the cancel may keep from running.
func (s *session) cancel(arrival uint64) {
	s.mu.Lock()
	latest := arrival > s.cancelBefore
	if latest {
		s.cancelBefore = arrival
	}
	for n, cancelTurn := range s.turns {
		if n < arrival {
			cancelTurn(nil)
		}
	}
	s.mu.Unlock()
	if latest && s.runtime.StopWork != nil {
		s.runtime.StopWork()
	}
}

// stop cancels the prompt with the given arrival, as a session/cancel for it
// alone would.
func (s *session) stop(arrival uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cancelTurn := s.turns[arrival]; cancelTurn != nil {
		cancelTurn(nil)
	}
}

// option returns the value of a config option.
func (s *session) option(id acp.SessionConfigId) (Value, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[id]
	return v, ok
}

// options returns a copy of the value of every config option.
func (s *session) options() map[acp.SessionConfigId]Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.values)
}

// set stores a config option value, then lets align bring the options
// whose choices follow it into line. It returns a copy of all values and
// whether any changed. The caller holds setMu.
func (s *session) set(id acp.SessionConfigId, value Value, align func(map[acp.SessionConfigId]Value)) (map[acp.SessionConfigId]Value, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, false, unknownSession(s.id)
	}
	before := maps.Clone(s.values)
	s.values[id] = value
	align(s.values)
	changed := !maps.Equal(before, s.values)
	if before[ModeOption] != s.values[ModeOption] {
		// "Allow always" was given in the mode it was asked in.
		clear(s.allowed)
	}
	return maps.Clone(s.values), changed, nil
}

// close cancels every prompt and returns once the running turn has stopped.
// It keeps the slot, so nothing runs in a closed session.
func (s *session) close(ctx context.Context) error {
	s.beginClose(ctx)
	select {
	case <-s.closeDone:
		return s.closeErr
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// finished reports that close has completed: the turn stopped and the
// runtime's Close returned, with or without an error. Until then the session
// is still draining and stays live.
func (s *session) finished() bool {
	select {
	case <-s.closeDone:
		return true
	default:
		return false
	}
}

func (s *session) beginClose(ctx context.Context) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closed = true
		for _, cancelTurn := range s.turns {
			cancelTurn(nil)
		}
		s.mu.Unlock()
		if s.stopRuntime != nil {
			s.stopRuntime()
		}
		// Finish cleanup even if the caller stops waiting for it.
		go func() {
			s.slot <- struct{}{}
			// Setters that already passed lookup finish before a new owner
			// reads metadata. Later setters see closed under this same lock.
			s.setMu.Lock()
			runtime := s.runtime
			s.setMu.Unlock()
			if runtime.Close != nil {
				s.closeErr = runtime.Close(context.WithoutCancel(ctx))
			}
			if s.lease != nil {
				s.closeErr = errors.Join(s.closeErr, s.lease.Close())
			}
			close(s.closeDone)
		}()
	})
}
