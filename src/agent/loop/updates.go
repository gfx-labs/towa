package loop

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/gfx-labs/towa/src/provider/hostedimage"
	"github.com/gfx-labs/towa/src/provider/hostedsearch"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Mapper turns transcript items into the session updates that show them to
// a client. A running turn and a replay of stored history use the same one,
// so a loaded session looks as it did live.
type Mapper struct {
	// Tools describes tool calls: title, kind and locations. A call to a
	// tool the set does not have is shown under the tool's name with the
	// kind "other".
	Tools tools.Set
	// ContextSize returns the context window of a model in tokens. A usage
	// update needs it, so none is made when it is nil or reports false.
	ContextSize func(model string) (int, bool)
}

// Updates returns the updates for one item, in order. Items a client is not
// shown give none: ModelSwitch, Compaction, Interrupted, a message the
// harness wrote, which a running turn does not send, and a Native item
// that is not a provider's web search or image generation. cost is the session's running cost,
// which a Usage item adds to.
func (m Mapper) Updates(item transcript.Item, cost *Cost) ([]event.Update, error) {
	if err := item.Validate(); err != nil {
		return nil, err
	}
	switch {
	case item.User != nil:
		if item.User.Harness {
			return nil, nil
		}
		var out []event.Update
		for _, part := range item.User.Parts {
			if part.Stored == nil {
				out = append(out, event.Update{User: &part})
			}
		}
		return out, nil
	case item.Text != nil:
		return []event.Update{TextChunk(item.Text.Text)}, nil
	case item.Thinking != nil:
		// Reasoning only its provider can read has no text to show.
		if item.Thinking.Text == "" {
			return nil, nil
		}
		return []event.Update{ThoughtChunk(item.Thinking.Text)}, nil
	case item.ToolCall != nil:
		call := m.ToolCall(*item.ToolCall)
		return []event.Update{{ToolCall: &call}}, nil
	case item.ToolResult != nil:
		update, err := ToolResult(*item.ToolResult, nil)
		if err != nil {
			return nil, err
		}
		return []event.Update{{ToolUpdate: &update}}, nil
	case item.Native != nil:
		return Hosted(item), nil
	case item.Usage != nil:
		if update, ok := m.Usage(*item.Usage, cost.Add(*item.Usage)); ok {
			return []event.Update{{Context: &update}}, nil
		}
	}
	return nil, nil
}

// Hosted shows what a provider ran for the model: a web search or an image
// generation. Any other native item gives none.
func Hosted(item transcript.Item) []event.Update {
	if updates := HostedSearch(item); updates != nil {
		return updates
	}
	return HostedImage(item)
}

// HostedImage shows an image the provider generated, as image content of
// the agent's message, with its MIME type. A generation that made no image
// is shown as a failed tool call that says why. Any other item gives none.
func HostedImage(item transcript.Item) []event.Update {
	img, ok := hostedimage.Read(item)
	if !ok {
		return nil
	}
	if !img.Failed {
		return []event.Update{{Agent: &transcript.Part{Image: &transcript.Blob{MimeType: img.MimeType, Data: img.Data}}}}
	}
	status := event.ToolFailed
	return []event.Update{{ToolCall: &event.ToolCall{
		ID: img.ID, Name: hostedimage.Name, Title: "Generate an image", Kind: event.ToolKindOther, Status: status,
		Content: []event.Content{event.Text("Image generation failed: " + img.Reason)},
	}}}
}

// HostedSearch shows a web search the provider ran as a tool call: the
// update that announces it, the one that ends it, or both when one item
// holds the whole search. Any other item gives none.
func HostedSearch(item transcript.Item) []event.Update {
	ev, ok := hostedsearch.Read(item)
	if !ok {
		return nil
	}
	var out []event.Update
	if ev.Started {
		title := "Search the web"
		if ev.Query != "" {
			title += ": " + ev.Query
		}
		// The error is for a query that is not UTF-8, which it is quoted
		// without.
		query, _ := jsontext.AppendQuote([]byte(`{"query":`), ev.Query)
		out = append(out, event.Update{ToolCall: &event.ToolCall{
			ID: ev.ID, Name: hostedsearch.Name, Title: title, Kind: event.ToolKindSearch,
			Status: event.ToolInProgress, Input: append(query, '}'),
		}})
	}
	if ev.Done {
		status := event.ToolCompleted
		if ev.Failed {
			status = event.ToolFailed
		}
		out = append(out, event.Update{ToolUpdate: &event.ToolUpdate{
			ID: ev.ID, Status: &status, Content: []event.Content{event.Text(ev.Output)},
		}})
	}
	return out
}

// TextChunk is text the model wrote to the user.
func TextChunk(text string) event.Update {
	return event.Update{Agent: &transcript.Part{Text: text}}
}

// ThoughtChunk is a piece of the model's reasoning.
func ThoughtChunk(text string) event.Update {
	return event.Update{Thought: &transcript.Part{Text: text}}
}

