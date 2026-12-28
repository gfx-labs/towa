// Package harness defines what towa adds to ACP messages under the
// "towa" key of _meta, and under the same key in the data of an error
// response. A client reads the additions in that shape.
package harness

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"time"
)

// Key is the name towa uses in _meta and in error data.
const Key = "towa"

// StopKind says why a turn stopped, from a fixed list. A client decides what
// to do from it and never from the text of an error.
type StopKind string

// Kinds of stop.
const (
	// StopRateLimit: the account is rate limited or out of quota, and every
	// entry of the model's chain was tried.
	StopRateLimit StopKind = "rate_limit"
	// StopAuth: the provider rejected the account's credential.
	StopAuth StopKind = "auth"
	// StopOverload: the provider is overloaded or unavailable.
	StopOverload StopKind = "overload"
	// StopContextFull: the conversation does not fit the model's context
	// and compaction is off or could not make room.
	StopContextFull StopKind = "context_full"
	// StopLimit: a configured limit was reached. Limit names it.
	StopLimit StopKind = "limit"
	// StopNetwork: the provider could not be reached.
	StopNetwork StopKind = "network"
	// StopRequest: the provider rejected the request as invalid.
	StopRequest StopKind = "request"
	// StopDenied: a configured prompt hook refused the prompt, so the turn
	// did not start. Message is the hook's reason.
	StopDenied StopKind = "denied"
)

// Stop is why a turn stopped short of the model ending it.
//
// A turn that ends with a stop reason carries it in the prompt response's
// _meta. A turn that fails carries it in the data of the error response.
type Stop struct {
	Kind StopKind `json:"kind"`
	// ResetAt is when the provider said the rate limit resets.
	ResetAt time.Time `json:"resetAt,omitzero"`
	// RetryAfterSeconds is how long the provider asked the caller to wait.
	RetryAfterSeconds float64 `json:"retryAfterSeconds,omitzero"`
	// Limit is the config key of the limit that was reached.
	Limit string `json:"limit,omitzero"`
	// Account and Model say which chain entry reported it.
	Account string `json:"account,omitzero"`
	Model   string `json:"model,omitzero"`
	// Message is the provider's own text, or a hook's reason, for people.
	Message string `json:"message,omitzero"`
}

// Addition is what towa puts under Key.
type Addition struct {
	Stop *Stop             `json:"stop,omitzero"`
	Fork *ForkCapabilities `json:"fork,omitzero"`
	// Model names the model that served the request in a usage update.
	Model string `json:"model,omitzero"`
	// Waiting is in a session info update: true when the model ended its
	// response and the turn stays open only for background work, false when
	// that is over. A prompt sent while it is true cancels nothing: the
	// open turn ends as the model ended it, and the work goes on.
	Waiting *bool `json:"waiting,omitzero"`
}

// Values returns the members of what is under Key in a message's _meta. It
// reports false when there is nothing under it.
func Values(meta map[string]jsontext.Value) (values map[string]jsontext.Value, ok bool, err error) {
	raw, ok := meta[Key]
	if !ok {
		return nil, false, nil
	}
	if values, err = object(raw); err != nil {
		return nil, true, fmt.Errorf("_meta.%s %w", Key, err)
	}
	return values, true, nil
}

func object(raw jsontext.Value) (map[string]jsontext.Value, error) {
	var out map[string]jsontext.Value
	if raw.Kind() != '{' {
		return nil, errors.New("is not an object")
	}
	return out, json.Unmarshal(raw, &out)
}

// FromMeta reads the addition in a message's _meta. It reports false when
// there is none.
func FromMeta(meta map[string]jsontext.Value) (Addition, bool, error) {
	raw, ok := meta[Key]
	if !ok {
		return Addition{}, false, nil
	}
	var a Addition
	if err := json.Unmarshal(raw, &a); err != nil {
		return Addition{}, false, fmt.Errorf("harness: %w", err)
	}
	return a, true, nil
}

// FromError reads the addition in the data of an error response. It reports
// false when there is none.
func FromError(data jsontext.Value) (Addition, bool, error) {
	members, err := object(data)
	if err != nil {
		return Addition{}, false, nil //nolint:nilerr // Data of another shape is not towa's.
	}
	return FromMeta(members)
}
