// Package router sends a model request down a chain of provider entries:
// it retries an entry with backoff, moves to the next entry when the error
// says another account can help, and reports each move.
package router

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gfx-labs/towa/src/auth"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/provider"
)

// Entry is one step of a model's chain.
type Entry struct {
	// Provider is the client for the entry's endpoint.
	Provider provider.Provider
	// ProviderID names the provider in the configuration.
	ProviderID string
	// Account is the id of the account the request is sent with.
	Account string
	// Model is the provider's own name for the model.
	Model string
	// Effort is the reasoning effort sent with a request to this entry.
	// Empty sends none.
	Effort string
	// Preparation is the selected model's request metadata. Nil leaves the request as the caller built it.
	Preparation *Preparation
}

// Preparation is supplied by model wiring for each actual chain entry.
// A non-nil value must have positive context and output allowances.
type Preparation struct {
	ContextWindow   int64
	MaxOutputTokens int64
	Interruption    string
	System          []provider.SystemBlock
	// HostedSearch, when it holds a native definition, is the entry's
	// provider-run web search. It is sent in place of the tool named
	// LocalSearch, and only when the session has that tool, so a session
	// without search does not get one this way.
	HostedSearch provider.Tool
	LocalSearch  string
	// HostedImage, when it holds a native definition, is the entry's
	// provider-run image generation. It is added to the request's tools.
	HostedImage provider.Tool
}

// String returns the entry as a chain names it: provider:account/model.
func (e Entry) String() string {
	return fmt.Sprintf("%s:%s/%s", e.ProviderID, e.Account, e.Model)
}

// MoveKind says what the router did after a failed request.
type MoveKind string

// Kinds of move.
const (
	// MoveRetry: the request is sent to the same entry again after Wait.
	MoveRetry MoveKind = "retry"
	// MoveFallback: the request is sent to the next entry.
	MoveFallback MoveKind = "fallback"
	// MoveRefresh: the credential was refused and a new one was obtained.
	// The request is sent to the same entry with it.
	MoveRefresh MoveKind = "refresh"
)

// Move is one step the router took after a failed request.
type Move struct {
	Kind MoveKind
	// From is the entry that failed, and To the entry the request goes to
	// next. They are the same for a retry and a refresh.
	From, To Entry
	// Wait is how long the router waits before sending.
	Wait time.Duration
	// Err is the failure that caused the move.
	Err *provider.Error
}

type (
	reportKey  struct{}
	prepareKey struct{}
)

// WithPrepare installs the request preparation owned by the turn. It runs
// once for each selected chain entry, before any request is sent there, so
// provider-specific context can be made portable before a fallback. A retry
// on the same entry reuses the prepared request. Its callback context masks
// this hook, so a summary model's router does not recursively prepare itself.
func WithPrepare(ctx context.Context, prepare func(context.Context, Entry, provider.Request) (provider.Request, error)) context.Context {
	return context.WithValue(ctx, prepareKey{}, prepare)
}

// WithReport returns a context whose requests report their moves to report.
// It is called on the goroutine that ranges over the stream, before the
// wait.
func WithReport(ctx context.Context, report func(Move)) context.Context {
	return context.WithValue(ctx, reportKey{}, report)
}

// Failed says which entry a request's error came from. It is in the chain
// of the *provider.Error the router returns, so errors.As finds it.
type Failed struct {
	Entry Entry
	// Err is the entry's own underlying error, when there was one.
	Err error
}

func (f *Failed) Error() string {
	if f.Err == nil {
		return "at " + f.Entry.String()
	}
	return fmt.Sprintf("at %s: %v", f.Entry, f.Err)
}

func (f *Failed) Unwrap() error { return f.Err }

// Stay remembers, for each chain, the entry a request moved to after a rate
// limit and that then answered. A router given it starts there and goes
// round the chain from it, so later requests stay off the limited account
// until the one they stay on fails too. The zero value is ready, and
// routers on any goroutine may share one.
type Stay struct {
	mu    sync.Mutex
	start map[string]int
}

func (s *Stay) get(key string) int {
	if s == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.start[key]
}

