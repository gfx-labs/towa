package engine

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// ModeOption is the id of the config option that holds the session's mode.
const ModeOption = "mode"

// The values of ModeOption, which are also the ids of the session modes.
const (
	ModeAuto = config.SessionModeAuto
	ModeAsk  = config.SessionModeAsk
)

// Value is the value of a config option: ID for a select option, On for a
// boolean one.
type Value struct {
	ID string
	On bool
}

// Choice is one value a select option can take.
type Choice struct {
	Value       string
	Name        string
	Description string
}

// ConfigOption is a per-session setting a client reads and changes.
type ConfigOption struct {
	ID          string
	Name        string
	Description string
	// Category tells a client what kind of option this is. It may be empty.
	Category Category
	// Boolean makes this an on/off option. It is listed and settable only
	// for a client that advertised boolean options, and keeps its default
	// for any other client.
	Boolean bool
	// Choices are the values of a select option, in display order.
	Choices []Choice
	// Default is the value a new session starts with.
	Default Value
	// Resolve turns a value a client may write in place of a choice, such
	// as a short name, into the choice. It may be nil. Its error refuses
	// the value.
	Resolve func(Value) (Value, error)
	// Depends gives the choices and the default of a select option whose
	// choices follow the session's other values, in place of Choices and
	// Default. An option with no choices for the values is not listed and
	// takes no value.
	Depends func(values map[string]Value) ([]Choice, Value)
	// Validate refuses a value that is one of the choices and still cannot
	// be used. It may be nil.
	Validate func(value Value) error
	// Apply writes the session's value into each turn before it runs. It is
	// nil for an option the session package acts on itself.
	Apply func(turn *loop.Turn, value Value)
}

// choices returns the option's choices and default for a session's values.
func (o *ConfigOption) choices(values map[string]Value) ([]Choice, Value) {
	if o.Depends != nil {
		return o.Depends(values)
	}
	return o.Choices, o.Default
}

// Check returns the choice v stands for, or reports a value the option
// cannot take in a session with values.
func (o *ConfigOption) Check(v Value, values map[string]Value) (Value, error) {
	if o.Boolean {
		if v.ID != "" {
			return Value{}, fmt.Errorf("config option %q is a boolean and has no value %q", o.ID, v.ID)
		}
		return v, nil
	}
	if o.Resolve != nil {
		resolved, err := o.Resolve(v)
		if err != nil {
			return Value{}, fmt.Errorf("config option %q: %w", o.ID, err)
		}
		v = resolved
	}
	choices, _ := o.choices(values)
	if !slices.ContainsFunc(choices, func(c Choice) bool { return c.Value == v.ID }) {
		return Value{}, fmt.Errorf("config option %q has no value %q", o.ID, v.ID)
	}
	if o.Validate != nil {
		if err := o.Validate(v); err != nil {
			return Value{}, err
		}
	}
	return v, nil
}

// Category is a kind of option, for a client that has a place of its own for
// some.
type Category string

// Categories of an option.
const (
	CategoryMode    Category = "mode"
	CategoryModel   Category = "model"
	CategoryThought Category = "thought_level"
)

// Command is a slash command the client is told about.
type Command struct {
	// Name is the command without its slash.
	Name        string
	Description string
	// InputHint describes the text after the name. Empty means the command
	// takes none.
	InputHint string
	// Run answers a prompt that starts with the command, in place of the
	// turn. When it is nil the prompt goes to the turn, which handles the
	// command itself.
	Run func(ctx context.Context, call CommandCall) (loop.Result, error)
}

// CommandCall is one use of a command.
type CommandCall struct {
	// Turn is the turn the prompt would have run as.
	Turn loop.Turn
	// Args is the text after the command's name, without surrounding space.
	Args string
	// Option returns the session's value of a config option.
	Option func(id string) (Value, bool)
	// SetOption changes a config option of the session and tells the client.
	SetOption func(ctx context.Context, id string, value Value) error
}

// Override is one key a client may set under _meta.towa on
// session/new. A key that no Override names is rejected.
type Override struct {
	Key string
	// Parse checks the key's JSON value and says what it changes.
	Parse func(value jsontext.Value) (OverrideEffect, error)
}

// OverrideEffect is what one override changes in the new session.
type OverrideEffect struct {
	// Set gives config options their starting value.
	Set map[string]Value
	// Turn changes each turn of the session before it runs.
	Turn func(turn *loop.Turn)
}

// Registry holds what packages add to sessions: config options, slash
// commands and _meta.towa override keys. Fill it before NewRegistry
// copies it.
type Registry struct {
	options   []ConfigOption
	commands  []Command
	overrides []Override
}

