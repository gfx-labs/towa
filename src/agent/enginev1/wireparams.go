package enginev1

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/tools/mcp"
	"github.com/gfx-labs/towa/src/transcript/event"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
)

func invalid(format string, args ...any) *acp.RequestError {
	return acp.NewInvalidParams(map[string]any{"error": fmt.Sprintf(format, args...)})
}

// opening is what the requests that open a session have in common.
type opening struct {
	cwd     string
	dirs    []string
	servers []acp.McpServer
	prompt  *acp.SystemPrompt
	options []acp.InitialSessionConfigOption
	meta    acp.Meta
}

// openRequest returns a request that opens a session as the engine takes it.
func openRequest(o opening) (engine.Request, error) {
	prompt, err := systemPrompt(o.prompt)
	if err != nil {
		return engine.Request{}, err
	}
	options := make([]engine.OptionValue, len(o.options))
	for i, entry := range o.options {
		switch {
		case entry.Boolean != nil:
			options[i] = engine.OptionValue{ID: string(entry.Boolean.ConfigId), Value: engine.Value{On: entry.Boolean.Value}, Boolean: true}
		case entry.ValueId != nil:
			options[i] = engine.OptionValue{ID: string(entry.ValueId.ConfigId), Value: engine.Value{ID: string(entry.ValueId.Value)}}
		default:
			return engine.Request{}, invalid("configOptions: an entry has no value")
		}
	}
	return engine.Request{
		Cwd: o.cwd, Dirs: o.dirs, SystemPrompt: prompt, MCPServers: mcpServers(o.servers), Options: options, Meta: o.meta,
	}, nil
}

// systemPrompt checks a request's systemPrompt and returns what the prompt
// builder takes. Only text can be used, and there has to be some.
func systemPrompt(p *acp.SystemPrompt) (*agentctx.SystemPrompt, error) {
	if p == nil {
		return nil, nil
	}
	if p.Mode != acp.SystemPromptModeAppend && p.Mode != acp.SystemPromptModeOverride {
		return nil, invalid("systemPrompt mode %q is not supported", string(p.Mode))
	}
	texts := make([]string, len(p.Content))
	for i, block := range p.Content {
		if block.Text == nil {
			return nil, invalid("systemPrompt content[%d] is not text, and only text is supported", i)
		}
		texts[i] = block.Text.Text
	}
	text := strings.Join(texts, "\n\n")
	if strings.TrimSpace(text) == "" {
		return nil, invalid("systemPrompt content is empty")
	}
	return &agentctx.SystemPrompt{Override: p.Mode == acp.SystemPromptModeOverride, Text: text}, nil
}

// mcpServers returns the servers a request names as the MCP manager takes
// them, which checks them. One without a transport it knows stays without.
func mcpServers(servers []acp.McpServer) []mcp.Server {
	out := make([]mcp.Server, len(servers))
	for i, a := range servers {
		switch {
		case a.Stdio != nil:
			out[i] = mcp.Server{Name: a.Stdio.Name, Transport: config.MCPTransportStdio, Command: a.Stdio.Command, Args: slices.Clone(a.Stdio.Args)}
			for _, e := range a.Stdio.Env {
				out[i].Env = append(out[i].Env, e.Name+"="+e.Value)
			}
		case a.Http != nil:
			out[i] = mcp.Server{Name: a.Http.Name, Transport: config.MCPTransportStreamableHTTP, URL: a.Http.Url, Headers: headers(a.Http.Headers)}
		case a.Sse != nil:
			out[i] = mcp.Server{Name: a.Sse.Name, Transport: config.MCPTransportSSE, URL: a.Sse.Url, Headers: headers(a.Sse.Headers)}
		case a.Acp != nil:
			out[i] = mcp.Server{Name: a.Acp.Name, Transport: mcp.TransportACP, ACPServerID: string(a.Acp.ServerId)}
		}
	}
	return out
}

func headers(list []acp.HttpHeader) map[string]string {
	if len(list) == 0 {
		return nil
	}
	out := make(map[string]string, len(list))
	for _, h := range list {
		out[h.Name] = h.Value
	}
	return out
}

// MessageMCP sends one MCP request to a server the client provides.
func (p peer) MessageMCP(ctx context.Context, call mcp.ACPCall) (any, error) {
	answer, err := p.client.UnstableMessageMcp(ctx, acp.UnstableMessageMcpRequest{
		ServerId: acp.McpServerAcpId(call.ServerID), RequestId: acp.UnstableMcpRequestId(call.RequestID),
		Method: call.Method, Params: call.Params,
	})
	switch {
	case err != nil:
		return nil, err
	case answer.Result != nil:
		return answer.Result.Result, nil
	case answer.Error != nil:
		e := answer.Error.Error
		return nil, &jsonrpc.Error{Code: e.Code, Message: e.Message, Data: []byte(e.Data)}
	}
	return nil, errors.New("the answer has neither a result nor an error")
}

// Elicitation lets the session's MCP servers ask the user through the
// client, in the modes the client advertised. Nil means it takes none.
func (p peer) Elicitation(session event.SessionID) *mcp.Elicitation {
	id, caps := acp.SessionId(session), p.Gate().client.Elicitation
	if caps == nil || caps.Form == nil && caps.Url == nil {
		return nil
	}
	return &mcp.Elicitation{
		Form: caps.Form != nil, URL: caps.Url != nil,
		Create: func(ctx context.Context, ask mcp.Ask) (mcp.Answer, error) {
			var params acp.CreateElicitationRequest
			if ask.URL != "" {
				params.Url = &acp.CreateElicitationUrl{SessionId: id, Message: ask.Message, Url: ask.URL, ElicitationId: acp.ElicitationId(ask.ID)}
			} else {
				schema := acp.ElicitationSchema{Type: acp.ElicitationSchemaTypeObject, Properties: map[string]acp.ElicitationPropertySchema{}}
				if len(ask.Schema) != 0 {
					if err := json.Unmarshal(ask.Schema, &schema); err != nil {
						return mcp.Answer{}, fmt.Errorf("session: requestedSchema: %w", err)
					}
				}
				params.Form = &acp.CreateElicitationForm{SessionId: id, Message: ask.Message, RequestedSchema: schema}
			}
			answer, err := p.client.CreateElicitation(ctx, params)
			switch {
			case err != nil:
				return mcp.Answer{}, err
			case answer.Accept != nil:
				return mcp.Answer{Action: "accept", Content: fields(answer.Accept.Content)}, nil
			case answer.Decline != nil:
				return mcp.Answer{Action: "decline"}, nil
			case answer.Cancel != nil:
				return mcp.Answer{Action: "cancel"}, nil
			}
			return mcp.Answer{}, errors.New("session: the client answered elicitation/create with an unknown action")
		},
		Complete: func(ctx context.Context, id string) error {
			return p.client.CompleteElicitation(ctx, acp.CompleteElicitationNotification{ElicitationId: acp.ElicitationId(id)})
		},
	}
}

// fields returns the content of an accepted form as plain values.
func fields(content map[string]acp.ElicitationContentValue) map[string]any {
	if content == nil {
		return nil
	}
	out := make(map[string]any, len(content))
	for name, v := range content {
		switch {
		case v.String != nil:
			out[name] = string(*v.String)
		case v.Integer != nil:
			out[name] = int64(*v.Integer)
		case v.Number != nil:
			out[name] = float64(*v.Number)
		case v.Boolean != nil:
			out[name] = bool(*v.Boolean)
		case v.StringArray != nil:
			out[name] = []string(*v.StringArray)
		}
	}
	return out
}
