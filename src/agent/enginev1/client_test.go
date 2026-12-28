package enginev1_test

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"testing"
	"testing/synctest"

	acp "github.com/gfx-labs/go-acp"
	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/tools/mcp"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// A session's MCP servers reach the client: requests to a server the client
// provides, and questions for the user.
func TestMCPServersReachTheClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		type outcome struct {
			value any
			err   error
		}
		outcomes := make(chan outcome, 4)
		w := serveWith(t, nil, func(o *engine.Options) {
			o.Supports.MCP = &engine.MCPTransports{ACP: true}
			o.Open = func(_ context.Context, base loop.Turn) (engine.Runtime, error) {
				require.Equal(t, []mcp.Server{{Name: "app", Transport: mcp.TransportACP, ACPServerID: "s1"}}, base.McpServers)
				require.True(t, base.Elicitation.Form)
				require.False(t, base.Elicitation.URL)
				return engine.Runtime{Turn: func(ctx context.Context, _ loop.Turn) (loop.Result, error) {
					call := mcp.ACPCall{ServerID: "s1", RequestID: "r1", Method: "tools/list", Params: map[string]jsontext.Value{"a": jsontext.Value(`"b"`)}}
					for range 2 {
						got, err := base.MessageMCP(ctx, call)
						outcomes <- outcome{got, err}
					}
					ask := mcp.Ask{Message: "which?", Schema: jsontext.Value(`{"type":"object","properties":{"n":{"type":"string"},"i":{"type":"integer"}},"required":["n"]}`)}
					for range 2 {
						got, err := base.Elicitation.Create(ctx, ask)
						outcomes <- outcome{got, err}
					}
					return loop.Result{StopReason: event.StopReasonEndTurn}, nil
				}}, nil
			}
		})
		w.Send(
			request(`"init"`, "initialize", `{"protocolVersion":1,"clientCapabilities":{"elicitation":{"form":{}}}}`),
			request(`"new"`, "session/new", `{"cwd":`+workDirJSON+`,"mcpServers":[{"type":"acp","name":"app","serverId":"s1"}]}`),
		)
		responses, _ := w.Await(`"init"`, `"new"`)
		require.Nil(t, responses[`"new"`].Error)
		var created acp.NewSessionResponse
		require.NoError(t, json.Unmarshal(responses[`"new"`].Result, &created))
		id := string(created.SessionId)
		commandNotification(t, w, id)
		w.Send(prompt(`1`, id, "go"))

		exchange := func(method, params, answer string) outcome {
			t.Helper()
			asked := w.Recv()
			require.Equal(t, method, asked.Method)
			require.JSONEq(t, params, string(asked.Params))
			w.Send(`{"jsonrpc":"2.0","id":` + string(asked.ID) + `,"result":` + answer + `}`)
			return <-outcomes
		}
		message := `{"serverId":"s1","requestId":"r1","method":"tools/list","params":{"a":"b"}}`
		got := exchange("mcp/message", message, `{"result":{"tools":[]}}`)
		require.NoError(t, got.err)
		require.Equal(t, jsontext.Value(`{"tools":[]}`), got.value)
		got = exchange("mcp/message", message, `{"error":{"code":-32601,"message":"no such method","data":{"x":1}}}`)
		var failed *jsonrpc.Error
		require.ErrorAs(t, got.err, &failed)
		require.EqualValues(t, -32601, failed.Code)
		require.JSONEq(t, `{"x":1}`, string(failed.Data))

		encoded, err := json.Marshal(id)
		require.NoError(t, err)
		form := `{"mode":"form","sessionId":` + string(encoded) + `,"message":"which?","requestedSchema":{"type":"object","properties":{"n":{"type":"string"},"i":{"type":"integer"}},"required":["n"]}}`
		got = exchange("elicitation/create", form, `{"action":"accept","content":{"n":"7","i":9007199254740993}}`)
		require.NoError(t, got.err)
		require.Equal(t, mcp.Answer{Action: "accept", Content: map[string]any{"n": "7", "i": int64(9007199254740993)}}, got.value)
		got = exchange("elicitation/create", form, `{"action":"decline"}`)
		require.Equal(t, mcp.Answer{Action: "decline"}, got.value)
		w.Await(`1`)
	})
}
