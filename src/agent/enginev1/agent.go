// Package enginev1 serves version 1 of the Agent Client Protocol. It turns
// requests into calls of src/agent/engine, which has the sessions and runs
// their turns, and what the engine reports into session updates.
package enginev1

import (
	"context"
	"errors"
	"io"
	"sync"

	acp "github.com/gfx-labs/go-acp"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Client is what the agent calls on the ACP client.
type Client interface {
	SessionUpdate(ctx context.Context, params acp.SessionNotification) error
	RequestPermission(ctx context.Context, params acp.RequestPermissionRequest) (acp.RequestPermissionResponse, error)
	CreateElicitation(ctx context.Context, params acp.CreateElicitationRequest) (acp.CreateElicitationResponse, error)
	CompleteElicitation(ctx context.Context, params acp.CompleteElicitationNotification) error
	// UnstableMessageMcp sends one MCP request to a server the client
	// provides over this connection (mcp/message).
	UnstableMessageMcp(ctx context.Context, params acp.UnstableMessageMcpRequest) (acp.UnstableMessageMcpResponse, error)
}

// Agent is the ACP agent for one connection. It advertises only what it
// implements: a method behind a capability it does not advertise answers
// "Method not found".
type Agent struct {
	host   *engine.Host
	conn   *engine.Conn
	client Client

	mu          sync.Mutex
	initialized bool
	gate        Gate
}

var _ acp.Agent = (*Agent)(nil)

// NewAgent returns the agent for one connection to host. Call SetClient
// before the connection is served, and Close once it has ended.
func NewAgent(host *engine.Host) *Agent {
	a := &Agent{host: host}
	a.conn = host.Connect(peer{a})
	return a
}

// SetClient sets the client the agent sends session updates to. The agent is
// needed to make the connection and the connection is the client, so this
// is a separate step.
func (a *Agent) SetClient(c Client) { a.client = c }

// Close ends the agent's connection: it cancels the turns of the sessions
// that are live on it, waits for them and takes the sessions out of memory.
func (a *Agent) Close(ctx context.Context) error { return a.conn.Close(ctx) }

// ServeConn serves one connection to host: newline-delimited JSON-RPC read
// from and written to rw. It returns when the client hangs up or ctx is
// cancelled, with the error acp's Serve gives: nil when the client closed
// between messages. The connection's turns are then cancelled and its
// sessions taken out of memory. With a store they stay there, for a later
// connection to load.
//
// A read that is blocked when ctx is cancelled stays blocked until rw is
// closed, which is the caller's to do.
func ServeConn(ctx context.Context, host *engine.Host, rw io.ReadWriter) error {
	agent := NewAgent(host)
	conn := acp.NewAgentSideConnection(agent, rw, rw, host.Logger())
	agent.SetClient(conn)
	err := conn.Serve(ctx)
	// Serve has waited for the turns, so this does not wait on a client
	// that is gone. ctx may be cancelled already.
	return errors.Join(err, agent.Close(context.WithoutCancel(ctx)))
}

// Gate returns what the client advertised in initialize. Before initialize
// it is the gate of a client that advertised nothing.
func (a *Agent) Gate() Gate {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.gate
}

// ready reports a request that came before initialize or after the end.
func (a *Agent) ready() error {
	if err := a.conn.Ended(); err != nil {
		return wireError(err)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.initialized {
		return acp.NewInvalidRequest(map[string]any{"error": "initialize must be called first"})
	}
	return nil
}

// stored reports a request that needs the session store and came before
// initialize, or to a host without a store.
func (a *Agent) stored(method string) error {
	if !a.host.Stores() {
		return acp.NewMethodNotFound(method)
	}
	return a.ready()
}

// session returns a session that is live on this connection, or the error
// for an unknown one.
func (a *Agent) session(id acp.SessionId) (*engine.Session, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	s, err := a.conn.Session(event.SessionID(id))
	return s, wireError(err)
}

// wireError turns an error of the engine into the one the client gets. A
// failure with a typed reason carries it in the error's data, so the client
// does not have to read the message.
func wireError(err error) error {
	if refused, ok := errors.AsType[*engine.Error](err); ok {
		return wireRefusal(refused)
	}
	if errors.Is(err, loop.ErrEmptyPrompt) {
		return invalid("%v", err)
	}
	// The loop reports a prompt a hook refused as its own error type. It is
	// carried to the client as a typed stop like the others.
	stopped, ok := errors.AsType[*loop.StopError](err)
	if denied, refused := errors.AsType[*loop.DeniedError](err); refused {
		stopped = &loop.StopError{Stop: harness.Stop{Kind: harness.StopDenied, Message: denied.Reason}}
	} else if !ok {
		return err
	}
	data := harness.Meta(map[string]any{"error": err.Error()}, harness.Addition{Stop: &stopped.Stop})
	// The turn did not start: the request was refused, the agent did not
	// fail.
	if stopped.Stop.Kind == harness.StopDenied {
		return acp.NewInvalidRequest(data)
	}
	if stopped.Stop.Kind == harness.StopAuth {
		return acp.NewAuthRequired(data)
	}
	return acp.NewInternalError(data)
}

func wireRefusal(e *engine.Error) *acp.RequestError {
	data := map[string]any{}
	for name, value := range e.Data {
		data[name] = value
	}
	if e.Text != "" {
		data["error"] = e.Text
	}
	switch e.Reason {
	case engine.UnknownSession:
		return acp.NewResourceNotFound(data)
	case engine.Refused:
		return acp.NewInvalidRequest(data)
	}
	return acp.NewInvalidParams(data)
}
