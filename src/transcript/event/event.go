// Package event is what a running turn tells whoever watches it: text as it
// is written, tool calls and how they end, the plan and usage. The loop and
// the tools speak only this. The package that serves a client protocol
// turns it into that protocol's messages.
package event

import (
	"encoding/json/jsontext"

	"github.com/gfx-labs/towa/src/transcript"
)

// SessionID names a session.
type SessionID string

// Update is one thing that happened. Exactly one field is set.
type Update struct {
	// User is content of the user's prompt, in a replay of stored history.
	User *transcript.Part
	// Agent is content the model wrote to the user: a piece of text while
	// it streams, or an image.
	Agent *transcript.Part
	// Thought is a piece of the model's reasoning.
	Thought *transcript.Part
	// ToolCall announces a call.
	ToolCall *ToolCall
	// ToolUpdate changes a call that was announced.
	ToolUpdate *ToolUpdate
	// Plan replaces the plan.
	Plan *Plan
	// Context is how full the model's context is.
	Context *Context
	// Tokens is what one model request used.
	Tokens *Tokens
	// Notice is for the user and not part of the conversation.
	Notice *Notice
	// Compaction is a finished compaction.
	Compaction *Compaction
	// Waiting is true when the model ended its response and only background
	// work goes on, and false when that is over.
	Waiting *bool
}

// ToolKind says what a tool call does, for a client that shows an icon.
type ToolKind string

// Kinds of tool call.
const (
	ToolKindRead    ToolKind = "read"
	ToolKindEdit    ToolKind = "edit"
	ToolKindDelete  ToolKind = "delete"
	ToolKindSearch  ToolKind = "search"
	ToolKindExecute ToolKind = "execute"
	ToolKindThink   ToolKind = "think"
	ToolKindFetch   ToolKind = "fetch"
	ToolKindOther   ToolKind = "other"
)

// ToolStatus is how far a tool call is.
type ToolStatus string

// Statuses of a tool call. One that was cancelled, or whose outcome is not
// known, is failed, and its content says which.
const (
	// ToolPending: not allowed or started yet.
	ToolPending    ToolStatus = "pending"
	ToolInProgress ToolStatus = "in_progress"
	ToolCompleted  ToolStatus = "completed"
	ToolFailed     ToolStatus = "failed"
)

// ToolCall announces a tool call.
type ToolCall struct {
	ID    string
	Name  string
	Title string
	Kind  ToolKind
	// Status is how far the call is.
	Status ToolStatus
	// Locations are the paths the call works on.
	Locations []string
	// Input is the call's argument. Nil means the model is still writing
	// it.
	Input   jsontext.Value
	Content []Content
}

// ToolUpdate changes a tool call. A field that is nil or empty leaves what
// was there. Content replaces it as a whole.
type ToolUpdate struct {
	ID        string
	Title     *string
	Kind      *ToolKind
	Status    *ToolStatus
	Locations []string
	Input     jsontext.Value
	Content   []Content
}

// Content is one piece of what a tool call shows: a Diff, or else Part.
type Content struct {
	Part transcript.Part
	Diff *Diff
}

// Text is text as content.
func Text(text string) Content { return Content{Part: transcript.Part{Text: text}} }

// Diff is a change to a file, as its old and new text.
type Diff struct {
	Path string
	// OldText is nil for a file that was new or was not text.
	OldText *string
	NewText string
}

// Plan is the model's list of what it is doing, whole.
type Plan struct{ Entries []PlanEntry }

// PlanEntry is one item of a plan. Status and Priority are words of
// src/tools/todo, which are also the protocol's.
type PlanEntry struct {
	Content  string
	Status   string
	Priority string
}

// Context is how much of a model's context the conversation fills after a
// request.
type Context struct {
	Model string
	// Size is the model's context window and Used what is in it, in tokens.
	Size, Used int
	// Cost is the session's cost so far, nil when it is not known.
	Cost *transcript.Cost
}

// Tokens is what one model request used.
type Tokens struct {
	Model string
	Usage Usage
}

// Usage is a sum of token counts. InputTokens includes the cache counts in
// Tokens, and excludes them in a turn's or subagent's total. The JSON names
// are what a model reads in a subagent's result.
type Usage struct {
	CachedReadTokens  *int `json:"cachedReadTokens,omitzero"`
	CachedWriteTokens *int `json:"cachedWriteTokens,omitzero"`
	InputTokens       *int `json:"inputTokens,omitzero"`
	OutputTokens      *int `json:"outputTokens,omitzero"`
	ThoughtTokens     *int `json:"thoughtTokens,omitzero"`
	TotalTokens       int  `json:"totalTokens"`
}

// Notice warns the user of something, such as a retried model request.
type Notice struct {
	Title       string
	Description string
}

// Compaction is a finished compaction. Summary is empty when its text is
// the provider's own and cannot be shown.
type Compaction struct {
	ID      string
	Summary string
}

// StopReason is why a turn ended.
type StopReason string

// Reasons a turn ends. A turn that fails has none and returns an error.
const (
	// StopReasonEndTurn: the model was done.
	StopReasonEndTurn StopReason = "end_turn"
	// StopReasonMaxTokens: the model's output limit cut its response off.
	StopReasonMaxTokens StopReason = "max_tokens"
	// StopReasonMaxTurnRequests: a configured limit was reached.
	StopReasonMaxTurnRequests StopReason = "max_turn_requests"
	// StopReasonRefusal: the model refused.
	StopReasonRefusal StopReason = "refusal"
	// StopReasonCancelled: the client cancelled the turn.
	StopReasonCancelled StopReason = "cancelled"
)
