package engine

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"maps"
	"slices"
	"strings"
	"uuid"

	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/store"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// savedState holds session settings not represented by the store's named
// fields. MCP servers are supplied by each attach, never stored here.
type savedState struct {
	Values       map[string]Value          `json:"values"`
	Overrides    map[string]jsontext.Value `json:"overrides"`
	SystemPrompt *savedPrompt              `json:"systemPrompt,omitzero"`
	Fork         *config.Fork              `json:"fork,omitzero"`
}

// savedPrompt is a system prompt as a client sends it.
type savedPrompt struct {
	Content []savedText `json:"content"`
	Mode    string      `json:"mode"`
}

type savedText struct {
	Text string `json:"text"`
	Type string `json:"type"`
}

const (
	promptAppend   = "append"
	promptOverride = "override"
)

func savePrompt(p *agentctx.SystemPrompt) *savedPrompt {
	if p == nil {
		return nil
	}
	mode := promptAppend
	if p.Override {
		mode = promptOverride
	}
	return &savedPrompt{Mode: mode, Content: []savedText{{Type: "text", Text: p.Text}}}
}

func (p *savedPrompt) prompt() *agentctx.SystemPrompt {
	if p == nil {
		return nil
	}
	texts := make([]string, len(p.Content))
	for i, c := range p.Content {
		texts[i] = c.Text
	}
	return &agentctx.SystemPrompt{Override: p.Mode == promptOverride, Text: strings.Join(texts, "\n\n")}
}

// restored is what a stored session and the request that opens it give the
// session together.
type restored struct {
	values map[string]Value
	fork   *config.Fork
	// meta is the request's _meta with the stored overrides under it.
	meta         map[string]jsontext.Value
	systemPrompt *agentctx.SystemPrompt
}

func (h *Host) restore(meta store.Meta, r Request) (restored, error) {
	var state savedState
	if len(meta.State) > 0 {
		if err := json.Unmarshal(meta.State, &state, json.RejectUnknownMembers(true)); err != nil {
			return restored{}, fmt.Errorf("session: decoding stored state: %w", err)
		}
	}
	out := restored{values: state.Values, fork: state.Fork, systemPrompt: r.SystemPrompt}
	if out.values == nil {
		out.values = map[string]Value{}
	}
	// The named fields remain authoritative for old and new stores alike.
	maps.Copy(out.values, h.storedValues(meta))
	if out.systemPrompt == nil {
		out.systemPrompt = state.SystemPrompt.prompt()
	}
	if err := h.checkSystemPrompt(out.systemPrompt); err != nil {
		return restored{}, err
	}
	out.meta = maps.Clone(r.Meta)
	if out.meta == nil {
		out.meta = map[string]jsontext.Value{}
	}
	overrides := maps.Clone(state.Overrides)
	if overrides == nil {
		overrides = map[string]jsontext.Value{}
	}
	incoming, _, err := harness.Values(r.Meta)
	if err != nil {
		return restored{}, invalid("%v", err)
	}
	maps.Copy(overrides, incoming)
	if len(overrides) > 0 {
		if out.meta[harness.Key], err = json.Marshal(overrides); err != nil {
			return restored{}, err
		}
	}
	return out, nil
}

// overrides returns the overrides in a _meta that ApplyMeta has accepted.
func overrides(meta map[string]jsontext.Value) map[string]jsontext.Value {
	values, _, _ := harness.Values(meta)
	return values
}

// storedMeta reads a session's Meta from the store. An id the store cannot
// hold is an unknown session.
func (c *Conn) storedMeta(ctx context.Context, id event.SessionID) (store.Meta, error) {
	if err := c.Ended(); err != nil {
		return store.Meta{}, err
	}
	parsed, err := uuid.Parse(string(id))
	if err != nil {
		return store.Meta{}, unknownSession(id)
	}
	meta, _, err := c.host.store.Load(ctx, parsed)
	if err != nil {
		return store.Meta{}, storeError(id, err)
	}
	return meta, nil
}

// storedValues returns the config option values kept in a session's Meta,
// for the options this process has.
func (h *Host) storedValues(meta store.Meta) map[string]Value {
	stored := map[string]Value{}
	for id, value := range map[string]string{ModeOption: meta.Mode, ModelOption: meta.Model} {
		if value != "" && h.registry().Option(id) != nil {
			stored[id] = Value{ID: value}
		}
	}
	return stored
}

// fillMeta writes what the session has of the fields SetMeta replaces.
func (s *Session) fillMeta(meta *store.Meta) error {
	meta.Title, meta.Dirs = s.title, s.dirs
	meta.Mode = s.values[ModeOption].ID
	// Without a model option the stored model is not this process's to
	// change.
	if model, ok := s.values[ModelOption]; ok {
		meta.Model = model.ID
	}
	// Select-only overrides have already become config values. Reapplying
	// them later would undo a later change of the option.
	turnOverrides := map[string]jsontext.Value{}
	for _, override := range s.conn.host.registry().Overrides() {
		value, ok := s.overrides[override.Key]
		if !ok {
			continue
		}
		effect, err := override.Parse(value)
		if err != nil {
			return err
		}
		if effect.Turn != nil {
			turnOverrides[override.Key] = value
		}
	}
	state, err := json.Marshal(savedState{
		Values: s.values, Overrides: turnOverrides, SystemPrompt: savePrompt(s.systemPrompt), Fork: s.fork,
	}, json.Deterministic(true))
	if err != nil {
		return err
	}
	meta.State = state
	return nil
}

// persist writes the session's title, directories, mode and model to the
// store when they differ from what it has.
func (s *Session) persist(ctx context.Context) error {
	if s.conn.host.store == nil {
		return nil
	}
	s.mu.Lock()
	meta := s.meta
	err := s.fillMeta(&meta)
	same := meta.Title == s.meta.Title && meta.Mode == s.meta.Mode && meta.Model == s.meta.Model && slices.Equal(meta.Dirs, s.meta.Dirs) && bytes.Equal(meta.State, s.meta.State)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if same {
		return nil
	}
	if err := s.conn.host.store.SetMeta(ctx, meta); err != nil {
		return storeError(s.id, err)
	}
	s.mu.Lock()
	s.meta = meta
	s.mu.Unlock()
	return nil
}
