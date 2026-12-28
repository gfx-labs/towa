package enginev1

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"sync"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/store"
)

// session is one conversation as this protocol serves it. The engine runs
// its turns.
type session struct {
	turns *engine.Session
	id    acp.SessionId
	cwd   string
	// What session/new asked for. None of it changes afterwards.
	dirs         []string
	systemPrompt *acp.SystemPrompt
	// clientPrompt is systemPrompt as the prompt builder takes it.
	clientPrompt *agentctx.SystemPrompt
	mcpServers   []acp.McpServer
	fork         *config.Fork
	// perTurn are the changes the session's _meta overrides make to each
	// turn.
	perTurn    []func(*loop.Turn)
	overrides  map[string]any
	finishOpen func()

	// setMu orders changes to config options with the updates about them.
	setMu sync.Mutex

	mu sync.Mutex
	// values holds the value of every config option, the mode among them.
	values map[string]engine.Value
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

func newSession(logger *slog.Logger, id acp.SessionId, cwd string) *session {
	return &session{
		id: id, cwd: cwd, turns: engine.NewSession(logger.With("session", id)), allowed: map[string]bool{},
	}
}

// option returns the value of a config option.
func (s *session) option(id string) (engine.Value, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[id]
	return v, ok
}

// options returns a copy of the value of every config option.
func (s *session) options() map[string]engine.Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.values)
}

// set stores a config option value, then lets align bring the options
// whose choices follow it into line. It returns a copy of all values and
// whether any changed. The caller holds setMu.
func (s *session) set(id string, value engine.Value, align func(map[string]engine.Value)) (map[string]engine.Value, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turns.Closed() {
		return nil, false, unknownSession(s.id)
	}
	before := maps.Clone(s.values)
	s.values[id] = value
	align(s.values)
	changed := !maps.Equal(before, s.values)
	if before[engine.ModeOption] != s.values[engine.ModeOption] {
		// "Allow always" was given in the mode it was asked in.
		clear(s.allowed)
	}
	return maps.Clone(s.values), changed, nil
}

// close cancels every prompt and returns once the running turn has stopped.
// It keeps the slot, so nothing runs in a closed session.
func (s *session) close(ctx context.Context) error {
	s.beginClose(ctx)
	return s.turns.WaitClosed(ctx)
}

func (s *session) beginClose(ctx context.Context) {
	s.turns.BeginClose(ctx, func() error {
		// Setters that already passed lookup finish before a new owner
		// reads metadata. Later setters see the session closed.
		s.setMu.Lock()
		defer s.setMu.Unlock()
		if s.lease == nil {
			return nil
		}
		return s.lease.Close()
	})
}
