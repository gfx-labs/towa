package loop

import (
	"encoding/base64"
	"errors"
	"fmt"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/provider/hostedimage"
	"github.com/gfx-labs/towa/src/provider/hostedsearch"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/transcript"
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
func (m Mapper) Updates(item transcript.Item, cost *Cost) ([]acp.SessionUpdate, error) {
	if err := item.Validate(); err != nil {
		return nil, err
	}
	switch {
	case item.User != nil:
		if item.User.Harness {
			return nil, nil
		}
		var out []acp.SessionUpdate
		for _, part := range item.User.Parts {
			block, ok, err := Block(part)
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, acp.SessionUpdate{UserMessageChunk: &acp.SessionUpdateUserMessageChunk{Content: block}})
			}
		}
		return out, nil
	case item.Text != nil:
		return []acp.SessionUpdate{TextChunk(item.Text.Text)}, nil
	case item.Thinking != nil:
		// Reasoning only its provider can read has no text to show.
		if item.Thinking.Text == "" {
			return nil, nil
		}
		return []acp.SessionUpdate{ThoughtChunk(item.Thinking.Text)}, nil
	case item.ToolCall != nil:
		call := m.ToolCall(*item.ToolCall)
		return []acp.SessionUpdate{{ToolCall: &call}}, nil
	case item.ToolResult != nil:
		update, err := ToolResult(*item.ToolResult, nil)
		if err != nil {
			return nil, err
		}
		return []acp.SessionUpdate{{ToolCallUpdate: &update}}, nil
	case item.Native != nil:
		return Hosted(item), nil
	case item.Usage != nil:
		if update, ok := m.Usage(*item.Usage, cost.Add(*item.Usage)); ok {
			return []acp.SessionUpdate{{UsageUpdate: &update}}, nil
		}
	}
	return nil, nil
}

// Hosted shows what a provider ran for the model: a web search or an image
// generation. Any other native item gives none.
func Hosted(item transcript.Item) []acp.SessionUpdate {
	if updates := HostedSearch(item); updates != nil {
		return updates
	}
	return HostedImage(item)
}

// HostedImage shows an image the provider generated, as image content of
// the agent's message, with its MIME type. A generation that made no image
// is shown as a failed tool call that says why. Any other item gives none.
func HostedImage(item transcript.Item) []acp.SessionUpdate {
	img, ok := hostedimage.Read(item)
	if !ok {
		return nil
	}
	if !img.Failed {
		return []acp.SessionUpdate{{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: acp.ContentBlock{Image: &acp.ContentBlockImage{
			Type: "image", MimeType: img.MimeType, Data: base64.StdEncoding.EncodeToString(img.Data),
		}}}}}
	}
	name := hostedimage.Name
	status := acp.ToolCallStatusFailed
	return []acp.SessionUpdate{{ToolCall: &acp.SessionUpdateToolCall{
		ToolCallId: acp.ToolCallId(img.ID), Name: &name, Title: "Generate an image", Kind: acp.ToolKindOther, Status: status,
		Content: []acp.ToolCallContent{tools.TextContent("Image generation failed: " + img.Reason)},
	}}}
}

// HostedSearch shows a web search the provider ran as a tool call: the
// update that announces it, the one that ends it, or both when one item
// holds the whole search. Any other item gives none.
func HostedSearch(item transcript.Item) []acp.SessionUpdate {
	ev, ok := hostedsearch.Read(item)
	if !ok {
		return nil
	}
	var out []acp.SessionUpdate
	if ev.Started {
		name, title := hostedsearch.Name, "Search the web"
		if ev.Query != "" {
			title += ": " + ev.Query
		}
		out = append(out, acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{
			ToolCallId: acp.ToolCallId(ev.ID), Name: &name, Title: title, Kind: acp.ToolKindSearch,
			Status: acp.ToolCallStatusInProgress, RawInput: map[string]string{"query": ev.Query},
		}})
	}
	if ev.Done {
		status := acp.ToolCallStatusCompleted
		if ev.Failed {
			status = acp.ToolCallStatusFailed
		}
		out = append(out, acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{
			ToolCallId: acp.ToolCallId(ev.ID), Status: &status, Content: []acp.ToolCallContent{tools.TextContent(ev.Output)},
		}})
	}
	return out
}

// TextChunk is text the model wrote to the user.
func TextChunk(text string) acp.SessionUpdate {
	return acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: textBlock(text)}}
}

// ThoughtChunk is a piece of the model's reasoning.
func ThoughtChunk(text string) acp.SessionUpdate {
	return acp.SessionUpdate{AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{Content: textBlock(text)}}
}

func textBlock(text string) acp.ContentBlock {
	return acp.ContentBlock{Text: &acp.ContentBlockText{Type: "text", Text: text}}
}