// ToolCall is the update that announces a call. Its status is pending: the
// call has not been allowed or started.
func (m Mapper) ToolCall(call transcript.ToolCall) event.ToolCall {
	out := event.ToolCall{
		ID:     call.ID,
		Name:   call.Name,
		Title:  call.Name,
		Kind:   event.ToolKindOther,
		Status: event.ToolPending,
		Input:  call.Input,
	}
	tool, ok := m.Tools.Lookup(call.Name)
	if !ok {
		return out
	}
	out.Name, out.Title = tool.Spec.Name, tool.Spec.Name
	// An argument the tool cannot describe is shown under the tool's name.
	// Running the call reports what is wrong with it.
	if d, err := tool.Describe(call.Input); err == nil {
		out.Title, out.Kind, out.Locations = d.Title, d.Kind, d.Locations
	}
	return out
}

// Status is the tool call status a client sees for an outcome. There is no
// status for a cancelled call or one with an unknown outcome: both are
// failed, and the result's text says which.
func Status(outcome transcript.Outcome) (event.ToolStatus, error) {
	switch outcome {
	case transcript.OutcomeCompleted:
		return event.ToolCompleted, nil
	case transcript.OutcomeFailed, transcript.OutcomeCancelled, transcript.OutcomeUnknown:
		return event.ToolFailed, nil
	}
	return "", fmt.Errorf("loop: tool result has the outcome %q, which is not one of the four", outcome)
}

// ToolResult is the update that ends a call. content is what the tool gave
// for the client, such as a diff. When it is empty, as it is for a replay,
// the client is shown what the model got.
func ToolResult(result transcript.ToolResult, content []event.Content) (event.ToolUpdate, error) {
	status, err := Status(result.Outcome)
	if err != nil {
		return event.ToolUpdate{}, err
	}
	if len(content) == 0 {
		for _, part := range result.Parts {
			if part.Stored == nil {
				content = append(content, event.Content{Part: part})
			}
		}
	}
	return event.ToolUpdate{ID: result.CallID, Status: &status, Content: content}, nil
}

// Usage is the update for one model request's usage: how much of the
// model's context the request filled, and total, the session's cost so far,
// when it is known.
func (m Mapper) Usage(u transcript.Usage, total *transcript.Cost) (event.Context, bool) {
	if m.ContextSize == nil {
		return event.Context{}, false
	}
	size, ok := m.ContextSize(u.Model)
	if !ok {
		return event.Context{}, false
	}
	return event.Context{
		Model: u.Model,
		Size:  size,
		// What the request read and what it wrote are both in the context
		// of the next request.
		Used: int(u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens + u.OutputTokens),
		Cost: total,
	}, true
}

// TokenUsage is the update for model requests' usage. Its
// InputTokens includes the cache counts, which transcript.Usage keeps apart.
func TokenUsage(u transcript.Usage) event.Update {
	input := int(u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens)
	output := int(u.OutputTokens)
	usage := event.Usage{TotalTokens: input + output, InputTokens: &input, OutputTokens: &output}
	if u.CacheReadTokens != 0 {
		usage.CachedReadTokens = new(int(u.CacheReadTokens))
	}
	if u.CacheWriteTokens != 0 {
		usage.CachedWriteTokens = new(int(u.CacheWriteTokens))
	}
	if u.ThoughtTokens != 0 {
		usage.ThoughtTokens = new(int(u.ThoughtTokens))
	}
	return event.Update{Tokens: &event.Tokens{Model: u.Model, Usage: usage}}
}

// Cost sums what a session's model requests cost, for the cumulative cost
// a usage update carries. The sum is known only while every request had a
// price, all in one currency: a request without one makes it unknown.
type Cost struct {
	total   transcript.Cost
	unknown bool
}

// Add counts one request and returns the session's cost so far, or nil when
// it is not known.
func (c *Cost) Add(u transcript.Usage) *transcript.Cost {
	switch {
	case c.unknown:
	case u.Cost == nil, c.total.Currency != "" && c.total.Currency != u.Cost.Currency:
		c.unknown = true
	default:
		c.total.Amount += u.Cost.Amount
		c.total.Currency = u.Cost.Currency
	}
	if c.unknown {
		return nil
	}
	total := c.total
	return &total
}

// ErrEmptyPrompt is a prompt with no content.
var ErrEmptyPrompt = errors.New("the prompt has no content")

// UserItem returns a prompt as the transcript's user item. A text part with
// no text is left out, as a provider refuses a part that holds nothing. A
// prompt with nothing left is refused here, before it is stored: a stored
// item goes into every later request of the session.
func UserItem(prompt []transcript.Part) (transcript.Item, error) {
	parts := make([]transcript.Part, 0, len(prompt))
	for _, part := range prompt {
		if part != (transcript.Part{}) {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 {
		return transcript.Item{}, ErrEmptyPrompt
	}
	return transcript.Item{User: &transcript.User{Parts: parts}}, nil
}
