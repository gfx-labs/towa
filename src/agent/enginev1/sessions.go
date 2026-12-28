package enginev1

import (
	"context"
	"encoding/json/v2"
	"strings"
	"time"

	acp "github.com/gfx-labs/go-acp"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// NewSession creates a session in the request's working directory.
func (a *Agent) NewSession(ctx context.Context, p acp.NewSessionRequest) (acp.NewSessionResponse, error) {
	if err := a.ready(); err != nil {
		return acp.NewSessionResponse{}, err
	}
	r, err := openRequest(opening{
		cwd: p.Cwd, dirs: p.AdditionalDirectories, servers: p.McpServers, prompt: p.SystemPrompt, options: p.ConfigOptions, meta: p.Meta,
	})
	if err != nil {
		return acp.NewSessionResponse{}, err
	}
	opened, err := a.conn.New(ctx, r)
	if err != nil {
		return acp.NewSessionResponse{}, wireError(err)
	}
	return a.created(opened), nil
}

// created is the answer to a request that makes a new session.
func (a *Agent) created(opened engine.Opened) acp.NewSessionResponse {
	return acp.NewSessionResponse{
		SessionId: acp.SessionId(opened.ID()), Modes: modeState(opened.Start), ConfigOptions: a.configOptions(opened.Start),
		Meta: repairMeta(opened.SetAside),
	}
}

func repairMeta(bytes int64) map[string]any {
	if bytes == 0 {
		return nil
	}
	return map[string]any{harness.Key: map[string]any{"repair": map[string]any{"setAsideBytes": bytes}}}
}

// LoadSession brings a stored session into this process and replays its
// history to the client before it answers.
func (a *Agent) LoadSession(ctx context.Context, p acp.LoadSessionRequest) (acp.LoadSessionResponse, error) {
	if err := a.stored(acp.AgentMethodSessionLoad); err != nil {
		return acp.LoadSessionResponse{}, err
	}
	opened, err := a.attach(ctx, p.SessionId, opening{
		cwd: p.Cwd, dirs: p.AdditionalDirectories, servers: p.McpServers, prompt: p.SystemPrompt, options: p.ConfigOptions, meta: p.Meta,
	}, true)
	if err != nil {
		return acp.LoadSessionResponse{}, err
	}
	return acp.LoadSessionResponse{
		Modes: modeState(opened.Start), ConfigOptions: a.configOptions(opened.Start), Meta: repairMeta(opened.SetAside),
	}, nil
}

// ResumeSession brings a stored session into this process without
// replaying its history.
func (a *Agent) ResumeSession(ctx context.Context, p acp.ResumeSessionRequest) (acp.ResumeSessionResponse, error) {
	if err := a.stored(acp.AgentMethodSessionResume); err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	opened, err := a.attach(ctx, p.SessionId, opening{
		cwd: p.Cwd, dirs: p.AdditionalDirectories, servers: p.McpServers, prompt: p.SystemPrompt, options: p.ConfigOptions, meta: p.Meta,
	}, false)
	if err != nil {
		return acp.ResumeSessionResponse{}, err
	}
	return acp.ResumeSessionResponse{
		Modes: modeState(opened.Start), ConfigOptions: a.configOptions(opened.Start), Meta: repairMeta(opened.SetAside),
	}, nil
}

func (a *Agent) attach(ctx context.Context, id acp.SessionId, o opening, replay bool) (engine.Opened, error) {
	r, err := openRequest(o)
	if err != nil {
		return engine.Opened{}, err
	}
	opened, err := a.conn.Attach(ctx, event.SessionID(id), r, replay)
	return opened, wireError(err)
}

// UnstableForkSession copies a session's stored history into an independent
// session and attaches the new session to this connection.
func (a *Agent) UnstableForkSession(ctx context.Context, request acp.UnstableForkSessionRequest) (acp.UnstableForkSessionResponse, error) {
	var response acp.UnstableForkSessionResponse
	// The generator emits stable and unstable copies of these nested
	// types. Convert using the protocol representation, not unsafe casts.
	var p acp.LoadSessionRequest
	if err := wireCopy(request, &p); err != nil {
		return response, err
	}
	if err := a.stored("session/fork"); err != nil {
		return response, err
	}
	r, err := openRequest(opening{cwd: p.Cwd, dirs: p.AdditionalDirectories, servers: p.McpServers, prompt: p.SystemPrompt, meta: p.Meta})
	if err != nil {
		return response, err
	}
	opened, err := a.conn.Fork(ctx, event.SessionID(p.SessionId), r)
	if err != nil {
		return response, wireError(err)
	}
	return response, wireCopy(a.created(opened), &response)
}

func wireCopy(from, to any) error {
	encoded, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, to)
}