func (s *Stay) set(key string, start int) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.start == nil {
		s.start = map[string]int{}
	}
	s.start[key] = start
}

// Options configures a Router. Every field but Stay is required.
type Options struct {
	// Chain is tried in order. It has at least one entry.
	Chain []Entry
	Auth  auth.Source
	Retry config.Retry
	// Rand returns a number in [0, 1) for the jitter of one wait.
	Rand func() float64
	// Stay, when set, is where the router keeps the entry it moved to after
	// a rate limit. Without it every request starts at the first entry.
	Stay *Stay
}

// Router is a provider.Provider over a chain of entries.
type Router struct {
	chain  []Entry
	source auth.Source
	retry  config.Retry
	rand   func() float64
	stay   *Stay
	// key names the chain in stay.
	key string
}

var _ provider.Provider = (*Router)(nil)

// New returns a router over the chain.
func New(o Options) (*Router, error) {
	if len(o.Chain) == 0 {
		return nil, errors.New("router: the chain has no entries")
	}
	for i, e := range o.Chain {
		if e.Provider == nil || e.Account == "" || e.Model == "" {
			return nil, fmt.Errorf("router: chain entry %d (%s) needs a provider, an account and a model", i, e)
		}
		if e.Preparation != nil && (e.Preparation.ContextWindow <= 0 || e.Preparation.MaxOutputTokens <= 0) {
			return nil, fmt.Errorf("router: chain entry %d (%s) needs positive context and output allowances", i, e)
		}
	}
	if o.Auth == nil || o.Rand == nil {
		return nil, errors.New("router: Auth and Rand are required")
	}
	if err := o.Retry.Validate(); err != nil {
		return nil, fmt.Errorf("router: %w", err)
	}
	names := make([]string, len(o.Chain))
	for i, e := range o.Chain {
		names[i] = e.String()
	}
	return &Router{chain: o.Chain, source: o.Auth, retry: o.Retry, rand: o.Rand, stay: o.Stay, key: strings.Join(names, "\n")}, nil
}