// NewRegistry is a copy of base, which may be nil, with what every session
// has: the mode option starting in the configured mode, its override and
// command, and the context overrides when
// the turn takes them.
func NewRegistry(base *Registry, cfg config.Session, contextOverrides bool) (*Registry, error) {
	registry := &Registry{}
	if base != nil {
		registry = base.clone()
	}
	if err := errors.Join(
		registry.AddConfigOption(modeOption(cfg.Mode)),
		registry.AddOverride(modeOverride()),
		registry.AddCommand(modeCommand()),
	); err != nil {
		return nil, err
	}
	if contextOverrides {
		if err := errors.Join(
			registry.AddOverride(pathsOverride("context_files", func(turn *loop.Turn, paths []string) { turn.ContextFiles = paths })),
			registry.AddOverride(pathsOverride("skills_dirs", func(turn *loop.Turn, paths []string) { turn.SkillsDirs = paths })),
		); err != nil {
			return nil, err
		}
	}
	return registry, nil
}

// AddConfigOption adds a config option. Options are listed to the client in
// the order they were added.
func (r *Registry) AddConfigOption(o ConfigOption) error {
	switch {
	case o.ID == "":
		return fmt.Errorf("engine: config option has no id")
	case o.Name == "":
		return fmt.Errorf("engine: config option %q has no name", o.ID)
	case r.Option(o.ID) != nil:
		return fmt.Errorf("engine: config option %q is registered twice", o.ID)
	case o.Boolean && (len(o.Choices) > 0 || o.Depends != nil):
		return fmt.Errorf("engine: config option %q is a boolean with choices", o.ID)
	case o.Depends != nil && (len(o.Choices) > 0 || o.Default != Value{}):
		return fmt.Errorf("engine: config option %q has both Depends and fixed choices", o.ID)
	case o.Depends != nil:
		r.options = append(r.options, o)
		return nil
	case !o.Boolean && len(o.Choices) == 0:
		return fmt.Errorf("engine: config option %q has no choices", o.ID)
	}
	if _, err := o.Check(o.Default, nil); err != nil {
		return fmt.Errorf("engine: default of %w", err)
	}
	r.options = append(r.options, o)
	return nil
}

// AddCommand adds a slash command.
func (r *Registry) AddCommand(c Command) error {
	switch {
	case c.Name == "" || strings.HasPrefix(c.Name, "/") || strings.ContainsFunc(c.Name, isSpace):
		return fmt.Errorf("engine: command name %q is empty, starts with a slash or has a space", c.Name)
	case c.Description == "":
		return fmt.Errorf("engine: command %q has no description", c.Name)
	case slices.ContainsFunc(r.commands, func(have Command) bool { return have.Name == c.Name }):
		return fmt.Errorf("engine: command %q is registered twice", c.Name)
	}
	r.commands = append(r.commands, c)
	return nil
}

// AddOverride allows a key under _meta.towa on session/new.
func (r *Registry) AddOverride(o Override) error {
	switch {
	case o.Key == "":
		return fmt.Errorf("engine: override has no key")
	case o.Parse == nil:
		return fmt.Errorf("engine: override %q has no Parse", o.Key)
	case slices.ContainsFunc(r.overrides, func(have Override) bool { return have.Key == o.Key }):
		return fmt.Errorf("engine: override %q is registered twice", o.Key)
	}
	r.overrides = append(r.overrides, o)
	return nil
}

func (r *Registry) clone() *Registry {
	return &Registry{
		options:   slices.Clone(r.options),
		commands:  slices.Clone(r.commands),
		overrides: slices.Clone(r.overrides),
	}
}

// Option returns the option with the id, or nil.
func (r *Registry) Option(id string) *ConfigOption {
	for i := range r.options {
		if r.options[i].ID == id {
			return &r.options[i]
		}
	}
	return nil
}

// Defaults returns the values a new session starts with.
func (r *Registry) Defaults() map[string]Value {
	values := make(map[string]Value, len(r.options))
	for _, o := range r.options {
		if o.Depends == nil {
			values[o.ID] = o.Default
		}
	}
	r.Align(values)
	return values
}

// Align gives each option with Depends a value its choices hold: the one it
// has when it is still a choice, or else its default. One with no choices
// is left without a value.
func (r *Registry) Align(values map[string]Value) {
	for _, o := range r.options {
		if o.Depends == nil {
			continue
		}
		choices, start := o.Depends(values)
		current, ok := values[o.ID]
		switch {
		case len(choices) == 0:
			delete(values, o.ID)
		case !ok || !slices.ContainsFunc(choices, func(c Choice) bool { return c.Value == current.ID }):
			values[o.ID] = start
		}
	}
}