// CloseSession cancels the session's turn, waits for it to stop and forgets
// the session. Closing a session that does not exist succeeds.
func (a *Agent) CloseSession(ctx context.Context, p acp.CloseSessionRequest) (acp.CloseSessionResponse, error) {
	if err := a.ready(); err != nil {
		return acp.CloseSessionResponse{}, err
	}
	return acp.CloseSessionResponse{}, wireError(a.conn.CloseSession(ctx, event.SessionID(p.SessionId)))
}

// DeleteSession removes a session from the store.
func (a *Agent) DeleteSession(ctx context.Context, p acp.DeleteSessionRequest) (acp.DeleteSessionResponse, error) {
	if err := a.stored(acp.AgentMethodSessionDelete); err != nil {
		return acp.DeleteSessionResponse{}, err
	}
	return acp.DeleteSessionResponse{}, wireError(a.conn.Delete(ctx, event.SessionID(p.SessionId)))
}

// UnstableArchiveSession closes a session on any connection before hiding it
// from default list results. Its history stays in the store.
func (a *Agent) UnstableArchiveSession(ctx context.Context, p acp.UnstableArchiveSessionRequest) (acp.UnstableArchiveSessionResponse, error) {
	if err := a.stored("session/archive"); err != nil {
		return acp.UnstableArchiveSessionResponse{}, err
	}
	return acp.UnstableArchiveSessionResponse{}, wireError(a.conn.Archive(ctx, event.SessionID(p.SessionId)))
}

// UnstableUnarchiveSession unhides a stored session without attaching it.
func (a *Agent) UnstableUnarchiveSession(ctx context.Context, p acp.UnstableUnarchiveSessionRequest) (acp.UnstableUnarchiveSessionResponse, error) {
	if err := a.stored("session/unarchive"); err != nil {
		return acp.UnstableUnarchiveSessionResponse{}, err
	}
	return acp.UnstableUnarchiveSessionResponse{}, wireError(a.conn.Unarchive(ctx, event.SessionID(p.SessionId)))
}

// UnstableSessionStatus says whether the session is in memory, on any
// connection, or only in the store. It changes nothing.
func (a *Agent) UnstableSessionStatus(ctx context.Context, p acp.UnstableSessionStatusRequest) (acp.UnstableSessionStatusResponse, error) {
	if err := a.ready(); err != nil {
		return acp.UnstableSessionStatusResponse{}, err
	}
	live, err := a.conn.Live(ctx, event.SessionID(p.SessionId))
	switch {
	case err != nil:
		return acp.UnstableSessionStatusResponse{}, wireError(err)
	case live:
		return acp.UnstableSessionStatusResponse{Status: acp.UnstableSessionStatusOpen}, nil
	}
	return acp.UnstableSessionStatusResponse{Status: acp.UnstableSessionStatusSaved}, nil
}

// SetSessionTitle sets a session's title, wherever the session is.
func (a *Agent) SetSessionTitle(ctx context.Context, p acp.SetSessionTitleRequest) (acp.SetSessionTitleResponse, error) {
	if err := a.ready(); err != nil {
		return acp.SetSessionTitleResponse{}, err
	}
	title := strings.TrimSpace(p.Title)
	if err := a.conn.SetTitle(ctx, event.SessionID(p.SessionId), title); err != nil {
		return acp.SetSessionTitleResponse{}, wireError(err)
	}
	return acp.SetSessionTitleResponse{Title: title}, nil
}

// ListSessions lists the stored sessions, oldest first.
func (a *Agent) ListSessions(ctx context.Context, p acp.ListSessionsRequest) (acp.ListSessionsResponse, error) {
	if err := a.stored(acp.AgentMethodSessionList); err != nil {
		return acp.ListSessionsResponse{}, err
	}
	r := engine.ListRequest{Cwd: p.Cwd, Cursor: p.Cursor, Archived: store.ArchivedExclude}
	if p.Archived != nil {
		switch *p.Archived {
		case acp.SessionArchiveFilterExclude:
		case acp.SessionArchiveFilterInclude:
			r.Archived = store.ArchivedAny
		case acp.SessionArchiveFilterOnly:
			r.Archived = store.ArchivedOnly
		default:
			return acp.ListSessionsResponse{}, invalid("archived: unsupported filter %q", *p.Archived)
		}
	}
	page, err := a.conn.List(ctx, r)
	if err != nil {
		return acp.ListSessionsResponse{}, wireError(err)
	}
	// Not nil: the response requires the member.
	resp := acp.ListSessionsResponse{Sessions: make([]acp.SessionInfo, len(page.Sessions)), NextCursor: optional(page.Next)}
	for i, meta := range page.Sessions {
		resp.Sessions[i] = acp.SessionInfo{
			SessionId:             acp.SessionId(meta.ID.String()),
			Cwd:                   meta.Cwd,
			AdditionalDirectories: meta.Dirs,
			UpdatedAt:             new(meta.Updated.UTC().Format(time.RFC3339)),
			Archived:              new(meta.Archived),
			Title:                 optional(meta.Title),
		}
	}
	return resp, nil
}
