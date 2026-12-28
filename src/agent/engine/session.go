package engine

import (
	"context"
	"encoding/json/jsontext"
	"io"
	"maps"
	"sync"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/tools/mcp"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Session is one conversation, live on one connection. A connection that
// takes the session over gets a new Session made from the store.
type Session struct {
	// conn is the connection the session is live on.
	conn  *Conn
	turns *queue
	id    event.SessionID
	cwd   string
	// What the request that opened the session asked for. None of it changes
	// afterwards.
	dirs         []string
	systemPrompt *agentctx.SystemPrompt
	mcpServers   []mcp.Server
	fork         *config.Fork
	// perTurn are the changes the session's _meta overrides make to each
	// turn.
	perTurn    []func(*loop.Turn)
	overrides  map[string]jsontext.Value
	finishOpen func()

	// setMu orders changes to config options with the updates about them.
	setMu sync.Mutex

	mu sync.Mutex
	// values holds the value of every config option, the mode among them.
	values map[string]Value
	title  string
	// allowed are the tools the client allowed for the rest of the session.
	allowed map[string]bool
	// announced is set once the client has been sent the commands.
	announced       bool
	announcePending bool
	// meta is the session as the store last had it. It is the zero value
	// without a store.
	meta store.Meta
	// lease keeps other processes from opening the session while this one
	// has it. Close drops it once the turn and runtime have stopped. Nil
	// without a store.
	lease io.Closer
}

func (c *Conn) newSession(id event.SessionID, r Request) *Session {
	return &Session{
		conn: c, id: id, cwd: r.Cwd, dirs: r.Dirs, systemPrompt: r.SystemPrompt, mcpServers: r.MCPServers,
		turns: newQueue(c.host.logger.With("session", id)), allowed: map[string]bool{},
	}
}

// ID is the session's id.
func (s *Session) ID() event.SessionID { return s.id }

// Settings returns the session's config options with their values.
func (s *Session) Settings() Settings {
	return Settings{Registry: s.conn.host.registry(), Values: s.options()}
}

// option returns the value of a config option.
func (s *Session) option(id string) (Value, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[id]
	return v, ok
}

// options returns a copy of the value of every config option.
func (s *Session) options() map[string]Value {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.values)
}

// close cancels every prompt and returns once the running turn has stopped.
// It keeps the slot, so nothing runs in a closed session.
func (s *Session) close(ctx context.Context) error {
	s.beginClose(ctx)
	return s.turns.waitClosed(ctx)
}

func (s *Session) beginClose(ctx context.Context) {
	s.turns.beginClose(ctx, func() error {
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

// announceAfterResponse has the client told the commands once the request
// that opens the session is answered: before that the client does not know
// the session.
func (s *Session) announceAfterResponse(ctx context.Context) {
	pending := func(on bool) {
		s.mu.Lock()
		s.announcePending = on
		s.mu.Unlock()
	}
	pending(true)
	if s.conn.client.AfterResponse(ctx, func() {
		if s.conn.host.lookup(s.id) != s {
			return
		}
		pending(false)
		if err := s.announce(ctx); err != nil {
			s.conn.host.logger.WarnContext(ctx, "announcing session commands after response", "session", s.id, "err", err)
		}
	}) {
		return
	}
	// Without a request to follow, the client is told at its first request
	// of the session. No goroutine guesses when the response was sent.
	pending(false)
}

// announce tells the client the session's commands once. A pending creation
// response owns the announcement until its callback runs.
func (s *Session) announce(ctx context.Context) error {
	s.mu.Lock()
	if s.announcePending {
		s.mu.Unlock()
		return nil
	}
	done := s.announced
	s.announced = true
	s.mu.Unlock()
	if done {
		return nil
	}
	return s.conn.client.Commands(ctx, s.id, s.conn.host.registry().Commands())
}