// ToolCall is the update that announces a call. Its status is pending: the
// call has not been allowed or started.
func (m Mapper) ToolCall(call transcript.ToolCall) acp.SessionUpdateToolCall {
	out := acp.SessionUpdateToolCall{
		ToolCallId: acp.ToolCallId(call.ID),
		Name:       &call.Name,
		Title:      call.Name,
		Kind:       acp.ToolKindOther,
		Status:     acp.ToolCallStatusPending,
	}
	if len(call.Input) != 0 {
		out.RawInput = call.Input
	}
	tool, ok := m.Tools.Lookup(call.Name)
	if !ok {
		return out
	}
	name := tool.Spec.Name
	out.Name, out.Title = &name, name
	// An argument the tool cannot describe is shown under the tool's name.
	// Running the call reports what is wrong with it.
	if d, err := tool.Describe(call.Input); err == nil {
		out.Title, out.Kind, out.Locations = d.Title, d.Kind, d.Locations
	}
	return out
}

// Status is the tool call status a client sees for an outcome. ACP has no
// status for a cancelled call or one with an unknown outcome: both are
// failed, and the result's text says which.
func Status(outcome transcript.Outcome) (acp.ToolCallStatus, error) {
	switch outcome {
	case transcript.OutcomeCompleted:
		return acp.ToolCallStatusCompleted, nil
	case transcript.OutcomeFailed, transcript.OutcomeCancelled, transcript.OutcomeUnknown:
		return acp.ToolCallStatusFailed, nil
	}
	return "", fmt.Errorf("loop: tool result has the outcome %q, which is not one of the four", outcome)
}

// ToolResult is the update that ends a call. content is what the tool gave
// for the client, such as a diff. When it is empty, as it is for a replay,
// the client is shown what the model got.
func ToolResult(result transcript.ToolResult, content []acp.ToolCallContent) (acp.SessionToolCallUpdate, error) {
	status, err := Status(result.Outcome)
	if err != nil {
		return acp.SessionToolCallUpdate{}, err
	}
	if len(content) == 0 {
		for _, part := range result.Parts {
			block, ok, err := Block(part)
			if err != nil {
				return acp.SessionToolCallUpdate{}, err
			}
			if ok {
				content = append(content, acp.ToolCallContent{Content: &acp.ToolCallContentContent{Type: "content", Content: block}})
			}
		}
	}
	return acp.SessionToolCallUpdate{ToolCallId: acp.ToolCallId(result.CallID), Status: &status, Content: content}, nil
}

// Usage is the update for one model request's usage: how much of the
// model's context the request filled, and total, the session's cost so far,
// when it is known.
func (m Mapper) Usage(u transcript.Usage, total *acp.Cost) (acp.SessionUsageUpdate, bool) {
	if m.ContextSize == nil {
		return acp.SessionUsageUpdate{}, false
	}
	size, ok := m.ContextSize(u.Model)
	if !ok {
		return acp.SessionUsageUpdate{}, false
	}
	return acp.SessionUsageUpdate{
		Meta: harness.Meta(nil, harness.Addition{Model: u.Model}),
		Size: size,
		// What the request read and what it wrote are both in the context
		// of the next request.
		Used: int(u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens + u.OutputTokens),
		Cost: total,
	}, true
}

// TokenUsage is the token_usage update for model requests' usage. ACP's
// inputTokens includes the cache counts, which transcript.Usage keeps apart.
func TokenUsage(u transcript.Usage) acp.SessionUpdate {
	input := int(u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens)
	output := int(u.OutputTokens)
	usage := acp.Usage{TotalTokens: input + output, InputTokens: &input, OutputTokens: &output}
	if u.CacheReadTokens != 0 {
		usage.CachedReadTokens = new(int(u.CacheReadTokens))
	}
	if u.CacheWriteTokens != 0 {
		usage.CachedWriteTokens = new(int(u.CacheWriteTokens))
	}
	if u.ThoughtTokens != 0 {
		usage.ThoughtTokens = new(int(u.ThoughtTokens))
	}
	update := &acp.SessionUpdateTokenUsage{Usage: usage}
	if u.Model != "" {
		update.Model = &u.Model
	}
	return acp.SessionUpdate{TokenUsage: update}
}

// Cost sums what a session's model requests cost, for the cumulative cost
// a usage update carries. The sum is known only while every request had a
// price, all in one currency: a request without one makes it unknown.
type Cost struct {
	total   acp.Cost
	unknown bool
}

