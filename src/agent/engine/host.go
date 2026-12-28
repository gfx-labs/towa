package engine

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Supports says which optional parts of a session the turn acts on. The
// engine carries each of them to the turn, and refuses one that is off,
// since accepting it would drop it.
type Supports struct {
	// AdditionalDirectories: the turn's tools work in loop.Turn.Dirs.
	AdditionalDirectories bool
	// SystemPrompt: the turn builds its system prompt with agentctx.Build
	// from loop.Turn.SystemPrompt.
	SystemPrompt bool
	// ContextOverrides: the turn's context is loaded with
	// loop.Turn.ContextFiles and loop.Turn.SkillsDirs added to the
	// configured ones. It allows the context_files and skills_dirs keys of
	// _meta.towa on session/new.
	ContextOverrides bool
	// MCP: the turn connects to loop.Turn.McpServers over stdio, and over
	// the transports named here. Nil means it connects to none.
	MCP *MCPTransports
	// Prompt names the content types beyond text and resource links that
	// the provider takes in a prompt.
	Prompt PromptContent
	// Logins are the logins a client can run in a terminal, by appending a
	// login's args to the command it starts the agent with.
	Logins []TerminalLogin
	// LoggedIn reports whether an account has a stored login.
	LoggedIn func(account string) (bool, error)
}

// MCPTransports are the ways to reach an MCP server besides stdio.
type MCPTransports struct {
	HTTP, SSE bool
	// ACP is a server the client provides on the session's own connection,
	// through loop.Turn.MessageMCP.
	ACP bool
}

// PromptContent are content types a prompt can hold.
type PromptContent struct{ Image, Audio, EmbeddedContext bool }

// TerminalLogin is a login a client can run in a terminal, and the account
// it stores.
type TerminalLogin struct {
	Account string
	// ID names the login among the others.
	ID          string
	Name        string
	Description string
	Args        []string
}

// Options configures a Host. Every field but Registry, Supports and Store
// is required.
type Options struct {
	// Version is reported to the client as the agent's version.
	Version string
	// Open builds a runtime from the session's immutable base turn. The
	// base has no prompt. The runtime's context lives until the session
	// closes, not until the request that opens the session returns.
	Open   func(context.Context, loop.Turn) (Runtime, error)
	Logger *slog.Logger
	Tracer trace.Tracer
	Meter  metric.Meter
	// Session is the session section of the configuration.
	Session config.Session
	// Fork gives defaults for new forks, not for reattaching stored sessions.
	Fork config.Fork
	// Registry holds the config options, commands and overrides other
	// packages add. Nil means none. The mode option, its override and its
	// command are added to a copy of it.
	Registry *Registry
	Supports Supports
	// Store keeps sessions, so that another process can load them. Nil
	// means sessions live in this process only, and a request that needs a
	// store is refused as unsupported.
	Store store.Store
}

// Host is what a process has once for all its connections: the store, the
// registry and the table of sessions that are live, each on one connection.
// The connections may speak different protocol versions.
type Host struct {
	version string
	open    func(context.Context, loop.Turn) (Runtime, error)
	logger  *slog.Logger
	tracer  trace.Tracer
	turns   metric.Int64Counter
	repairs metric.Int64Counter
	// settings is what Reload replaces.
	settings atomic.Pointer[settings]
	supports Supports
	store    store.Store

	mu       sync.Mutex
	ending   bool
	opening  sync.WaitGroup
	lifetime context.Context
	stop     context.CancelFunc
	// live holds the sessions in memory. Each belongs to the connection in
	// its conn field.
	live map[event.SessionID]*Session
	// busy holds a lock per session that is being loaded, resumed, deleted
	// or titled.
	busy map[event.SessionID]*idLock
}

type idLock struct {
	mu   sync.Mutex
	refs int
}

// settings are what the configuration gives the host besides Open: the
// registry and the session and fork sections.
type settings struct {
	registry *Registry
	session  config.Session
	fork     config.Fork
}

// NewHost returns a host with no sessions.
func NewHost(o Options) (*Host, error) {
	if o.Open == nil {
		return nil, errors.New("session: Open is required")
	}
	turns, err := o.Meter.Int64Counter("towa.turns",
		metric.WithDescription("Prompt turns finished, by stop reason."),
		metric.WithUnit("{turn}"))
	if err != nil {
		return nil, err
	}
	repairs, err := o.Meter.Int64Counter("towa.session.repairs",
		metric.WithDescription("Session logs whose torn tails were set aside."),
		metric.WithUnit("{repair}"))
	if err != nil {
		return nil, err
	}
	registry, err := NewRegistry(o.Registry, o.Session, o.Supports.ContextOverrides)
	if err != nil {
		return nil, err
	}
	lifetime, stop := context.WithCancel(context.Background())
	h := &Host{
		version:  o.Version,
		open:     o.Open,
		lifetime: lifetime,
		stop:     stop,
		logger:   o.Logger,
		tracer:   o.Tracer,
		turns:    turns,
		repairs:  repairs,
		supports: o.Supports,
		store:    o.Store,
		live:     map[event.SessionID]*Session{},
		busy:     map[event.SessionID]*idLock{},
	}
	h.settings.Store(&settings{registry: registry, session: o.Session, fork: o.Fork})
	return h, nil
}

