package engine

import (
	"errors"
	"fmt"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Error is a request the engine refuses. Any other error is a failure of the
// engine's own.
type Error struct {
	Reason Reason
	// Text says what is wrong. An unknown session has none.
	Text string
	// Data holds what else the client is told, by member name.
	Data map[string]any
}

// Reason is why a request was refused.
type Reason int

// Reasons.
const (
	// Invalid: something in the request cannot be used.
	Invalid Reason = iota
	// Refused: the request cannot be served as things are now.
	Refused
	// UnknownSession: the connection has no such session.
	UnknownSession
	// Unsupported: this host does not have what the request needs.
	Unsupported
)

func (e *Error) Error() string {
	switch {
	case e.Text != "":
		return e.Text
	case e.Reason == UnknownSession:
		return fmt.Sprintf("engine: unknown session %v", e.Data["sessionId"])
	}
	return "engine: not supported"
}

func invalid(format string, args ...any) *Error {
	return &Error{Reason: Invalid, Text: fmt.Sprintf(format, args...)}
}

func unknownSession(id event.SessionID) *Error {
	return &Error{Reason: UnknownSession, Data: map[string]any{"sessionId": id}}
}

func cwdMismatch(asked, stored string) *Error {
	return &Error{Reason: Invalid, Text: "cwd is not the session's working directory", Data: map[string]any{"cwd": asked, "sessionCwd": stored}}
}

// errNoStore answers a request that needs a store on a host without one.
var errNoStore = &Error{Reason: Unsupported}

// storeError turns a store's error into the one the client gets.
func storeError(id event.SessionID, err error) error {
	if errors.Is(err, store.ErrNotFound) {
		return unknownSession(id)
	}
	if leased, ok := errors.AsType[*store.LeasedError](err); ok {
		data := map[string]any{"sessionId": id}
		if leased.PID != 0 {
			data["pid"] = leased.PID
		}
		return &Error{Reason: Refused, Text: "the session is open in another process", Data: data}
	}
	return fmt.Errorf("session: store, session %s: %w", id, err)
}