// ApplyMeta applies the overrides in a request's _meta to values and returns
// the changes they make to each turn. Other keys of _meta belong to other
// parties and are left alone.
func (r *Registry) ApplyMeta(meta map[string]any, values map[string]Value) ([]func(*loop.Turn), error) {
	raw, ok := meta[harness.Key]
	if !ok {
		return nil, nil
	}
	sent, ok := raw.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("_meta.%s is not an object", harness.Key)
	}
	var perTurn []func(*loop.Turn)
	// In registration order, so that the outcome does not depend on the
	// order of a map.
	for _, o := range r.overrides {
		value, ok := sent[o.Key]
		if !ok {
			continue
		}
		at := "_meta." + harness.Key + "." + o.Key
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		effect, err := o.Parse(encoded)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", at, err)
		}
		for id, v := range effect.Set {
			option := r.Option(id)
			if option == nil {
				return nil, fmt.Errorf("%s: sets config option %q, which does not exist", at, id)
			}
			resolved, err := option.Check(v, values)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", at, err)
			}
			values[id] = resolved
		}
		if effect.Turn != nil {
			perTurn = append(perTurn, effect.Turn)
		}
	}
	for key := range sent {
		if !slices.ContainsFunc(r.overrides, func(o Override) bool { return o.Key == key }) {
			return nil, fmt.Errorf("_meta.%s.%s is not a key a session can override", harness.Key, key)
		}
	}
	return perTurn, nil
}

// Command returns the command a prompt starts with and the text after it.
func (r *Registry) Command(prompt []transcript.Part) (Command, string, bool) {
	if len(prompt) == 0 {
		return Command{}, "", false
	}
	text, ok := strings.CutPrefix(prompt[0].Text, "/")
	if !ok {
		return Command{}, "", false
	}
	name, args := text, ""
	if i := strings.IndexFunc(text, isSpace); i >= 0 {
		name, args = text[:i], strings.TrimSpace(text[i:])
	}
	for _, c := range r.commands {
		if c.Name == name {
			return c, args, true
		}
	}
	return Command{}, "", false
}

func isSpace(r rune) bool { return r == ' ' || r == '\t' || r == '\n' || r == '\r' }

// Listed returns the options a client is shown, in order, with the choices
// each has for a session's values.
func (r *Registry) Listed(booleans bool, values map[string]Value) []ListedOption {
	var shown []ListedOption
	for i := range r.options {
		o := &r.options[i]
		if o.Boolean && !booleans {
			continue
		}
		choices, _ := o.choices(values)
		if !o.Boolean && len(choices) == 0 {
			continue
		}
		shown = append(shown, ListedOption{ConfigOption: o, Choices: choices})
	}
	return shown
}

// ListedOption is an option with the choices it has for a session's values.
type ListedOption struct {
	*ConfigOption
	Choices []Choice
}

// Commands returns the commands, in the order they were added.
func (r *Registry) Commands() []Command { return slices.Clone(r.commands) }

// Overrides returns the overrides, in the order they were added.
func (r *Registry) Overrides() []Override { return slices.Clone(r.overrides) }

// modeOption is the mode config option, starting in the configured mode.
func modeOption(start string) ConfigOption {
	return ConfigOption{
		ID:          ModeOption,
		Name:        "Mode",
		Description: "Whether tool calls that write or execute need approval.",
		Category:    CategoryMode,
		Choices: []Choice{
			{Value: ModeAuto, Name: "Auto", Description: "Run every tool call without asking."},
			{Value: ModeAsk, Name: "Ask", Description: "Ask before a tool call that writes files or runs a command."},
		},
		Default: Value{ID: start},
	}
}

// modeOverride lets session/new choose the mode in _meta.towa.mode.
func modeOverride() Override {
	return Override{Key: ModeOption, Parse: func(value jsontext.Value) (OverrideEffect, error) {
		var mode string
		if err := json.Unmarshal(value, &mode); err != nil {
			return OverrideEffect{}, err
		}
		return OverrideEffect{Set: map[string]Value{ModeOption: {ID: mode}}}, nil
	}}
}

// pathsOverride lets session/new name a list of paths under key. The paths
// are carried to the turn as sent: config.Context's rules for them apply
// where the context is loaded.
func pathsOverride(key string, set func(turn *loop.Turn, paths []string)) Override {
	return Override{Key: key, Parse: func(value jsontext.Value) (OverrideEffect, error) {
		var paths []string
		if err := json.Unmarshal(value, &paths); err != nil {
			return OverrideEffect{}, err
		}
		if slices.Contains(paths, "") {
			return OverrideEffect{}, errors.New("a path is empty")
		}
		return OverrideEffect{Turn: func(turn *loop.Turn) { set(turn, paths) }}, nil
	}}
}

// modeCommand is /mode: it reports the session's mode, or changes it.
func modeCommand() Command {
	return Command{
		Name:        ModeOption,
		Description: "Show the session's mode, or switch to the named one.",
		InputHint:   ModeAuto + " or " + ModeAsk,
		Run: func(ctx context.Context, call CommandCall) (loop.Result, error) {
			if call.Args != "" {
				if err := call.SetOption(ctx, ModeOption, Value{ID: call.Args}); err != nil {
					return loop.Result{}, err
				}
			}
			mode, _ := call.Option(ModeOption)
			if err := call.Turn.Update(ctx, loop.TextChunk("Mode: "+mode.ID)); err != nil {
				return loop.Result{}, err
			}
			return loop.Result{StopReason: event.StopReasonEndTurn}, nil
		},
	}
}
