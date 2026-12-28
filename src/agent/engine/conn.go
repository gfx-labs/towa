package engine

import (
	"context"
	"fmt"
	"uuid"

	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Conn is one client's connection to a host. A session is live on one
// connection at a time, and the requests a client makes of its sessions are
// methods here and on Session. A request that is refused gives an *Error.
type Conn struct {
	host   *Host
	client Client
	// ended is set once the connection has ended. The host's table lock
	// guards it.
	ended bool
}

// Connect returns the connection of a client. Close it once it has ended.
func (h *Host) Connect(client Client) *Conn { return &Conn{host: h, client: client} }

// Close cancels the turns of the sessions that are live on the connection,
// waits for them and takes the sessions out of memory. The connection
// accepts no session afterwards.
func (c *Conn) Close(ctx context.Context) error {
	c.host.mu.Lock()
	c.ended = true
	c.host.mu.Unlock()
	return c.host.release(ctx, c.host.sessions(c))
}

// Ended reports, as an *Error, that the connection or the host has ended.
func (c *Conn) Ended() error {
	c.host.mu.Lock()
	defer c.host.mu.Unlock()
	if c.ended || c.host.ending {
		return &Error{Reason: Refused, Text: "connection or host has ended"}
	}
	return nil
}

// Session returns a session that is live on this connection.
func (c *Conn) Session(id event.SessionID) (*Session, error) {
	if err := c.Ended(); err != nil {
		return nil, err
	}
	// A session that is live on another connection is unknown to this one
	// until it loads or resumes it.
	s := c.host.lookup(id)
	if s == nil || s.conn != c || s.turns.isClosed() {
		return nil, unknownSession(id)
	}
	return s, nil
}

// CloseSession cancels the session's turn, waits for it to stop and forgets
// the session. Closing a session that does not exist succeeds.
func (c *Conn) CloseSession(ctx context.Context, id event.SessionID) error {
	if err := c.Ended(); err != nil {
		return err
	}
	// A session that is live on another connection is not this one's to
	// close, and is unknown to it like any session it has not loaded.
	defer c.host.lock(id)()
	s, err := c.host.drain(ctx, id, c)
	if err != nil || s == nil {
		return err
	}
	c.host.logger.Info("session closed", "session", id)
	return nil
}

// Live reports whether a session is in memory, on any connection. One that
// is only in the store is not, and one that is in neither is an error.
func (c *Conn) Live(ctx context.Context, id event.SessionID) (bool, error) {
	if err := c.Ended(); err != nil {
		return false, err
	}
	if c.host.lookup(id) != nil {
		return true, nil
	}
	if c.host.store == nil {
		return false, unknownSession(id)
	}
	_, err := c.storedMeta(ctx, id)
	return false, err
}

// Delete removes a session from the store. One that is live in this
// process, on any connection, is closed first: its turn is cancelled and
// waited for.
func (c *Conn) Delete(ctx context.Context, id event.SessionID) error {
	if c.host.store == nil {
		return errNoStore
	}
	if err := c.Ended(); err != nil {
		return err
	}
	defer c.host.lock(id)()
	meta, err := c.storedMeta(ctx, id)
	if err != nil {
		return err
	}
	if _, err := c.host.drain(ctx, id, nil); err != nil {
		return err
	}
	if err := c.host.store.Delete(ctx, meta.ID); err != nil {
		return storeError(id, err)
	}
	c.host.logger.Info("session deleted", "session", id)
	return nil
}

// Archive closes a session on any connection and hides it from lists that
// do not ask for archived ones. Its history stays in the store.
func (c *Conn) Archive(ctx context.Context, id event.SessionID) error {
	return c.setArchived(ctx, id, true)
}

// Unarchive shows an archived session in lists again. It does not open it.
func (c *Conn) Unarchive(ctx context.Context, id event.SessionID) error {
	return c.setArchived(ctx, id, false)
}

func (c *Conn) setArchived(ctx context.Context, id event.SessionID, archived bool) error {
	if c.host.store == nil {
		return errNoStore
	}
	if err := c.Ended(); err != nil {
		return err
	}
	defer c.host.lock(id)()
	if archived {
		if _, err := c.host.drain(ctx, id, nil); err != nil {
			return err
		}
	}
	// A loaded archived session can change config concurrently. Hold the
	// same lock from the metadata read through both durable and live writes.
	live := c.host.lookup(id)
	if live != nil {
		live.setMu.Lock()
		defer live.setMu.Unlock()
	}
	meta, err := c.storedMeta(ctx, id)
	if err != nil {
		return err
	}
	meta.Archived = archived
	if err := c.host.store.SetMeta(ctx, meta); err != nil {
		return storeError(id, err)
	}
	// Unarchiving does not close a session that was explicitly loaded while
	// archived. Keep its next metadata write from restoring the old flag.
	if live != nil {
		live.mu.Lock()
		live.meta.Archived = archived
		live.mu.Unlock()
	}
	return nil
}

// SetTitle sets a session's title. The session need not be live on this
// connection: one that is live on another has that connection's client told,
// and one that is only in the store has the title written there. With a
// store the title is written before this returns.
func (c *Conn) SetTitle(ctx context.Context, id event.SessionID, title string) error {
	if err := c.Ended(); err != nil {
		return err
	}
	// Held so that the session is not loaded on a connection between the
	// lookup and the write, which would then keep the old title.
	defer c.host.lock(id)()
	if s := c.host.lookup(id); s != nil {
		return s.setTitle(ctx, title)
	}
	if c.host.store == nil {
		return unknownSession(id)
	}
	meta, err := c.storedMeta(ctx, id)
	switch {
	case err != nil:
		return err
	case title == "":
		return errNoTitle
	}
	meta.Title = title
	if err := c.host.store.SetMeta(ctx, meta); err != nil {
		return storeError(id, err)
	}
	return nil
}

var errNoTitle = invalid("title is empty")

func (s *Session) setTitle(ctx context.Context, title string) error {
	if title == "" {
		return errNoTitle
	}
	if err := s.announce(ctx); err != nil {
		return err
	}
	s.setMu.Lock()
	defer s.setMu.Unlock()
	s.mu.Lock()
	if s.turns.isClosed() {
		s.mu.Unlock()
		return unknownSession(s.id)
	}
	s.title = title
	s.mu.Unlock()
	if err := s.persist(ctx); err != nil {
		return err
	}
	return s.conn.client.Described(ctx, s.id, Description{Title: title})
}

// ListRequest says which stored sessions to list.
type ListRequest struct {
	// Cwd lists only the sessions with this working directory. Nil lists
	// those of any.
	Cwd      *string
	Archived store.Archived
	// Cursor is the Next of the page before. Nil starts at the first page.
	Cursor *string
}

// Page is a part of the list of stored sessions.
type Page struct {
	Sessions []store.Meta
	// Next asks for the page after this one. Empty on the last.
	Next string
}

// List lists the stored sessions, oldest first. Sessions spawned as
// subagents are left out: a client learns of them from their parent.
func (c *Conn) List(ctx context.Context, r ListRequest) (Page, error) {
	if c.host.store == nil {
		return Page{}, errNoStore
	}
	if err := c.Ended(); err != nil {
		return Page{}, err
	}
	filter := store.Filter{Archived: r.Archived}
	if r.Cwd != nil {
		if err := c.host.checkDirs(*r.Cwd, nil); err != nil {
			return Page{}, err
		}
		filter.Cwd = *r.Cwd
	}
	// The cursor is the id of the last session of the page before. Ids
	// are UUIDv7 and the store lists them in order, so a session created
	// or deleted between two pages does not repeat or hide another.
	after := uuid.Nil()
	if r.Cursor != nil {
		id, err := uuid.Parse(*r.Cursor)
		if err != nil {
			return Page{}, invalid("cursor is not one this agent gave")
		}
		after = id
	}
	metas, err := c.host.store.List(ctx, filter)
	if err != nil {
		return Page{}, fmt.Errorf("session: listing sessions: %w", err)
	}
	size := c.host.settings.Load().session.ListPageSize
	var page Page
	for _, meta := range metas {
		if meta.ParentID != uuid.Nil() || meta.ID.Compare(after) <= 0 {
			continue
		}
		if size > 0 && len(page.Sessions) == size {
			page.Next = page.Sessions[size-1].ID.String()
			break
		}
		page.Sessions = append(page.Sessions, meta)
	}
	return page, nil
}
