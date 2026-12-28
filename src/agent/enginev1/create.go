package enginev1

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"time"
	"uuid"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/store"
)

func invalid(format string, args ...any) *acp.RequestError {
	return acp.NewInvalidParams(map[string]any{"error": fmt.Sprintf(format, args...)})
}

// checkDirs reports a working directory or additional directory that the
// agent cannot take.
func (a *Agent) checkDirs(cwd string, dirs []string) error {
	if !filepath.IsAbs(cwd) {
		return acp.NewInvalidParams(map[string]any{"error": "cwd must be an absolute path", "cwd": cwd})
	}
	if len(dirs) > 0 && !a.supports.AdditionalDirectories {
		return invalid("additionalDirectories is not supported")
	}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) {
			return invalid("additionalDirectories: %q is not an absolute path", dir)
		}
	}
	return nil
}

// checkSystemPrompt reports a system prompt that cannot be applied, so that
// the session is not created.
func (a *Agent) checkSystemPrompt(p *acp.SystemPrompt) error {
	if p != nil && !a.supports.SystemPrompt {
		return invalid("systemPrompt is not supported")
	}
	_, err := systemPrompt(p)
	return err
}

// checkMCP reports an MCP server the turn cannot connect to.
func (a *Agent) checkMCP(servers []acp.McpServer) error {
	mcp := a.supports.MCP
	for i, server := range servers {
		switch {
		case mcp == nil:
			return invalid("mcpServers is not supported")
		case server.Http != nil && !mcp.Http:
			return invalid("mcpServers[%d]: the http transport is not supported", i)
		case server.Sse != nil && !mcp.Sse:
			return invalid("mcpServers[%d]: the sse transport is not supported", i)
		case server.Acp != nil && !mcp.Acp:
			return invalid("mcpServers[%d]: the acp transport is not supported", i)
		}
	}
	return nil
}

// checkRequest reports what the agent cannot take of a request that makes a
// session. The first refusal, when there is one, is the answer.
func (a *Agent) checkRequest(cwd string, dirs []string, prompt *acp.SystemPrompt, servers []acp.McpServer) error {
	err := errors.Join(a.checkDirs(cwd, dirs), a.checkSystemPrompt(prompt), a.checkMCP(servers))
	if refused, ok := errors.AsType[*acp.RequestError](err); ok {
		return refused
	}
	return err
}

// NewSession creates a session in the request's working directory.
func (a *Agent) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if err := a.ready(); err != nil {
		return acp.NewSessionResponse{}, err
	}
	if err := a.checkRequest(p.Cwd, p.AdditionalDirectories, p.SystemPrompt, p.McpServers); err != nil {
		return acp.NewSessionResponse{}, err
	}
	values, perTurn, err := a.startValues(p.Meta, p.ConfigOptions, nil)
	if err != nil {
		return acp.NewSessionResponse{}, err
	}

	id := uuid.NewV7()
	s := newSession(a.logger, acp.SessionId(id.String()), p.Cwd)
	s.dirs, s.systemPrompt, s.mcpServers = p.AdditionalDirectories, p.SystemPrompt, p.McpServers
	s.values, s.perTurn = values, perTurn
	s.overrides = overrides(p.Meta)
	attached := false
	defer a.discard(ctx, s, &attached)
	a.announceAfterResponse(ctx, s)
	if err := a.openRuntime(ctx, s); err != nil {
		return acp.NewSessionResponse{}, err
	}
	if a.store != nil {
		// Created here and not by the first turn, so that a session with
		// no turn yet can be listed, titled and loaded.
		now := time.Now()
		s.meta = store.Meta{ID: id, Cwd: s.cwd, Created: now, Updated: now}
		if err := a.fillMeta(s, &s.meta); err != nil {
			return acp.NewSessionResponse{}, err
		}
		if err := a.store.Create(ctx, s.meta); err != nil {
			return acp.NewSessionResponse{}, fmt.Errorf("session: storing session %s: %w", s.id, err)
		}
		if err := a.takeLease(ctx, s); err != nil {
			return acp.NewSessionResponse{}, err
		}
	}
	if err := a.put(s, a); err != nil {
		return acp.NewSessionResponse{}, err
	}
	attached = true
	a.logger.Info("session created", "session", s.id, "cwd", s.cwd)
	return acp.NewSessionResponse{
		SessionId:     s.id,
		Modes:         modeState(a.registry().Option(engine.ModeOption), values[engine.ModeOption].ID),
		ConfigOptions: configOptions(a.registry(), values, a.Gate().BooleanOptions()),
	}, nil
}

// startValues returns the config option values a session starts with and
// the changes its _meta overrides make to each turn. stored holds values
// kept with a stored session. The order is: defaults, stored values, the
// request's _meta.towa, the request's configOptions. After each step the
// options whose choices follow other values are aligned, so a model chosen
// in a step gives the effort choices of the next.
func (a *Agent) startValues(meta map[string]any, initial []acp.InitialSessionConfigOption, stored map[string]engine.Value) (map[string]engine.Value, []func(*loop.Turn), error) {
	gate := a.Gate()
	values := a.registry().Defaults()
	maps.Copy(values, stored)
	a.registry().Align(values)
	perTurn, err := a.registry().ApplyMeta(meta, values)
	if err != nil {
		return nil, nil, invalid("%v", err)
	}
	a.registry().Align(values)
	// Initial values are applied in order. Unlike session/set_config_option,
	// the protocol has an entry that does not apply ignored, and only a
	// repeated id rejected.
	seen := map[string]bool{}
	for _, entry := range initial {
		var id string
		var value engine.Value
		switch {
		case entry.Boolean != nil:
			id, value = string(entry.Boolean.ConfigId), engine.Value{On: entry.Boolean.Value}
		case entry.ValueId != nil:
			id, value = string(entry.ValueId.ConfigId), engine.Value{ID: string(entry.ValueId.Value)}
		default:
			return nil, nil, invalid("configOptions: an entry has no value")
		}
		if seen[id] {
			return nil, nil, invalid("configOptions: %q is set twice", id)
		}
		seen[id] = true
		option := a.registry().Option(id)
		if option == nil || option.Boolean != (entry.Boolean != nil) || option.Boolean && !gate.BooleanOptions() {
			a.logger.Debug("initial config option ignored", "option", id)
			continue
		}
		resolved, err := option.Check(value, values)
		if err != nil {
			a.logger.Debug("initial config option ignored", "option", id, "err", err)
			continue
		}
		values[id] = resolved
		a.registry().Align(values)
	}
	// A stored value the request did not replace must still be usable
	// here: this process may be configured differently from the one that
	// stored it.
	for id, value := range stored {
		if values[id] != value {
			continue
		}
		option := a.registry().Option(id)
		if option == nil {
			return nil, nil, invalid("stored config option %q is not supported here", id)
		}
		if _, err := option.Check(value, values); err != nil {
			return nil, nil, invalid("the session was stored with a value that cannot be used here, set another in configOptions: %v", err)
		}
	}
	return values, perTurn, nil
}

// modeState lists the choices of the mode option as session modes.
func modeState(option *engine.ConfigOption, current string) *acp.SessionModeState {
	state := &acp.SessionModeState{CurrentModeId: acp.SessionModeId(current)}
	for _, c := range option.Choices {
		state.AvailableModes = append(state.AvailableModes, acp.SessionMode{
			Id: acp.SessionModeId(c.Value), Name: c.Name, Description: optional(c.Description),
		})
	}
	return state
}
