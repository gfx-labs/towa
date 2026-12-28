package enginev1

import (
	"context"

	acp "github.com/gfx-labs/go-acp"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// SetSessionConfigOption changes one config option and answers with all of
// them.
func (a *Agent) SetSessionConfigOption(ctx context.Context, p acp.SetSessionConfigOptionRequest) (acp.SetSessionConfigOptionResponse, error) {
	var id acp.SessionId
	var option engine.OptionValue
	switch {
	case p.Boolean != nil:
		id, option = p.Boolean.SessionId, engine.OptionValue{ID: string(p.Boolean.ConfigId), Value: engine.Value{On: p.Boolean.Value}, Boolean: true}
	case p.ValueId != nil:
		id, option = p.ValueId.SessionId, engine.OptionValue{ID: string(p.ValueId.ConfigId), Value: engine.Value{ID: string(p.ValueId.Value)}}
	default:
		return acp.SetSessionConfigOptionResponse{}, invalid("the request has no value")
	}
	s, err := a.session(id)
	if err != nil {
		return acp.SetSessionConfigOptionResponse{}, err
	}
	if err := s.SetOption(ctx, option, true); err != nil {
		return acp.SetSessionConfigOptionResponse{}, wireError(err)
	}
	return acp.SetSessionConfigOptionResponse{ConfigOptions: a.configOptions(s.Settings())}, nil
}

// SetSessionMode switches the session's mode, which is the mode config
// option under its older name.
func (a *Agent) SetSessionMode(ctx context.Context, p acp.SetSessionModeRequest) (acp.SetSessionModeResponse, error) {
	s, err := a.session(p.SessionId)
	if err != nil {
		return acp.SetSessionModeResponse{}, err
	}
	option := engine.OptionValue{ID: engine.ModeOption, Value: engine.Value{ID: string(p.ModeId)}}
	return acp.SetSessionModeResponse{}, wireError(s.SetOption(ctx, option, false))
}

// SessionOptions answers with the modes and config options a new
// session would start with. It creates nothing.
func (a *Agent) SessionOptions(ctx context.Context, p acp.SessionOptionsRequest) (acp.SessionOptionsResponse, error) {
	if err := a.ready(); err != nil {
		return acp.SessionOptionsResponse{}, err
	}
	var stored *event.SessionID
	if p.SessionId != nil {
		stored = new(event.SessionID(*p.SessionId))
	}
	settings, err := a.conn.Options(ctx, p.Cwd, p.AdditionalDirectories, stored)
	if err != nil {
		return acp.SessionOptionsResponse{}, wireError(err)
	}
	return acp.SessionOptionsResponse{Modes: modeState(settings), ConfigOptions: a.configOptions(settings)}, nil
}

// modeState lists the choices of the mode option as session modes.
func modeState(settings engine.Settings) *acp.SessionModeState {
	state := &acp.SessionModeState{CurrentModeId: currentMode(settings)}
	for _, c := range settings.Registry.Option(engine.ModeOption).Choices {
		state.AvailableModes = append(state.AvailableModes, acp.SessionMode{
			Id: acp.SessionModeId(c.Value), Name: c.Name, Description: optional(c.Description),
		})
	}
	return state
}

func currentMode(settings engine.Settings) acp.SessionModeId {
	return acp.SessionModeId(settings.Values[engine.ModeOption].ID)
}

// available returns the commands as the client is told about them.
func available(all []engine.Command) []acp.AvailableCommand {
	commands := make([]acp.AvailableCommand, len(all))
	for i, c := range all {
		commands[i] = acp.AvailableCommand{Name: c.Name, Description: c.Description}
		if c.InputHint != "" {
			commands[i].Input = &acp.AvailableCommandInput{Unstructured: &acp.UnstructuredCommandInput{Hint: c.InputHint}}
		}
	}
	return commands
}

// configOptions returns the options with a session's values. Boolean
// options are left out for a client that did not advertise them.
func (a *Agent) configOptions(settings engine.Settings) []acp.SessionConfigOption {
	values := settings.Values
	// Not nil: the set_config_option response requires the member.
	out := []acp.SessionConfigOption{}
	for _, o := range settings.Registry.Listed(a.Gate().BooleanOptions(), values) {
		if o.Boolean {
			out = append(out, acp.SessionConfigOption{Boolean: &acp.SessionConfigOptionBoolean{
				Id: acp.SessionConfigId(o.ID), Name: o.Name, Description: optional(o.Description), Category: category(o.Category),
				CurrentValue: values[o.ID].On, Type: "boolean",
			}})
			continue
		}
		choices := make(acp.SessionConfigSelectOptionsUngrouped, len(o.Choices))
		for i, c := range o.Choices {
			choices[i] = acp.SessionConfigSelectOption{Value: acp.SessionConfigValueId(c.Value), Name: c.Name, Description: optional(c.Description)}
		}
		out = append(out, acp.SessionConfigOption{Select: &acp.SessionConfigOptionSelect{
			Id: acp.SessionConfigId(o.ID), Name: o.Name, Description: optional(o.Description), Category: category(o.Category),
			CurrentValue: acp.SessionConfigValueId(values[o.ID].ID), Options: acp.SessionConfigSelectOptions{Ungrouped: &choices}, Type: "select",
		}})
	}
	return out
}

func optional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func category(c engine.Category) *acp.SessionConfigOptionCategory {
	if c == "" {
		return nil
	}
	return new(acp.SessionConfigOptionCategory(c))
}