// Add counts one request and returns the session's cost so far, or nil when
// it is not known.
func (c *Cost) Add(u transcript.Usage) *acp.Cost {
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

// Block returns a part as ACP content. It reports false for a part a client
// is not shown: a reference to stored content.
func Block(part transcript.Part) (acp.ContentBlock, bool, error) {
	switch {
	case part.Stored != nil:
		return acp.ContentBlock{}, false, nil
	case part.Image != nil:
		return acp.ContentBlock{Image: &acp.ContentBlockImage{
			Type: "image", MimeType: part.Image.MimeType, Data: base64.StdEncoding.EncodeToString(part.Image.Data),
		}}, true, nil
	case part.Audio != nil:
		return acp.ContentBlock{Audio: &acp.ContentBlockAudio{
			Type: "audio", MimeType: part.Audio.MimeType, Data: base64.StdEncoding.EncodeToString(part.Audio.Data),
		}}, true, nil
	case part.Resource != nil:
		r := part.Resource
		var mime *string
		if r.MimeType != "" {
			mime = &r.MimeType
		}
		res := acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: r.URI, MimeType: mime, Text: r.Text}}
		if r.Data != nil {
			res = acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{
				Uri: r.URI, MimeType: mime, Blob: base64.StdEncoding.EncodeToString(r.Data),
			}}
		}
		return acp.ContentBlock{Resource: &acp.ContentBlockResource{Type: "resource", Resource: res}}, true, nil
	case part.Link != nil:
		l := part.Link
		block := &acp.ContentBlockResourceLink{Type: "resource_link", Uri: l.URI, Name: l.Name}
		if l.MimeType != "" {
			block.MimeType = &l.MimeType
		}
		return acp.ContentBlock{ResourceLink: block}, true, nil
	default:
		// A part with nothing else set is text, which may be empty.
		return textBlock(part.Text), true, nil
	}
}

// Part returns ACP content as a transcript part. It is the reverse of
// Block.
func Part(block acp.ContentBlock) (transcript.Part, error) {
	switch {
	case block.Text != nil:
		return transcript.Part{Text: block.Text.Text}, nil
	case block.Image != nil:
		data, err := base64.StdEncoding.DecodeString(block.Image.Data)
		if err != nil {
			return transcript.Part{}, fmt.Errorf("loop: image content is not base64: %w", err)
		}
		return transcript.Part{Image: &transcript.Blob{MimeType: block.Image.MimeType, Data: data}}, nil
	case block.Audio != nil:
		data, err := base64.StdEncoding.DecodeString(block.Audio.Data)
		if err != nil {
			return transcript.Part{}, fmt.Errorf("loop: audio content is not base64: %w", err)
		}
		return transcript.Part{Audio: &transcript.Blob{MimeType: block.Audio.MimeType, Data: data}}, nil
	case block.ResourceLink != nil:
		l := block.ResourceLink
		link := &transcript.Link{URI: l.Uri, Name: l.Name}
		if l.MimeType != nil {
			link.MimeType = *l.MimeType
		}
		return transcript.Part{Link: link}, nil
	case block.Resource != nil:
		switch r := block.Resource.Resource; {
		case r.TextResourceContents != nil:
			res := &transcript.Resource{URI: r.TextResourceContents.Uri, Text: r.TextResourceContents.Text}
			if r.TextResourceContents.MimeType != nil {
				res.MimeType = *r.TextResourceContents.MimeType
			}
			return transcript.Part{Resource: res}, nil
		case r.BlobResourceContents != nil:
			data, err := base64.StdEncoding.DecodeString(r.BlobResourceContents.Blob)
			if err != nil {
				return transcript.Part{}, fmt.Errorf("loop: resource content is not base64: %w", err)
			}
			res := &transcript.Resource{URI: r.BlobResourceContents.Uri, Data: data}
			if r.BlobResourceContents.MimeType != nil {
				res.MimeType = *r.BlobResourceContents.MimeType
			}
			return transcript.Part{Resource: res}, nil
		}
	}
	return transcript.Part{}, errors.New("loop: content block has no variant set")
}

// UserItem returns a prompt as the transcript's user item. A text block with
// no text is left out, as a provider refuses a part that holds nothing. A
// prompt with nothing left is refused here, before it is stored: a stored
// item goes into every later request of the session.
func UserItem(prompt []acp.ContentBlock) (transcript.Item, error) {
	parts := make([]transcript.Part, 0, len(prompt))
	for _, block := range prompt {
		part, err := Part(block)
		if err != nil {
			return transcript.Item{}, err
		}
		if part == (transcript.Part{}) {
			continue
		}
		parts = append(parts, part)
	}
	if len(parts) == 0 {
		return transcript.Item{}, acp.NewInvalidParams(map[string]any{"error": "the prompt has no content"})
	}
	return transcript.Item{User: &transcript.User{Parts: parts}}, nil
}
