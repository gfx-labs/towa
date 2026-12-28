package mcp

import (
	"context"
	"encoding/json/v2"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// acpProvider answers the calls of the acp transport as a client does: with
// an MCP SDK server, over one in-memory connection that carries every
// request.
type acpProvider struct {
	serverID string
	conn     sdk.Connection

	mu      sync.Mutex
	waiting map[string]chan *jsonrpc.Response
	// requests counts the calls it was sent, by method.
	requests map[string]int
}

func newACPProvider(t *testing.T, server *sdk.Server, id string) *acpProvider {
	t.Helper()
	serverEnd, clientEnd := sdk.NewInMemoryTransports()
	_, err := server.Connect(t.Context(), serverEnd, nil)
	require.NoError(t, err)
	conn, err := clientEnd.Connect(t.Context())
	require.NoError(t, err)
	p := &acpProvider{serverID: id, conn: conn, waiting: map[string]chan *jsonrpc.Response{}, requests: map[string]int{}}
	go func() {
		for {
			msg, err := conn.Read(context.Background())
			if err != nil {
				return
			}
			if response, ok := msg.(*jsonrpc.Response); ok {
				id, _ := response.ID.Raw().(string)
				p.mu.Lock()
				ch := p.waiting[id]
				delete(p.waiting, id)
				p.mu.Unlock()
				if ch != nil {
					ch <- response
				}
			}
		}
	}()
	t.Cleanup(func() { _ = conn.Close() })
	return p
}

// message runs one inner request, with its logical request ID as the inner
// JSON-RPC ID, as the binding says.
func (p *acpProvider) message(ctx context.Context, call ACPCall) (any, error) {
	if call.ServerID != p.serverID {
		return nil, errors.New("unknown server")
	}
	id := call.RequestID
	innerID, err := jsonrpc.MakeID(id)
	if err != nil {
		return nil, err
	}
	raw, err := json.Marshal(call.Params)
	if err != nil {
		return nil, err
	}
	ch := make(chan *jsonrpc.Response, 1)
	p.mu.Lock()
	p.waiting[id] = ch
	p.requests[call.Method]++
	p.mu.Unlock()
	if err := p.conn.Write(ctx, &jsonrpc.Request{ID: innerID, Method: call.Method, Params: raw}); err != nil {
		return nil, err
	}
	select {
	case response := <-ch:
		if response.Error != nil {
			return nil, response.Error
		}
		var result any
		if err := json.Unmarshal(response.Result, &result); err != nil {
			return nil, err
		}
		return result, nil
	case <-ctx.Done():
		// The call was cancelled. The inner server is told so.
		cancelled, _ := json.Marshal(map[string]any{"requestId": id})
		_ = p.conn.Write(context.Background(), &jsonrpc.Request{Method: "notifications/cancelled", Params: cancelled})
		return nil, ctx.Err()
	}
}

func (p *acpProvider) count(method string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.requests[method]
}

// A server the ACP client provides is listed and called over calls
// to the client, with no second process or endpoint and no initialize.
// A tool's error comes back as the tool's result, and an unknown tool as
// the server's refusal.
func TestACPTransportListsAndCalls(t *testing.T) {
	ctx := t.Context()
	provider := newACPProvider(t, newTestServer(), "tools-1")
	m := newTestManager(t, Options{
		Servers: []Server{{Name: "client", Transport: TransportACP, ACPServerID: "tools-1"}},
		ACP:     provider.message,
	})

	list, err := m.ListTools(ctx, "client")
	require.NoError(t, err)
	assert.Contains(t, toolNames(list), "echo")

	res, err := m.CallTool(ctx, "client", "echo", []byte(`{"text":"hello"}`))
	require.NoError(t, err)
	assert.False(t, res.IsError)
	assert.Equal(t, "hello", textOf(t, res))

	res, err = m.CallTool(ctx, "client", "fail", nil)
	require.NoError(t, err)
	assert.True(t, res.IsError)

	_, err = m.CallTool(ctx, "client", "missing", nil)
	var callErr *CallError
	require.ErrorAs(t, err, &callErr)

	assert.Zero(t, provider.count("initialize"), "the binding has no initialize")
	assert.Positive(t, provider.count("tools/call"))
}

// A call whose context ends is cancelled: the provider's handler sees its context end.
func TestACPTransportCancelsACall(t *testing.T) {
	server := newTestServer()
	started := make(chan struct{})
	stopped := make(chan struct{})
	sdk.AddTool(server, &sdk.Tool{Name: "hang", Description: "Wait until cancelled."},
		func(ctx context.Context, _ *sdk.CallToolRequest, _ struct{}) (*sdk.CallToolResult, any, error) {
			close(started)
			<-ctx.Done()
			close(stopped)
			return nil, nil, ctx.Err()
		})
	provider := newACPProvider(t, server, "tools-1")
	m := newTestManager(t, Options{
		Servers: []Server{{Name: "client", Transport: TransportACP, ACPServerID: "tools-1"}},
		ACP:     provider.message,
	})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		_, err := m.CallTool(ctx, "client", "hang", nil)
		done <- err
	}()
	<-started
	cancel()
	require.Error(t, <-done)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the provider's handler was not cancelled")
	}
}
