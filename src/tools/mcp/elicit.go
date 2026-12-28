package mcp

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Elicitation passes a server's elicitations on to the client, which asks
// the user. Form and URL are the modes the client takes, and servers are
// told only those.
type Elicitation struct {
	Form bool
	URL  bool
	// Create asks the user and returns the answer.
	Create func(ctx context.Context, ask Ask) (Answer, error)
	// Complete tells the client that the server says the URL elicitation
	// with the id has finished.
	Complete func(ctx context.Context, id string) error
}

// Ask is one elicitation: a form when URL is empty, and otherwise a page
// for the user to visit.
type Ask struct {
	Message string
	// Schema is the JSON schema of the form's fields. It may be empty.
	Schema jsontext.Value
	URL    string
	// ID names a URL elicitation.
	ID string
}

// Answer is what the user did with an Ask.
type Answer struct {
	// Action is accept, decline or cancel.
	Action string
	// Content holds the fields of an accepted form.
	Content map[string]any
}

// options sets the client options that take a server's elicitations.
// The SDK checks a request's mode, schema and URL before calling the
// handler, and checks accepted content against the schema after.
func (e *Elicitation) options(o *sdk.ClientOptions, logger *slog.Logger) {
	caps := &sdk.ElicitationCapabilities{}
	if e.Form {
		caps.Form = &sdk.FormElicitationCapabilities{}
	}
	if e.URL {
		caps.URL = &sdk.URLElicitationCapabilities{}
	}
	// This replaces the SDK's default, roots, which is deprecated and which
	// the harness has none of.
	o.Capabilities = &sdk.ClientCapabilities{Elicitation: caps}
	o.ElicitationHandler = e.create
	o.ElicitationCompleteHandler = func(ctx context.Context, req *sdk.ElicitationCompleteNotificationRequest) {
		err := e.Complete(ctx, req.Params.ElicitationID)
		if err != nil {
			logger.ErrorContext(ctx, "forwarding elicitation completion", "elicitation", req.Params.ElicitationID, "err", err)
		}
	}
}

func (e *Elicitation) create(ctx context.Context, req *sdk.ElicitRequest) (*sdk.ElicitResult, error) {
	var ask Ask
	switch p := req.Params; p.Mode {
	case "", "form":
		if !e.Form {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "the client does not take form elicitation"}
		}
		ask = Ask{Message: p.Message}
		if p.RequestedSchema != nil {
			schema, err := json.Marshal(p.RequestedSchema)
			if err != nil {
				return nil, err
			}
			ask.Schema = schema
		}
	case "url":
		if !e.URL {
			return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: "the client does not take URL elicitation"}
		}
		ask = Ask{Message: p.Message, URL: p.URL, ID: p.ElicitationID}
	default:
		return nil, &jsonrpc.Error{Code: jsonrpc.CodeInvalidParams, Message: fmt.Sprintf("unsupported elicitation mode %q", p.Mode)}
	}
	answer, err := e.Create(ctx, ask)
	if err != nil {
		return nil, fmt.Errorf("mcp: asking the user: %w", err)
	}
	return &sdk.ElicitResult{Action: answer.Action, Content: answer.Content}, nil
}
