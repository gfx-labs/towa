package harness

import (
	"fmt"
	"maps"

	"github.com/gfx-labs/towa/src/config"
)

const forkKey = "fork"

// ForkCapabilities advertises which fork settings a client can override.
type ForkCapabilities struct {
	Prompt   bool `json:"prompt"`
	ReadOnly bool `json:"readOnly"`
}

// TakeFork applies fork-only overrides to defaults and removes them from the
// metadata passed to the ordinary session override registry.
func TakeFork(meta map[string]any, defaults config.Fork) (config.Fork, map[string]any, error) {
	towa, ok := meta[Key].(map[string]any)
	if !ok {
		// The session override parser validates the envelope.
		return defaults, meta, nil
	}
	raw, ok := towa[forkKey]
	if !ok {
		return defaults, meta, nil
	}
	at := "_meta." + Key + "." + forkKey
	fork, ok := raw.(map[string]any)
	if !ok {
		return config.Fork{}, nil, fmt.Errorf("%s is not an object", at)
	}
	for key, value := range fork {
		switch key {
		case "prompt":
			defaults.Prompt, ok = value.(string)
			if !ok {
				return config.Fork{}, nil, fmt.Errorf("%s.prompt is not a string", at)
			}
		case "readOnly":
			defaults.ReadOnly, ok = value.(bool)
			if !ok {
				return config.Fork{}, nil, fmt.Errorf("%s.readOnly is not a boolean", at)
			}
		default:
			return config.Fork{}, nil, fmt.Errorf("%s.%s is not a fork setting", at, key)
		}
	}
	meta, towa = maps.Clone(meta), maps.Clone(towa)
	delete(towa, forkKey)
	meta[Key] = towa
	return defaults, meta, nil
}