// Stream sends req to the first entry of the chain, with that entry's model
// and credential in place of the request's, and moves down the chain as
// Decide says. With a Stay it starts at the entry kept there instead, and
// goes round to the entries before it.
//
// A request is sent again only while its response has yielded nothing. Once
// an event has reached the caller the client may have been shown it, so a
// failure after that is returned as it is, and the caller decides whether
// to send the request again.
func (r *Router) Stream(ctx context.Context, req provider.Request) iter.Seq2[provider.Event, error] {
	return func(yield func(provider.Event, error) bool) {
		report, _ := ctx.Value(reportKey{}).(func(Move))
		if report == nil {
			report = func(Move) {}
		}
		first := r.stay.get(r.key)
		chain := slices.Concat(r.chain[first:], r.chain[:first])
		// limited says a move on this request was for a rate limit.
		limited := false
		for i := 0; i < len(chain); i++ {
			entry := chain[i]
			cred, err := r.source.Credential(ctx, entry.Account)
			if err != nil {
				// No credential is the same to the caller as a refused one,
				// except a key the configuration does not supply: no login
				// fixes that, so it is not an auth failure.
				failure := &provider.Error{Class: provider.Fallback, Reason: provider.ReasonAuth, Err: err}
				if errors.Is(err, auth.ErrNoKey) {
					failure.Reason, failure.Message = provider.ReasonRequest, err.Error()
				}
				if i < len(chain)-1 && ctx.Err() == nil {
					report(Move{Kind: MoveFallback, From: entry, To: chain[i+1], Err: failure})
					continue
				}
				yield(provider.Event{}, at(entry, failure))
				return
			}
			if prepare, ok := ctx.Value(prepareKey{}).(func(context.Context, Entry, provider.Request) (provider.Request, error)); ok {
				req.Model, req.Effort, req.Credential = entry.Model, entry.Effort, cred
				prepared, err := prepare(context.WithValue(ctx, prepareKey{}, struct{}{}), entry, req)
				if err != nil {
					failure := &provider.Error{Class: provider.Fail, Reason: provider.ReasonRequest, Err: err}
					if perr, ok := errors.AsType[*provider.Error](err); ok {
						failureCopy := *perr
						failureCopy.Err = err
						failure = &failureCopy
					}
					yield(provider.Event{}, at(entry, failure))
					return
				}
				req = prepared
			}
			// A summary router has no prepare hook and keeps its own prompt,
			// but the actual endpoint's output allowance still applies.
			if selected := entry.Preparation; selected != nil && (req.MaxOutputTokens == 0 || req.MaxOutputTokens > selected.MaxOutputTokens) {
				req.MaxOutputTokens = selected.MaxOutputTokens
			}
			refreshed := false
			// An entry reached after a rate limit is kept once it answers.
			keep := yield
			if limited {
				at := (first + i) % len(chain)
				keep = func(event provider.Event, err error) bool {
					if err == nil && limited {
						limited = false
						r.stay.set(r.key, at)
					}
					return yield(event, err)
				}
			}
			for retries := 0; ; {
				req.Model, req.Effort, req.Credential = entry.Model, entry.Effort, cred
				failure, stop := r.attempt(ctx, entry, req, keep)
				if stop {
					return
				}
				if failure.Reason == provider.ReasonAuth && !refreshed {
					// One refresh per entry: a second refusal is the
					// account's, not the token's age.
					refreshed = true
					if fresh, err := r.source.Refresh(ctx, cred); err == nil {
						cred = fresh
						report(Move{Kind: MoveRefresh, From: entry, To: entry, Err: failure})
						continue
					}
				}
				decision := Decide(r.retry, failure, Attempt{
					Retries: retries, Entry: i, Entries: len(chain), Now: time.Now(), Rand: r.rand(),
				})
				if decision.Action == Again {
					report(Move{Kind: MoveRetry, From: entry, To: entry, Wait: decision.Wait, Err: failure})
					if err := sleep(ctx, decision.Wait); err != nil {
						yield(provider.Event{}, at(entry, &provider.Error{Class: provider.Fail, Reason: provider.ReasonNetwork, Err: err}))
						return
					}
					retries++
					continue
				}
				if decision.Action == Next {
					limited = limited || failure.Reason == provider.ReasonRateLimit
					report(Move{Kind: MoveFallback, From: entry, To: chain[i+1], Err: failure})
					break
				}
				yield(provider.Event{}, at(entry, failure))
				return
			}
		}
	}
}

// attempt sends one request to one entry. It returns the failure when the
// request can still be sent again, and stop when the stream is over: it
// ended, the caller stopped ranging, or it failed after yielding.
func (r *Router) attempt(ctx context.Context, entry Entry, req provider.Request, yield func(provider.Event, error) bool) (failure *provider.Error, stop bool) {
	yielded := false
	for event, err := range entry.Provider.Stream(ctx, req) {
		if err != nil {
			perr, ok := errors.AsType[*provider.Error](err)
			if !ok {
				// The contract says every error is a *provider.Error. One
				// that is not cannot be classified, so it ends the turn.
				perr = &provider.Error{Class: provider.Fail, Reason: provider.ReasonRequest, Err: err}
			}
			if yielded || ctx.Err() != nil {
				yield(provider.Event{}, at(entry, perr))
				return nil, true
			}
			return perr, false
		}
		if event.Usage != nil && event.Usage.Account == "" {
			// A provider holds no account, so it cannot name it.
			usage := *event.Usage
			usage.Account = entry.Account
			event.Usage = &usage
		}
		yielded = true
		if !yield(event, nil) {
			return nil, true
		}
	}
	if !yielded {
		yield(provider.Event{}, at(entry, &provider.Error{
			Class: provider.Fail, Reason: provider.ReasonNetwork, Message: "the response ended without an event",
		}))
	}
	return nil, true
}

// at returns e with the entry it came from in its chain.
func at(entry Entry, e *provider.Error) *provider.Error {
	out := *e
	out.Err = &Failed{Entry: entry, Err: e.Err}
	return &out
}

// sleep waits for d or until ctx ends.
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}
