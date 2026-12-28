package enginev1

import (
	"encoding/base64"
	"errors"
	"fmt"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// wireUpdate returns an update as the protocol sends it. It reports false
// for one that holds nothing a client can be shown.
func wireUpdate(u event.Update) (acp.SessionUpdate, bool) {
	switch {
	case u.User != nil:
		block, ok := wireBlock(*u.User)
		return acp.SessionUpdate{UserMessageChunk: &acp.SessionUpdateUserMessageChunk{Content: block}}, ok
	case u.Agent != nil:
		block, ok := wireBlock(*u.Agent)
		return acp.SessionUpdate{AgentMessageChunk: &acp.SessionUpdateAgentMessageChunk{Content: block}}, ok
	case u.Thought != nil:
		block, ok := wireBlock(*u.Thought)
		return acp.SessionUpdate{AgentThoughtChunk: &acp.SessionUpdateAgentThoughtChunk{Content: block}}, ok
	case u.ToolCall != nil:
		c := u.ToolCall
		return acp.SessionUpdate{ToolCall: &acp.SessionUpdateToolCall{
			ToolCallId: acp.ToolCallId(c.ID), Name: &c.Name, Title: c.Title,
			Kind: acp.ToolKind(c.Kind), Status: acp.ToolCallStatus(c.Status),
			Locations: wireLocations(c.Locations), RawInput: c.Input, Content: wireContent(c.Content),
		}}, true
	case u.ToolUpdate != nil:
		// The two types have the same fields but for the discriminator.
		c := wireToolUpdate(*u.ToolUpdate)
		return acp.SessionUpdate{ToolCallUpdate: &acp.SessionToolCallUpdate{
			ToolCallId: c.ToolCallId, Title: c.Title, Kind: c.Kind, Status: c.Status,
			Locations: c.Locations, RawInput: c.RawInput, Content: c.Content,
		}}, true
	case u.Plan != nil:
		entries := make([]acp.PlanEntry, len(u.Plan.Entries))
		for i, e := range u.Plan.Entries {
			entries[i] = acp.PlanEntry{Content: e.Content, Status: acp.PlanEntryStatus(e.Status), Priority: acp.PlanEntryPriority(e.Priority)}
		}
		return acp.SessionUpdate{Plan: &acp.SessionUpdatePlan{Entries: entries}}, true
	case u.Context != nil:
		out := &acp.SessionUsageUpdate{
			Meta: flags(harness.Addition{Model: u.Context.Model}),
			Size: int64(u.Context.Size), Used: int64(u.Context.Used),
		}
		if cost := u.Context.Cost; cost != nil {
			out.Cost = &acp.Cost{Amount: cost.Amount, Currency: cost.Currency}
		}
		return acp.SessionUpdate{UsageUpdate: out}, true
	case u.Tokens != nil:
		n := u.Tokens.Usage
		return acp.SessionUpdate{TokenUsage: &acp.SessionUpdateTokenUsage{Model: optional(u.Tokens.Model), Usage: acp.Usage{
			CachedReadTokens: count(n.CachedReadTokens), CachedWriteTokens: count(n.CachedWriteTokens),
			InputTokens: count(n.InputTokens), OutputTokens: count(n.OutputTokens),
			ThoughtTokens: count(n.ThoughtTokens), TotalTokens: int64(n.TotalTokens),
		}}}, true
	case u.Notice != nil:
		return acp.SessionUpdate{Notice: &acp.SessionUpdateNotice{
			SessionUpdate: "notice", Severity: acp.NoticeSeverityWarning,
			Title: u.Notice.Title, Description: optional(u.Notice.Description),
		}}, true
	case u.Compaction != nil:
		out := &acp.SessionCompactionUpdate{CompactionId: acp.CompactionId(u.Compaction.ID), Status: acp.CompactionStatusCompleted}
		if u.Compaction.Summary != "" {
			out.Summary = acp.PatchSet([]acp.ContentBlock{wireText(u.Compaction.Summary)})
		}
		return acp.SessionUpdate{CompactionUpdate: out}, true
	case u.Waiting != nil:
		// This version has no state for a turn that only waits.
		return acp.SessionUpdate{SessionInfoUpdate: &acp.SessionSessionInfoUpdate{
			SessionUpdate: "session_info_update", Meta: flags(harness.Addition{Waiting: u.Waiting}),
		}}, true
	}
	return acp.SessionUpdate{}, false
}

func wireToolUpdate(u event.ToolUpdate) acp.ToolCallUpdate {
	out := acp.ToolCallUpdate{
		ToolCallId: acp.ToolCallId(u.ID), Title: u.Title,
		Locations: wireLocations(u.Locations), RawInput: u.Input, Content: wireContent(u.Content),
	}
	if u.Kind != nil {
		out.Kind = new(acp.ToolKind(*u.Kind))
	}
	if u.Status != nil {
		out.Status = new(acp.ToolCallStatus(*u.Status))
	}
	return out
}

// flags returns the _meta with an addition of names, flags and capabilities,
// which always encode.
func flags(a harness.Addition) acp.Meta {
	var meta acp.Meta
	if err := meta.Set(harness.Key, a); err != nil {
		panic(err)
	}
	return meta
}

func count(n *int) *int64 {
	if n == nil {
		return nil
	}
	return new(int64(*n))
}

func wireLocations(paths []string) []acp.ToolCallLocation {
	if len(paths) == 0 {
		return nil
	}
	out := make([]acp.ToolCallLocation, len(paths))
	for i, path := range paths {
		out[i] = acp.ToolCallLocation{Path: path}
	}
	return out
}

func wireContent(content []event.Content) []acp.ToolCallContent {
	if len(content) == 0 {
		return nil
	}
	out := make([]acp.ToolCallContent, 0, len(content))
	for _, c := range content {
		if d := c.Diff; d != nil {
			out = append(out, acp.ToolCallContent{Diff: &acp.ToolCallContentDiff{Path: d.Path, OldText: d.OldText, NewText: d.NewText, Type: "diff"}})
		} else if block, ok := wireBlock(c.Part); ok {
			out = append(out, acp.ToolCallContent{Content: &acp.ToolCallContentContent{Type: "content", Content: block}})
		}
	}
	return out
}

func wireText(text string) acp.ContentBlock {
	return acp.ContentBlock{Text: &acp.ContentBlockText{Type: "text", Text: text}}
}

// wireBlock returns a part as ACP content. It reports false for a part a
// client is not shown: a reference to stored content.
func wireBlock(part transcript.Part) (acp.ContentBlock, bool) {
	switch {
	case part.Stored != nil:
		return acp.ContentBlock{}, false
	case part.Image != nil:
		return acp.ContentBlock{Image: &acp.ContentBlockImage{
			Type: "image", MimeType: part.Image.MimeType, Data: base64.StdEncoding.EncodeToString(part.Image.Data),
		}}, true
	case part.Audio != nil:
		return acp.ContentBlock{Audio: &acp.ContentBlockAudio{
			Type: "audio", MimeType: part.Audio.MimeType, Data: base64.StdEncoding.EncodeToString(part.Audio.Data),
		}}, true
	case part.Resource != nil:
		r := part.Resource
		res := acp.EmbeddedResourceResource{TextResourceContents: &acp.TextResourceContents{Uri: r.URI, MimeType: optional(r.MimeType), Text: r.Text}}
		if r.Data != nil {
			res = acp.EmbeddedResourceResource{BlobResourceContents: &acp.BlobResourceContents{
				Uri: r.URI, MimeType: optional(r.MimeType), Blob: base64.StdEncoding.EncodeToString(r.Data),
			}}
		}
		return acp.ContentBlock{Resource: &acp.ContentBlockResource{Type: "resource", Resource: res}}, true
	case part.Link != nil:
		l := part.Link
		return acp.ContentBlock{ResourceLink: &acp.ContentBlockResourceLink{
			Type: "resource_link", Uri: l.URI, Name: l.Name, MimeType: optional(l.MimeType),
		}}, true
	default:
		// A part with nothing else set is text, which may be empty.
		return wireText(part.Text), true
	}
}

// promptParts returns a prompt's blocks as transcript parts.
func promptParts(prompt []acp.ContentBlock) ([]transcript.Part, error) {
	parts := make([]transcript.Part, len(prompt))
	for i, block := range prompt {
		part, err := partOf(block)
		if err != nil {
			return nil, err
		}
		parts[i] = part
	}
	return parts, nil
}

// partOf is the reverse of wireBlock.
func partOf(block acp.ContentBlock) (transcript.Part, error) {
	blob := func(kind, mime, data string) (*transcript.Blob, error) {
		raw, err := base64.StdEncoding.DecodeString(data)
		if err != nil {
			return nil, fmt.Errorf("session: %s content is not base64: %w", kind, err)
		}
		return &transcript.Blob{MimeType: mime, Data: raw}, nil
	}
	switch {
	case block.Text != nil:
		return transcript.Part{Text: block.Text.Text}, nil
	case block.Image != nil:
		image, err := blob("image", block.Image.MimeType, block.Image.Data)
		return transcript.Part{Image: image}, err
	case block.Audio != nil:
		audio, err := blob("audio", block.Audio.MimeType, block.Audio.Data)
		return transcript.Part{Audio: audio}, err
	case block.ResourceLink != nil:
		l := block.ResourceLink
		return transcript.Part{Link: &transcript.Link{URI: l.Uri, Name: l.Name, MimeType: value(l.MimeType)}}, nil
	case block.Resource != nil:
		switch r := block.Resource.Resource; {
		case r.TextResourceContents != nil:
			t := r.TextResourceContents
			return transcript.Part{Resource: &transcript.Resource{URI: t.Uri, Text: t.Text, MimeType: value(t.MimeType)}}, nil
		case r.BlobResourceContents != nil:
			b := r.BlobResourceContents
			data, err := blob("resource", value(b.MimeType), b.Blob)
			if err != nil {
				return transcript.Part{}, err
			}
			return transcript.Part{Resource: &transcript.Resource{URI: b.Uri, Data: data.Data, MimeType: data.MimeType}}, nil
		}
	}
	return transcript.Part{}, errors.New("session: content block has no variant set")
}

func value(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
