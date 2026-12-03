package config

// Fork sets the defaults for newly forked sessions.
type Fork struct {
	Prompt   string `name:"prompt" json:"prompt" default:"This is a forked copy of a session. Answer the user's message without continuing the original task. You may read and inspect what you need to answer. The original session continues on its own." help:"System instructions added to a fork. Empty disables them."`
	ReadOnly bool   `name:"read_only" json:"readOnly" default:"false" help:"In a fork, deny tool calls that are not read-only."`
}
