package engine

import (
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"
	"uuid"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/tools/mcp"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Request is what a client asks for when it creates, attaches or forks a
// session. The directories and MCP servers are the session's whole lists:
// a stored session does not add its own.
type Request struct {
	// Cwd is the session's working directory.
	Cwd  string
	Dirs []string
	// SystemPrompt replaces the one a stored session has. Nil keeps it.
	SystemPrompt *agentctx.SystemPrompt
	MCPServers   []mcp.Server
	// Options are values to start with. One that does not apply is ignored.
	Options []OptionValue
	// Meta is the request's _meta.
	Meta map[string]jsontext.Value
}

// Opened is a session that is now live on the connection.
type Opened struct {
	*Session
	// Start is the config options the session starts with.
	Start Settings
	// SetAside is how many bytes of a damaged end of the stored log were
	// set aside.
	SetAside int64
}

// checkDirs reports a working directory or additional directory that the
// agent cannot take.
func (h *Host) checkDirs(cwd string, dirs []string) error {
	if !filepath.IsAbs(cwd) {
		return &Error{Reason: Invalid, Text: "cwd must be an absolute path", Data: map[string]any{"cwd": cwd}}
	}
	if len(dirs) > 0 && !h.supports.AdditionalDirectories {
		return invalid("additionalDirectories is not supported")
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			return invalid("additionalDirectories: %q is not an absolute path", dir)
		}
	}
	return nil
}

func (h *Host) checkSystemPrompt(p *agentctx.SystemPrompt) error {
	if p != nil && !h.supports.SystemPrompt {
		return invalid("systemPrompt is not supported")
	}
	return nil
}

// checkMCP reports an MCP server the turn cannot connect to.
func (h *Host) checkMCP(servers []mcp.Server) error {
	takes := h.supports.MCP
	for i, server := range servers {
		switch {
		case takes == nil:
			return invalid("mcpServers is not supported")
		case server.Transport == config.MCPTransportStreamableHTTP && !takes.HTTP:
			return invalid("mcpServers[%d]: the http transport is not supported", i)
		case server.Transport == config.MCPTransportSSE && !takes.SSE:
			return invalid("mcpServers[%d]: the sse transport is not supported", i)
		case server.Transport == mcp.TransportACP && !takes.ACP:
			return invalid("mcpServers[%d]: the acp transport is not supported", i)
		}
	}
	return nil
}

// check reports what the agent cannot take of a request that opens a
// session.
func (h *Host) check(r Request) error {
	if err := h.checkDirs(r.Cwd, r.Dirs); err != nil {
		return err
	}
	if err := h.checkSystemPrompt(r.SystemPrompt); err != nil {
		return err
	}
	return h.checkMCP(r.MCPServers)
}

// New creates a session in the request's working directory.
func (c *Conn) New(ctx context.Context, r Request) (Opened, error) {
	if err := c.Ended(); err != nil {
		return Opened{}, err
	}
	if err := c.host.check(r); err != nil {
		return Opened{}, err
	}
	values, perTurn, err := c.startValues(r.Meta, r.Options, nil)
	if err != nil {
		return Opened{}, err
	}
	start := Settings{Registry: c.host.registry(), Values: values}

	id := uuid.NewV7()
	s := c.newSession(event.SessionID(id.String()), r)
	s.values, s.perTurn, s.overrides = maps.Clone(values), perTurn, overrides(r.Meta)
	attached := false
	defer s.discard(ctx, &attached)
	s.announceAfterResponse(ctx)
	if err := s.openRuntime(ctx); err != nil {
		return Opened{}, err
	}
	if c.host.store != nil {
		// Created here and not by the first turn, so that a session with
		// no turn yet can be listed, titled and loaded.
		now := time.Now()
		s.meta = store.Meta{ID: id, Cwd: s.cwd, Created: now, Updated: now}
		if err := s.fillMeta(&s.meta); err != nil {
			return Opened{}, err
		}
		if err := c.host.store.Create(ctx, s.meta); err != nil {
			return Opened{}, fmt.Errorf("session: storing session %s: %w", s.id, err)
		}
		if err := s.takeLease(ctx); err != nil {
			return Opened{}, err
		}
	}
	if err := c.host.put(s); err != nil {
		return Opened{}, err
	}
	attached = true
	c.host.logger.Info("session created", "session", s.id, "cwd", s.cwd)
	return Opened{Session: s, Start: start}, nil
}

// takeLease makes this process the only one with s open.
func (s *Session) takeLease(ctx context.Context) error {
	l, err := s.conn.host.store.Lease(ctx, s.meta.ID)
	if err != nil {
		return storeError(s.id, err)
	}
	s.lease = l
	return nil
}

// openRuntime opens what runs the session's turns. A session that fails
// before it is live is closed by discard, and by its own close afterwards.
func (s *Session) openRuntime(ctx context.Context) error {
	h := s.conn.host
	h.mu.Lock()
	if h.ending || s.conn.ended {
		h.mu.Unlock()
		return errors.New("session: the connection or host has ended")
	}
	h.opening.Add(1)
	s.finishOpen = h.opening.Done
	h.mu.Unlock()
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopHost := context.AfterFunc(h.lifetime, cancel)
	stopRequest := context.AfterFunc(ctx, cancel)
	runtime, err := h.open(lifetime, s.baseTurn())
	stopRequest()
	s.turns.attach(runtime, func() { stopHost(); cancel() })
	if err == nil && runtime.Turn == nil {
		err = errors.New("session: Open returned no turn function")
	}
	if err == nil && lifetime.Err() != nil {
		err = context.Cause(lifetime)
	}
	if err == nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	if err == nil && s.conn.Ended() != nil {
		err = errors.New("session: the connection or host ended while opening its runtime")
	}
	if err != nil {
		return errors.Join(err, s.close(context.WithoutCancel(ctx)))
	}
	return nil
}

// baseTurn is the settings a runtime is built from: a turn with no prompt.
func (s *Session) baseTurn() loop.Turn {
	base := s.turn(nil, 0)
	base.SwitchModel = nil
	base.Elicitation, base.MessageMCP = s.conn.client.Elicitation(s.id), s.conn.client.MessageMCP
	base.Dirs = slices.Clone(base.Dirs)
	base.ContextFiles = slices.Clone(base.ContextFiles)
	base.SkillsDirs = slices.Clone(base.SkillsDirs)
	return base
}

// discard closes a runtime opened for a request that failed to attach.
func (s *Session) discard(ctx context.Context, attached *bool) {
	if s.finishOpen != nil {
		defer s.finishOpen()
	}
	if *attached {
		return
	}
	if err := s.close(context.WithoutCancel(ctx)); err != nil {
		s.conn.host.logger.ErrorContext(ctx, "closing unattached session runtime", "session", s.id, "err", err)
	}
}
