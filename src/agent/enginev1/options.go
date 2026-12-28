package enginev1

import (
	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
)

// available returns the commands as the client is told about them.
func available(r *engine.Registry) []acp.AvailableCommand {
	all := r.Commands()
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
func configOptions(r *engine.Registry, values map[string]engine.Value, booleans bool) []acp.SessionConfigOption {
	// Not nil: the set_config_option response requires the member.
	out := []acp.SessionConfigOption{}
	for _, o := range r.Listed(booleans, values) {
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
