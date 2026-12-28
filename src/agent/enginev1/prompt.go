package enginev1

import (
	"context"
	"errors"

	acp "github.com/gfx-labs/go-acp"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
)

// checkPrompt reports a content block of a type that is not advertised.
func (a *Agent) checkPrompt(prompt []acp.ContentBlock) error {
	takes := a.host.Supports().Prompt
	for i, block := range prompt {
		switch {
		case block.Image != nil && !takes.Image:
			return invalid("prompt[%d]: image content is not supported", i)
		case block.Audio != nil && !takes.Audio:
			return invalid("prompt[%d]: audio content is not supported", i)
		case block.Resource != nil && !takes.EmbeddedContext:
			return invalid("prompt[%d]: embedded resources are not supported", i)
		}
	}
	return nil
}

// Prompt answers a prompt. This version has no way to work outside of a
// prompt, so the request stays open until the turn and the background work
// it left behind are done, or a later prompt takes the work over.
func (a *Agent) Prompt(ctx context.Context, p acp.PromptRequest) (acp.PromptResponse, error) {
	s, err := a.session(p.SessionId)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	if err := a.checkPrompt(p.Prompt); err != nil {
		return acp.PromptResponse{}, err
	}
	arrival, ok := acp.Arrival(ctx)
	if !ok {
		return acp.PromptResponse{}, errors.New("session: prompt did not come through a connection")
	}
	parts, err := promptParts(p.Prompt)
	if err != nil {
		return acp.PromptResponse{}, err
	}
	result, err := s.Answer(ctx, engine.Prompt{Arrival: arrival, Parts: parts, Meta: p.Meta})
	if err != nil {
		return acp.PromptResponse{}, wireError(err)
	}
	resp := acp.PromptResponse{StopReason: acp.StopReason(result.StopReason)}
	if result.Stop != nil {
		if err := resp.Meta.Set(harness.Key, harness.Addition{Stop: result.Stop}); err != nil {
			return acp.PromptResponse{}, err
		}
	}
	return resp, nil
}

// Cancel cancels the session's prompts that arrived before it.
func (a *Agent) Cancel(ctx context.Context, p acp.CancelNotification) error {
	s, err := a.session(p.SessionId)
	if err != nil {
		return err
	}
	arrival, ok := acp.Arrival(ctx)
	if !ok {
		return errors.New("session: cancel did not come through a connection")
	}
	s.Cancel(arrival)
	return nil
}
