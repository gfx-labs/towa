package enginev1

import (
	"context"
	"encoding/json/v2"
	"time"
	"uuid"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/store"
)

// UnstableArchiveSession closes a session on any connection before hiding it
// from default list results. Its history stays in the store.
func (a *Agent) UnstableArchiveSession(ctx context.Context, p acp.UnstableArchiveSessionRequest) (acp.UnstableArchiveSessionResponse, error) {
	if a.store == nil {
		return acp.UnstableArchiveSessionResponse{}, acp.NewMethodNotFound("session/archive")
	}
	return acp.UnstableArchiveSessionResponse{}, a.archive(ctx, acp.SessionId(p.SessionId), true)
}

// UnstableUnarchiveSession unhides a stored session without attaching it.
func (a *Agent) UnstableUnarchiveSession(ctx context.Context, p acp.UnstableUnarchiveSessionRequest) (acp.UnstableUnarchiveSessionResponse, error) {
	if a.store == nil {
		return acp.UnstableUnarchiveSessionResponse{}, acp.NewMethodNotFound("session/unarchive")
	}
	return acp.UnstableUnarchiveSessionResponse{}, a.archive(ctx, acp.SessionId(p.SessionId), false)
}

func (a *Agent) archive(ctx context.Context, id acp.SessionId, archived bool) error {
	if err := a.ready(); err != nil {
		return err
	}
	defer a.lock(id)()
	if archived {
		if _, err := a.drain(ctx, id, nil); err != nil {
			return err
		}
	}
	// A loaded archived session can change config concurrently. Hold the
	// same lock from the metadata read through both durable and live writes.
	live, _ := a.lookup(id)
	if live != nil {
		live.setMu.Lock()
		defer live.setMu.Unlock()
	}
	meta, err := a.storedMeta(ctx, id)
	if err != nil {
		return err
	}
	meta.Archived = archived
	if err := a.store.SetMeta(ctx, meta); err != nil {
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

// UnstableForkSession snapshots the source's stored history, or all of it
// before the last turns the request drops, into an independent session and
// attaches the new session to this connection.
func (a *Agent) UnstableForkSession(ctx context.Context, request acp.UnstableForkSessionRequest) (acp.UnstableForkSessionResponse, error) {
	// The generator emits stable and unstable copies of these nested
	// types. Convert using the protocol representation, not unsafe casts.
	var p acp.LoadSessionRequest
	if err := wireCopy(request, &p); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	if a.store == nil {
		return acp.UnstableForkSessionResponse{}, acp.NewMethodNotFound("session/fork")
	}
	if err := a.ready(); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	if err := a.checkRequest(p.Cwd, p.AdditionalDirectories, p.SystemPrompt, p.McpServers); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	fork, requestMeta, err := harness.TakeFork(p.Meta, a.settings.Load().fork)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, invalid("%v", err)
	}
	defer a.lock(p.SessionId)()
	meta, err := a.storedMeta(ctx, p.SessionId)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	plan, err := a.planAttach(attachRequest{meta: requestMeta, systemPrompt: p.SystemPrompt}, meta)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	plan.fork = &fork.Fork
	repaired, err := a.repair(ctx, p.SessionId, meta.ID)
	if err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	to := 0
	if fork.DropTurns > 0 {
		if to, err = a.turnStart(ctx, p.SessionId, meta.ID, fork.DropTurns); err != nil {
			return acp.UnstableForkSessionResponse{}, err
		}
	}
	id := uuid.NewV7()
	s := a.newFromPlan(acp.SessionId(id.String()), p.Cwd, p.AdditionalDirectories, p.McpServers, plan)
	attached := false
	defer a.discard(ctx, s, &attached)
	a.announceAfterResponse(ctx, s)
	if err := a.openRuntime(ctx, s); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	if err := a.storeFork(ctx, s, forkSource{id: p.SessionId, stored: meta.ID, to: to}, id, meta); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	if err := a.takeLease(ctx, s); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	if err := a.put(s, a); err != nil {
		return acp.UnstableForkSessionResponse{}, err
	}
	attached = true
	var response acp.UnstableForkSessionResponse
	err = wireCopy(acp.NewSessionResponse{SessionId: s.id, Modes: modeState(a.registry().Option(engine.ModeOption), plan.values[engine.ModeOption].ID), ConfigOptions: configOptions(a.registry(), plan.values, a.Gate().BooleanOptions()), Meta: repairMeta(repaired)}, &response)
	return response, err
}

// forkSource names the session a fork copies and how many entries of its
// full history, zero for all.
type forkSource struct {
	id     acp.SessionId
	stored uuid.UUID
	to     int
}

// turnStart returns the position in the full history of the prompt that
// starts the turn drop turns before the end. At least one turn must stay.
func (a *Agent) turnStart(ctx context.Context, id acp.SessionId, stored uuid.UUID, drop int) (int, error) {
	entries, err := a.store.History(ctx, stored, store.Range{})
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

func (s *session) forkPrompt() string {
	if s.fork != nil {
		return s.fork.Prompt
	}
	return ""
}

// storeFork writes the fork's meta, taken from the source's, and copies the
// source's history to it.
func (a *Agent) storeFork(ctx context.Context, s *session, source forkSource, id uuid.UUID, meta store.Meta) error {
	meta.ID, meta.ParentID = id, uuid.Nil()
	meta.Cwd, meta.Created, meta.Updated, meta.Archived = s.cwd, time.Now(), time.Now(), false
	if err := a.fillMeta(s, &meta); err != nil {
		return err
	}
	s.meta = meta
	if err := a.store.Fork(ctx, source.stored, meta, source.to); err != nil {
		return storeError(source.id, err)
	}
	return nil
}

func wireCopy(from, to any) error {
	encoded, err := json.Marshal(from)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, to)
}
