package engine

import (
	"context"
	"time"

	"github.com/gfx-labs/towa/src/tools/mcp"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Client is the client of one connection, as the package that serves its
// protocol version reaches it. Its methods are called from several
// goroutines.
type Client interface {
	// Sendable reports whether the client takes an update of this type.
	Sendable(update event.Update) bool
	// BooleanOptions reports whether the client takes config options that
	// are booleans. Without it only select options are accepted.
	BooleanOptions() bool

	// Update tells the client what a turn or a replay reports. One the
	// client does not take is left out without an error.
	Update(ctx context.Context, id event.SessionID, update event.Update) error
	// OptionsChanged tells the client that config options changed.
	OptionsChanged(ctx context.Context, id event.SessionID, change OptionsChange) error
	// Commands tells the client the session's slash commands.
	Commands(ctx context.Context, id event.SessionID, commands []Command) error
	// Described tells the client what describes the session.
	Described(ctx context.Context, id event.SessionID, about Description) error

	// Permission asks the user whether a tool call may run.
	Permission(ctx context.Context, id event.SessionID, ask Ask) (Decision, error)
	// Elicitation lets the session's MCP servers ask the user. Nil means
	// the client takes no such questions.
	Elicitation(id event.SessionID) *mcp.Elicitation
	// MessageMCP sends a request to an MCP server the client provides.
	MessageMCP(ctx context.Context, call mcp.ACPCall) (any, error)

	// AfterResponse runs fn once the request of ctx has been answered. It
	// reports false, and does not run it, when ctx is not a request's.
	AfterResponse(ctx context.Context, fn func()) bool
}

// Settings are the config options of a session with their values.
type Settings struct {
	Registry *Registry
	Values   map[string]Value
}

// OptionsChange is a change to a session's config options.
type OptionsChange struct {
	Settings
	// Mode says that the mode is what changed, or changed too.
	Mode bool
	// Answered says that the client asked for the change in a request that
	// is answered with the options.
	Answered bool
}

// Description is what describes a session in a list. A field that is zero
// has not changed.
type Description struct {
	Title   string
	Updated time.Time
}

// Ask is a tool call that needs the user's decision.
type Ask struct {
	Tool string
	Call event.ToolUpdate
}

// Decision is the user's answer to an Ask.
type Decision int

// Decisions. Cancelled is the answer of a client that has cancelled the turn.
const (
	Reject Decision = iota
	AllowOnce
	AllowAlways
	Cancelled
)
