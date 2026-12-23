package loop

import (
	"context"
	"errors"
	"slices"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/prompt/compact"
	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/provider/hostedimage"
	"github.com/gfx-labs/towa/src/provider/hostedsearch"
	"github.com/gfx-labs/towa/src/provider/router"
	"github.com/gfx-labs/towa/src/transcript"
)

// turnLimitError carries a limit through a router's preparation callback.
// It is answered as a prompt result, not a provider failure.
type turnLimitError struct{ key string }

func (e *turnLimitError) Error() string { return "loop: the turn reached " + e.key }

func (tn *turn) contextItems(ctx context.Context, name, interruption string, origin transcript.Origin, hosted, hostedImage bool) ([]transcript.Item, error) {
	// The list of the turn's request before is reused: the provider is done
	// with it, and a background compaction that keeps one takes a copy.
	items, err := compact.AppendItems(tn.items, tn.entries, name, origin)
	if err != nil {
		return nil, err
	}
	// A provider's search items go back only to the request that can hold
	// them. After a fallback or a model switch they are sent as text.
	items = hostedsearch.Portable(items, name, origin, hosted)
	items = hostedimage.Portable(items, name, origin, hostedImage)
	// items is this request's own list, so it is reused.
	items, repairs, err := conversationInPlace(items, interruption)
	if err != nil {
		return nil, err
	}
	tn.items = items
	if err := tn.store(ctx, repairs); err != nil {
		return nil, err
	}
	return items, nil
}

// contextName is the provider name the request's context is built for.
func (tn *turn) contextName(entry router.Entry, req provider.Request) (string, error) {
	if entry.Provider == nil {
		return tn.model.ProviderName, nil
	}
	if namer, ok := entry.Provider.(provider.ContextNamer); ok {
		return namer.ContextName(req.Credential)
	}
	return "", nil
}

func (tn *turn) prepareRequest(ctx context.Context, entry router.Entry, req provider.Request) (provider.Request, error) {
	window, interruption := tn.model.ContextSize, tn.model.Interruption
	hosted, hostedImage := false, false
	if selected := entry.Preparation; selected != nil {
		if selected.ContextWindow <= 0 || selected.MaxOutputTokens <= 0 {
			return provider.Request{}, errors.New("loop: selected entry needs positive context and output allowances")
		}
		window, interruption = selected.ContextWindow, selected.Interruption
		req.System, req.MaxOutputTokens = selected.System, selected.MaxOutputTokens
		// From the session's tools each time: after a fallback req holds
		// what the entry before was sent.
		req.Tools, hosted = searchTools(tn.model.Tools.Specs(), *selected)
		if len(selected.HostedImage.Native) > 0 {
			req.Tools, hostedImage = append(slices.Clone(req.Tools), selected.HostedImage), true
		}
	}
	if window > 0 {
		tn.mapper.ContextSize = func(string) (int, bool) { return int(window), true }
	}
	name, err := tn.contextName(entry, req)
	if err != nil {
		return provider.Request{}, err
	}
	origin := transcript.Origin{Model: req.Model, Account: req.Credential.Account}
	items, err := tn.contextItems(ctx, name, interruption, origin, hosted, hostedImage)
	if err != nil {
		if _, unreadable := errors.AsType[*compact.UnreadableError](err); tn.compactor == nil || !unreadable {
			return provider.Request{}, err
		}
	}
	req.Items = items
	if tn.compactor != nil {
		in := compact.BeforeInput{
			Entries: tn.entries, Request: req, ProviderName: name, ContextWindow: window, Origin: origin,
		}
		tn.compactionInput = &in
		effects, err := tn.compactor.Before(ctx, in)
		if err != nil {
			return provider.Request{}, StopFor(err)
		}
		if err := tn.applyCompaction(ctx, effects); err != nil {
			return provider.Request{}, err
		}
		req.Items, err = tn.contextItems(ctx, name, interruption, origin, hosted, hostedImage)
		if err != nil {
			return provider.Request{}, err
		}
	}
	tn.spentMu.Lock()
	tn.spent.Wall = tn.l.o.Now().Sub(tn.started)
	tn.spentMu.Unlock()
	if key, over := Exceeded(tn.limits, tn.snapshot()); over {
		return provider.Request{}, &turnLimitError{key: key}
	}
	return req, nil
}

// searchTools returns the tools for an entry: the session's, with the
// entry's hosted search in place of the local search tool. It reports
// whether the hosted tool is among them.
func searchTools(specs []provider.Tool, entry router.Preparation) ([]provider.Tool, bool) {
	if len(entry.HostedSearch.Native) == 0 {
		return specs, false
	}
	out := make([]provider.Tool, 0, len(specs))
	for _, spec := range specs {
		if spec.Name != entry.LocalSearch {
			out = append(out, spec)
		}
	}
	if len(out) == len(specs) {
		return specs, false
	}
	return append(out, entry.HostedSearch), true
}

func (tn *turn) applyCompaction(ctx context.Context, effects []transcript.Item) error {
	for _, effect := range effects {
		if effect.Usage != nil {
			tn.add(*effect.Usage)
		}
	}
	if err := tn.store(ctx, effects); err != nil {
		return err
	}
	for i, effect := range effects {
		if effect.Usage != nil {
			tn.tokenUsage(ctx, *effect.Usage)
			if update, ok := tn.mapper.Usage(*effect.Usage, tn.cost.Add(*effect.Usage)); ok {
				tn.send(ctx, acp.SessionUpdate{UsageUpdate: &update})
			}
		}
		if effect.Compaction != nil {
			entry := tn.entries[len(tn.entries)-len(effects)+i]
			update := acp.SessionUpdate{CompactionUpdate: &acp.SessionCompactionUpdate{
				CompactionId: acp.CompactionId(entry.ID.String()), Status: acp.CompactionStatusCompleted,
			}}
			if effect.Compaction.Summary != "" {
				update.CompactionUpdate.Summary = acp.PatchSet([]acp.ContentBlock{textBlock(effect.Compaction.Summary)})
			}
			if tn.t.Sendable != nil && tn.t.Sendable(update) {
				tn.send(ctx, update)
			}
		}
	}
	return tn.sendFailure()
}
