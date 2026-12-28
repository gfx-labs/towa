package enginev1

import (
	"context"
	"slices"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
)

// Initialize records what the client supports and answers with the protocol
// version and the agent's capabilities.
func (a *Agent) Initialize(_ context.Context, p acp.InitializeRequest) (acp.InitializeResponse, error) {
	if err := a.conn.Ended(); err != nil {
		return acp.InitializeResponse{}, wireError(err)
	}
	a.mu.Lock()
	a.initialized = true
	a.gate = NewGate(p.ClientCapabilities)
	a.mu.Unlock()

	supports := a.host.Supports()
	sessions := acp.SessionCapabilities{
		Close:   &acp.SessionCloseCapabilities{},
		Options: &acp.SessionOptionsCapabilities{},
		Status:  &acp.SessionStatusCapabilities{},
		Title:   &acp.SessionTitleCapabilities{},
	}
	if supports.AdditionalDirectories {
		sessions.AdditionalDirectories = &acp.SessionAdditionalDirectoriesCapabilities{}
	}
	if supports.SystemPrompt {
		sessions.SystemPrompt = &acp.SessionSystemPromptCapabilities{
			// Append is implied.
			Mode: &acp.SessionSystemPromptModeCapabilities{Override: &acp.SessionSystemPromptOverrideCapabilities{}},
		}
	}
	capabilities := acp.AgentCapabilities{SessionCapabilities: sessions, PromptCapabilities: acp.PromptCapabilities{
		Image: supports.Prompt.Image, Audio: supports.Prompt.Audio, EmbeddedContext: supports.Prompt.EmbeddedContext,
	}}
	if a.host.Stores() {
		capabilities.LoadSession = true
		capabilities.SessionCapabilities.Resume = &acp.SessionResumeCapabilities{}
		capabilities.SessionCapabilities.List = &acp.SessionListCapabilities{}
		capabilities.SessionCapabilities.Delete = &acp.SessionDeleteCapabilities{}
		capabilities.SessionCapabilities.Fork = &acp.SessionForkCapabilities{
			Meta: harness.Meta(nil, harness.Addition{Fork: &harness.ForkCapabilities{Prompt: true, ReadOnly: true, DropTurns: true}}),
		}
		capabilities.SessionCapabilities.Archive = &acp.SessionArchiveCapabilities{}
	}
	if mcp := supports.MCP; mcp != nil {
		capabilities.McpCapabilities = acp.McpCapabilities{Http: mcp.HTTP, Sse: mcp.SSE, Acp: mcp.ACP}
	}
	return acp.InitializeResponse{
		// The only version there is to offer: the client's own when it asked
		// for it, and otherwise the latest this agent supports.
		ProtocolVersion:   acp.ProtocolVersionNumber,
		AgentInfo:         &acp.Implementation{Name: "towa", Version: a.host.Version()},
		AgentCapabilities: capabilities,
		AuthMethods:       a.authMethods(p.ClientCapabilities),
	}, nil
}

// authMethods lists the terminal logins for a client that can run them. A
// client says so with auth.terminal or, as clients did before that field,
// with "terminal-auth" in _meta.
func (a *Agent) authMethods(client acp.ClientCapabilities) []acp.AuthMethod {
	if _, legacy := client.Meta["terminal-auth"]; !client.Auth.Terminal && !legacy {
		return nil
	}
	logins := a.host.Supports().Logins
	methods := make([]acp.AuthMethod, len(logins))
	for i, l := range logins {
		methods[i] = acp.AuthMethod{Terminal: &acp.AuthMethodTerminalInline{
			Id: acp.AuthMethodId(l.ID), Name: l.Name, Description: optional(l.Description), Args: l.Args,
		}}
	}
	return methods
}

// Authenticate checks that a terminal method's login was run. The client
// runs the login itself, and some clients then call authenticate with its id.
func (a *Agent) Authenticate(_ context.Context, p acp.AuthenticateRequest) (acp.AuthenticateResponse, error) {
	supports := a.host.Supports()
	i := slices.IndexFunc(supports.Logins, func(l engine.TerminalLogin) bool { return l.ID == string(p.MethodId) })
	if i < 0 {
		return acp.AuthenticateResponse{}, acp.NewInvalidParams(map[string]any{"error": "unknown authentication method", "methodId": p.MethodId})
	}
	account := supports.Logins[i].Account
	ok, err := supports.LoggedIn(account)
	if err != nil {
		return acp.AuthenticateResponse{}, acp.NewInternalError(map[string]any{"error": err.Error()})
	}
	if !ok {
		return acp.AuthenticateResponse{}, acp.NewAuthRequired(map[string]any{"error": "account " + account + " has no stored login: run the method's login in a terminal first", "methodId": p.MethodId})
	}
	return acp.AuthenticateResponse{}, nil
}

// Logout is not advertised.
func (a *Agent) Logout(context.Context, acp.LogoutRequest) (acp.LogoutResponse, error) {
	return acp.LogoutResponse{}, acp.NewMethodNotFound(acp.AgentMethodLogout)
}

// AuthStatus is not advertised.
func (a *Agent) AuthStatus(context.Context, acp.AuthStatusRequest) (acp.AuthStatusResponse, error) {
	return acp.AuthStatusResponse{}, acp.NewMethodNotFound(acp.AgentMethodAuthStatus)
}
