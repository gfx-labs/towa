package engine

import (
	"context"
	"fmt"
	"maps"
	"time"
	"uuid"

	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Attach makes a stored session live on this connection. With replay it
// sends the client the session's history before it returns.
//
// A session that is already live in this process, on this connection or on
// another, is taken over and started again from the store: its running turn
// is cancelled and waited for, as CloseSession does, and the session is
// rebuilt from what the store holds and belongs to this connection.
// Config values, turn overrides and the system prompt survive in State.
// Tools allowed "always" are connection-local and are not restored.
func (c *Conn) Attach(ctx context.Context, id event.SessionID, r Request, replay bool) (Opened, error) {
	if c.host.store == nil {
		return Opened{}, errNoStore
	}
	if err := c.Ended(); err != nil {
		return Opened{}, err
	}
	if err := c.host.check(r); err != nil {
		return Opened{}, err
	}
	// One at a time for a session, so that two loads cannot both make it
	// live.
	defer c.host.lock(id)()

	meta, err := c.storedMeta(ctx, id)
	if err != nil {
		return Opened{}, err
	}
	if meta.Cwd != r.Cwd {
		return Opened{}, cwdMismatch(r.Cwd, meta.Cwd)
	}
	plan, live, err := c.planAfterDrain(ctx, id, r, meta)
	if err != nil {
		return Opened{}, err
	}

	s := c.newFromPlan(id, r, plan)
	s.meta = plan.stored
	attached := false
	defer s.discard(ctx, &attached)
	// Before the repair, which writes to the log.
	if err := s.takeLease(ctx); err != nil {
		return Opened{}, err
	}
	setAside, err := c.host.repair(ctx, id, s.meta.ID)
	if err != nil {
		return Opened{}, err
	}
	s.announceAfterResponse(ctx)
	if err := s.openRuntime(ctx); err != nil {
		return Opened{}, err
	}
	if err := s.persist(ctx); err != nil {
		return Opened{}, err
	}
	if replay {
		if err := s.replay(ctx); err != nil {
			return Opened{}, err
		}
	}
	// The client named the session, so this can go out before the answer.
	if err := c.client.Described(ctx, id, Description{Title: plan.stored.Title, Updated: plan.stored.Updated}); err != nil {
		return Opened{}, err
	}
	if err := c.host.put(s); err != nil {
		return Opened{}, err
	}
	attached = true
	c.host.logger.Info("session attached from the store", "session", id, "replayed", replay, "was_live", live)
	return Opened{Session: s, Start: plan.start, SetAside: setAside}, nil
}

// repair checks even a resume's tail, which does not replay history.
func (h *Host) repair(ctx context.Context, id event.SessionID, stored uuid.UUID) (int64, error) {
	n, err := h.store.Repair(ctx, stored)
	if err != nil {
		return 0, storeError(id, err)
	}
	if n > 0 {
		h.logger.WarnContext(ctx, "session torn tail set aside", "session", id, "set_aside_bytes", n)
		h.repairs.Add(ctx, 1)
	}
	return n, nil
}

// attachPlan is what a stored session starts with in this process.
type attachPlan struct {
	restored
	stored  store.Meta
	start   Settings
	perTurn []func(*loop.Turn)
}

// planAttach works out the state, system prompt and config values the
// request and the stored meta give the session.
func (c *Conn) planAttach(r Request, meta store.Meta) (attachPlan, error) {
	state, err := c.host.restore(meta, r)
	if err != nil {
		return attachPlan{}, err
	}
	values, perTurn, err := c.startValues(state.meta, r.Options, state.values)
	if err != nil {
		return attachPlan{}, err
	}
	return attachPlan{
		restored: state, stored: meta, perTurn: perTurn,
		start: Settings{Registry: c.host.registry(), Values: values},
	}, nil
}

// planAfterDrain plans the attach, then takes the session over from
// whichever connection has it. live says one had it, in which case the plan
// is made again from the metadata it left.
func (c *Conn) planAfterDrain(ctx context.Context, id event.SessionID, r Request, meta store.Meta) (plan attachPlan, live bool, err error) {
	plan, err = c.planAttach(r, meta)
	if err != nil {
		return attachPlan{}, false, err
	}
	// From whichever connection has it. Its client is told nothing, since
	// the protocol has no message for it: the turn it was running answers
	// as cancelled, and its next request for the session answers that the
	// session is unknown.
	drained, err := c.host.drain(ctx, id, nil)
	if err != nil || drained == nil {
		return plan, false, err
	}
	// The old turn may have updated metadata while it stopped.
	meta, err = c.storedMeta(ctx, id)
	if err != nil {
		return attachPlan{}, true, err
	}
	plan, err = c.planAttach(r, meta)
	return plan, true, err
}

// newFromPlan makes a session that starts from a stored one, not yet open.
func (c *Conn) newFromPlan(id event.SessionID, r Request, plan attachPlan) *Session {
	s := c.newSession(id, r)
	s.systemPrompt, s.fork, s.title = plan.systemPrompt, plan.fork, plan.stored.Title
	s.values, s.perTurn, s.overrides = maps.Clone(plan.start.Values), plan.perTurn, overrides(plan.meta)
	return s
}

// replay sends the stored history of the session to the client.
func (s *Session) replay(ctx context.Context) error {
	var mapper loop.Mapper
	if m := s.turns.runtime.Mapper; m != nil {
		mapper = *m
	}
	// Every entry, including the ones a compaction took out of the
	// model's context: the client saw them.
	entries, err := s.conn.host.store.History(ctx, s.meta.ID, store.Range{})
	if err != nil {
		return storeError(s.id, err)
	}
	var cost loop.Cost
	for entry, err := range entries {
		if err != nil {
			return storeError(s.id, err)
		}
		updates, err := mapper.Updates(entry.Item, &cost)
		if err != nil {
			return fmt.Errorf("session: replaying entry %s of session %s: %w", entry.ID, s.id, err)
		}
		for _, update := range updates {
			if err := s.conn.client.Update(ctx, s.id, update); err != nil {
				return err
			}
		}
	}
	return nil
}

// Fork copies the source's stored history, or all of it before the last
// turns the request drops, into an independent session and makes the new
// session live on this connection.
func (c *Conn) Fork(ctx context.Context, source event.SessionID, r Request) (Opened, error) {
	if c.host.store == nil {
		return Opened{}, errNoStore
	}
	if err := c.Ended(); err != nil {
		return Opened{}, err
	}
	if err := c.host.check(r); err != nil {
		return Opened{}, err
	}
	fork, requestMeta, err := harness.TakeFork(r.Meta, c.host.settings.Load().fork)
	if err != nil {
		return Opened{}, invalid("%v", err)
	}
	r.Meta = requestMeta
	defer c.host.lock(source)()
	meta, err := c.storedMeta(ctx, source)
	if err != nil {
		return Opened{}, err
	}
	plan, err := c.planAttach(r, meta)
	if err != nil {
		return Opened{}, err
	}
	plan.fork = &fork.Fork
	setAside, err := c.host.repair(ctx, source, meta.ID)
	if err != nil {
		return Opened{}, err
	}
	to := 0
	if fork.DropTurns > 0 {
		if to, err = c.host.turnStart(ctx, source, meta.ID, fork.DropTurns); err != nil {
			return Opened{}, err
		}
	}
	id := uuid.NewV7()
	s := c.newFromPlan(event.SessionID(id.String()), r, plan)
	attached := false
	defer s.discard(ctx, &attached)
	s.announceAfterResponse(ctx)
	if err := s.openRuntime(ctx); err != nil {
		return Opened{}, err
	}
	s.meta = meta
	s.meta.ID, s.meta.ParentID = id, uuid.Nil()
	s.meta.Cwd, s.meta.Created, s.meta.Updated, s.meta.Archived = s.cwd, time.Now(), time.Now(), false
	if err := s.fillMeta(&s.meta); err != nil {
		return Opened{}, err
	}
	if err := c.host.store.Fork(ctx, meta.ID, s.meta, to); err != nil {
		return Opened{}, storeError(source, err)
	}
	if err := s.takeLease(ctx); err != nil {
		return Opened{}, err
	}
	if err := c.host.put(s); err != nil {
		return Opened{}, err
	}
	attached = true
	return Opened{Session: s, Start: plan.start, SetAside: setAside}, nil
}

// turnStart returns the position in the full history of the prompt that
// starts the turn drop turns before the end. At least one turn must stay.
func (h *Host) turnStart(ctx context.Context, id event.SessionID, stored uuid.UUID, drop int) (int, error) {
	entries, err := h.store.History(ctx, stored, store.Range{})
	if err != nil {
		return 0, storeError(id, err)
	}
	var prompts []int
	position := 0
	for entry, err := range entries {
		if err != nil {
			return 0, storeError(id, err)
		}
		if entry.Prompt() {
			prompts = append(prompts, position)
		}
		position++
	}
	if drop >= len(prompts) {
		return 0, invalid("the session has %d turns: a fork can drop at most %d", len(prompts), max(len(prompts)-1, 0))
	}
	return prompts[len(prompts)-drop], nil
}