// Version is the agent's version.
func (h *Host) Version() string { return h.version }

// Logger is the host's logger.
func (h *Host) Logger() *slog.Logger { return h.logger }

// Supports says which optional parts of a session the host takes.
func (h *Host) Supports() Supports { return h.supports }

// Stores reports whether sessions are kept for another process. Without
// that, they cannot be listed, loaded, forked, archived or deleted.
func (h *Host) Stores() bool { return h.store != nil }

func (h *Host) registry() *Registry { return h.settings.Load().registry }

// Reload takes the registry and config sections from a new configuration.
// Only new forks use the new fork defaults. A live session keeps each
// config value the new registry still accepts, and takes the option's new
// default for one it does not, such as a model that is no longer
// configured. Its client is sent the options and commands as they now are.
// The change applies from each session's next turn: the runtime reads the
// configuration per turn.
func (h *Host) Reload(ctx context.Context, base *Registry, cfg config.Session, fork config.Fork) error {
	registry, err := NewRegistry(base, cfg, h.supports.ContextOverrides)
	if err != nil {
		return err
	}
	h.settings.Store(&settings{registry: registry, session: cfg, fork: fork})
	var errs []error
	for _, s := range h.sessions(nil) {
		errs = append(errs, s.reloaded(ctx, registry))
	}
	return errors.Join(errs...)
}

// sessions returns the sessions that are live on conn, or all when it is
// nil.
func (h *Host) sessions(conn *Conn) []*Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	var live []*Session
	for _, s := range h.live {
		if conn == nil || s.conn == conn {
			live = append(live, s)
		}
	}
	return live
}

// Close ends the host and releases every live session after cancelling and
// waiting for its turn. An in-flight Open is cancelled and waited for too.
func (h *Host) Close(ctx context.Context) error {
	h.mu.Lock()
	h.ending = true
	h.stop()
	h.mu.Unlock()
	// put refuses a session from here on, so none is missed.
	err := h.release(ctx, h.sessions(nil))
	h.opening.Wait()
	return err
}

// release closes sessions at the same time and forgets those that finished.
func (h *Host) release(ctx context.Context, sessions []*Session) error {
	for _, s := range sessions {
		s.beginClose(ctx)
	}
	var errs []error
	for _, s := range sessions {
		errs = append(errs, s.close(ctx))
		if s.turns.finished() {
			h.forget(s)
		}
	}
	return errors.Join(errs...)
}

// lookup returns a live session, or nil.
func (h *Host) lookup(id event.SessionID) *Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.live[id]
}

// forget removes only this instance, never a replacement attached meanwhile.
// The caller has already waited for its turn and runtime to stop.
func (h *Host) forget(s *Session) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.live[s.id] == s {
		delete(h.live, s.id)
	}
}

// drain leaves a closing session visible even when ctx stops waiting, so
// a later attach must still wait for its turn and runtime to finish. A close
// that finished with an error is over: the session is forgotten and the
// error returned. A session that is not live on conn is left alone, unless
// conn is nil. Callers hold the session's id lock.
func (h *Host) drain(ctx context.Context, id event.SessionID, conn *Conn) (*Session, error) {
	s := h.lookup(id)
	if s == nil || conn != nil && s.conn != conn {
		return nil, nil
	}
	err := s.close(ctx)
	if s.turns.finished() {
		h.forget(s)
	}
	return s, err
}

// put makes a session live. It fails when its connection has ended, which
// would leave a session nobody can reach.
func (h *Host) put(s *Session) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.conn.ended || h.ending {
		return errors.New("session: the connection has ended")
	}
	if h.live[s.id] != nil {
		return errors.New("session: a previous owner has not finished draining")
	}
	h.live[s.id] = s
	return nil
}

// lock waits for the session's lock and returns the function that releases
// it. Loads, resumes, deletes and title changes of one session hold it, so
// they happen one at a time. Other sessions are not held up.
func (h *Host) lock(id event.SessionID) func() {
	h.mu.Lock()
	l := h.busy[id]
	if l == nil {
		l = &idLock{}
		h.busy[id] = l
	}
	l.refs++
	h.mu.Unlock()
	l.mu.Lock()
	return func() {
		l.mu.Unlock()
		h.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(h.busy, id)
		}
		h.mu.Unlock()
	}
}
