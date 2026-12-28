package harness

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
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
func TakeFork(meta map[string]jsontext.Value, defaults config.Fork) (Fork, map[string]jsontext.Value, error) {
	out := Fork{Fork: defaults}
	towa, _, err := Values(meta)
	raw, ok := towa[forkKey]
	if err != nil || !ok {
		// The session override parser reports a bad envelope.
		return out, meta, nil //nolint:nilerr // See above.
	}
	at := "_meta." + Key + "." + forkKey
	fork, err := object(raw)
	if err != nil {
		return Fork{}, nil, fmt.Errorf("%s %w", at, err)
	}
	for key, value := range fork {
		switch key {
		case "prompt":
			if value.Kind() != '"' || json.Unmarshal(value, &out.Prompt) != nil {
				return Fork{}, nil, fmt.Errorf("%s.prompt is not a string", at)
			}
		case "readOnly":
			if k := value.Kind(); k != 't' && k != 'f' {
				return Fork{}, nil, fmt.Errorf("%s.readOnly is not a boolean", at)
			}
			out.ReadOnly = value.Kind() == 't'
		case "dropTurns":
			var n float64
			if value.Kind() != '0' || json.Unmarshal(value, &n) != nil || n < 1 || n != math.Trunc(n) || n > math.MaxInt {
				return Fork{}, nil, fmt.Errorf("%s.dropTurns is not a positive whole number", at)
			}
			out.DropTurns = int(n)
		default:
			return Fork{}, nil, fmt.Errorf("%s.%s is not a fork setting", at, key)
		}
	}
	delete(towa, forkKey)
	rest, err := json.Marshal(towa)
	if err != nil {
		return Fork{}, nil, err
	}
	meta = maps.Clone(meta)
	meta[Key] = rest
	return out, meta, nil
}
