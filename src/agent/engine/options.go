package engine

import (
	"context"
	"encoding/json/jsontext"
	"maps"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// OptionValue is a value for one config option.
type OptionValue struct {
	ID    string
	Value Value
	// Boolean says that the client gave a value of an option that is a
	// boolean.
	Boolean bool
}

// Options returns the config options a new session in cwd would start with,
// or those a stored one would when stored is not nil. It creates nothing.
func (c *Conn) Options(ctx context.Context, cwd string, dirs []string, stored *event.SessionID) (Settings, error) {
	if err := c.Ended(); err != nil {
		return Settings{}, err
	}
	if err := c.host.checkDirs(cwd, dirs); err != nil {
		return Settings{}, err
	}
	var kept map[string]Value
	if stored != nil {
		// What opening it would answer, which needs the store.
		if c.host.store == nil {
			return Settings{}, invalid("sessionId needs session/load or session/resume, which are not supported")
		}
		meta, err := c.storedMeta(ctx, *stored)
		if err != nil {
			return Settings{}, err
		}
		if meta.Cwd != cwd {
			return Settings{}, cwdMismatch(cwd, meta.Cwd)
		}
		state, err := c.host.restore(meta, Request{})
		if err != nil {
			return Settings{}, err
		}
		kept = state.values
	}
	values, _, err := c.startValues(nil, nil, kept)
	return Settings{Registry: c.host.registry(), Values: values}, err
}

// startValues returns the config option values a session starts with and
// the changes its _meta overrides make to each turn. stored holds values
// kept with a stored session. The order is: defaults, stored values, the
// request's _meta.towa, the request's options. After each step the
// options whose choices follow other values are aligned, so a model chosen
// in a step gives the effort choices of the next.
func (c *Conn) startValues(meta map[string]jsontext.Value, initial []OptionValue, stored map[string]Value) (map[string]Value, []func(*loop.Turn), error) {
	registry := c.host.registry()
	values := registry.Defaults()
	maps.Copy(values, stored)
	registry.Align(values)
	perTurn, err := registry.ApplyMeta(meta, values)
	if err != nil {
		return nil, nil, invalid("%v", err)
	}
	registry.Align(values)
	// Initial values are applied in order. Unlike a change to an open
	// session, the protocol has an entry that does not apply ignored, and
	// only a repeated id rejected.
	seen := map[string]bool{}
	for _, entry := range initial {
		if seen[entry.ID] {
			return nil, nil, invalid("configOptions: %q is set twice", entry.ID)
		}
		seen[entry.ID] = true
		option := registry.Option(entry.ID)
		if option == nil || option.Boolean != entry.Boolean || option.Boolean && !c.client.BooleanOptions() {
			c.host.logger.Debug("initial config option ignored", "option", entry.ID)
			continue
		}
		resolved, err := option.Check(entry.Value, values)
		if err != nil {
			c.host.logger.Debug("initial config option ignored", "option", entry.ID, "err", err)
			continue
		}
		values[entry.ID] = resolved
		registry.Align(values)
	}
	// A stored value the request did not replace must still be usable
	// here: this process may be configured differently from the one that
	// stored it.
	for id, value := range stored {
		if values[id] != value {
			continue
		}
		option := registry.Option(id)
		if option == nil {
			return nil, nil, invalid("stored config option %q is not supported here", id)
		}
		if _, err := option.Check(value, values); err != nil {
			return nil, nil, invalid("the session was stored with a value that cannot be used here, set another in configOptions: %v", err)
		}
	}
	return values, perTurn, nil
}

// SetOption changes a config option at the client's request. answered says
// that the request is answered with the options, so that the client is not
// told them again.
func (s *Session) SetOption(ctx context.Context, option OptionValue, answered bool) error {
	if err := s.announce(ctx); err != nil {
		return err
	}
	return s.setOption(ctx, option, answered)
}

// setOption changes a config option of a session and tells the client what
// its request did not already tell it.
func (s *Session) setOption(ctx context.Context, option OptionValue, answered bool) error {
	registry := s.conn.host.registry()
	// Held while the updates are sent, so that two changes reach the client
	// in the order they were made.
	s.setMu.Lock()
	defer s.setMu.Unlock()
	value, err := s.checkOption(registry, option)
	if err != nil {
		return err
	}
	values, changed, err := s.set(option.ID, value, registry.Align)
	if err != nil || !changed {
		return err
	}
	if err := s.persist(ctx); err != nil {
		return err
	}
	return s.conn.client.OptionsChanged(ctx, s.id, OptionsChange{
		Settings: Settings{Registry: registry, Values: values}, Mode: option.ID == ModeOption, Answered: answered,
	})
}

// checkOption returns the value an option change sets, or reports one the
// registry does not accept for the session's values.
func (s *Session) checkOption(registry *Registry, change OptionValue) (Value, error) {
	option := registry.Option(change.ID)
	switch {
	case option == nil, option.Boolean && !s.conn.client.BooleanOptions():
		return Value{}, invalid("unknown config option %q", change.ID)
	case option.Boolean != change.Boolean:
		return Value{}, invalid("config option %q is not of that type", change.ID)
	}
	value, err := option.Check(change.Value, s.options())
	if err != nil {
		return Value{}, invalid("%v", err)
	}
	return value, nil
}

// set stores a config option value, then lets align bring the options
// whose choices follow it into line. It returns a copy of all values and
// whether any changed. The caller holds setMu.
func (s *Session) set(id string, value Value, align func(map[string]Value)) (map[string]Value, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.turns.isClosed() {
		return nil, false, unknownSession(s.id)
	}
	before := maps.Clone(s.values)
	s.values[id] = value
	align(s.values)
	s.modeSince(before)
	return maps.Clone(s.values), !maps.Equal(before, s.values), nil
}

// modeSince reports whether the mode is another than in before. "Allow
// always" was given in the mode it was asked in, so it ends with it. The
// caller holds mu.
func (s *Session) modeSince(before map[string]Value) bool {
	if before[ModeOption] == s.values[ModeOption] {
		return false
	}
	clear(s.allowed)
	return true
}

// reloaded brings the session's config values in line with registry, a
// reloaded configuration's, and sends its client the options and commands.
// A value the registry no longer accepts takes its option's default, and
// one whose option is gone is dropped.
func (s *Session) reloaded(ctx context.Context, registry *Registry) error {
	s.setMu.Lock()
	defer s.setMu.Unlock()
	s.mu.Lock()
	if s.turns.isClosed() {
		s.mu.Unlock()
		return nil
	}
	before := s.values
	s.values = registry.carry(before)
	mode := s.modeSince(before)
	values := maps.Clone(s.values)
	announced := s.announced
	s.mu.Unlock()
	if !maps.Equal(before, values) {
		if err := s.persist(ctx); err != nil {
			return err
		}
	}
	if err := s.conn.client.OptionsChanged(ctx, s.id, OptionsChange{Settings: Settings{Registry: registry, Values: values}, Mode: mode}); err != nil {
		return err
	}
	if !announced {
		return nil
	}
	return s.conn.client.Commands(ctx, s.id, registry.Commands())
}

// carry returns the values of a session that had old ones under another
// registry.
func (r *Registry) carry(old map[string]Value) map[string]Value {
	values := r.Defaults()
	for id, value := range old {
		option := r.Option(id)
		if option == nil {
			continue
		}
		if option.Depends != nil {
			// Align settles it once the values it follows are known.
			values[id] = value
			continue
		}
		if kept, err := option.Check(value, values); err == nil {
			values[id] = kept
		}
	}
	r.Align(values)
	return values
}
