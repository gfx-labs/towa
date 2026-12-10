package harness

import (
	"fmt"
	"maps"
	"math"

	"github.com/gfx-labs/towa/src/config"
)

const forkKey = "fork"

// ForkCapabilities advertises which fork settings a client can override.
type ForkCapabilities struct {
	Prompt   bool `json:"prompt"`
	ReadOnly bool `json:"readOnly"`
	// DropTurns says a fork can leave out the source's last turns.
	DropTurns bool `json:"dropTurns"`
}

// Fork is what a fork request asks for.
type Fork struct {
	config.Fork
	// DropTurns is how many of the source's last turns the fork leaves
	// out. Zero copies the whole history.
	DropTurns int
}

// TakeFork applies fork-only overrides to defaults and removes them from the
// metadata passed to the ordinary session override registry.
func TakeFork(meta map[string]any, defaults config.Fork) (Fork, map[string]any, error) {
	out := Fork{Fork: defaults}
	towa, ok := meta[Key].(map[string]any)
	if !ok {
		// The session override parser validates the envelope.
		return out, meta, nil
	}
	raw, ok := towa[forkKey]
	if !ok {
		return out, meta, nil
	}
	at := "_meta." + Key + "." + forkKey
	fork, ok := raw.(map[string]any)
	if !ok {
		return Fork{}, nil, fmt.Errorf("%s is not an object", at)
	}
	for key, value := range fork {
		switch key {
		case "prompt":
			out.Prompt, ok = value.(string)
			if !ok {
				return Fork{}, nil, fmt.Errorf("%s.prompt is not a string", at)
			}
		case "readOnly":
			out.ReadOnly, ok = value.(bool)
			if !ok {
				return Fork{}, nil, fmt.Errorf("%s.readOnly is not a boolean", at)
			}
		case "dropTurns":
			n, ok := value.(float64)
			if !ok || n < 1 || n != math.Trunc(n) || n > math.MaxInt {
				return Fork{}, nil, fmt.Errorf("%s.dropTurns is not a positive whole number", at)
			}
			out.DropTurns = int(n)
		default:
			return Fork{}, nil, fmt.Errorf("%s.%s is not a fork setting", at, key)
		}
	}
	meta, towa = maps.Clone(meta), maps.Clone(towa)
	delete(towa, forkKey)
	meta[Key] = towa
	return out, meta, nil
}
