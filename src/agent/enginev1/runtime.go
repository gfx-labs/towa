package enginev1

import (
	"context"
	"errors"
	"slices"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// baseTurn snapshots the settings used to build a runtime. Its permission
// callback resolves the prompt from the context passed when it is called.
func (a *Agent) baseTurn(s *session) loop.Turn {
	gate := a.Gate()
	base := loop.Turn{
		SessionID:  event.SessionID(s.id),
		Cwd:        s.cwd,
		Dirs:       slices.Clone(s.dirs),
		ForkPrompt: s.forkPrompt(),
		Sendable:   gate.Sendable,
		Update:     func(ctx context.Context, update event.Update) error { return a.sendEvent(ctx, s, update) },
		Permit: func(ctx context.Context, tool string, effect tools.Effect, call event.ToolUpdate) (bool, error) {
			arrival, ok := acp.Arrival(ctx)
			if !ok {
				return false, errors.New("session: runtime permission request has no prompt arrival")
			}
			return a.permit(ctx, s, permitRequest{arrival: arrival, tool: tool, effect: effect, call: call})
		},
	}
	base.SystemPrompt, base.McpServers = s.clientPrompt, mcpServers(s.mcpServers)
	base.Elicitation, base.MessageMCP = a.elicitation(s), a.messageMCP
	a.applyOptions(s, &base)
	base.Dirs = slices.Clone(base.Dirs)
	base.ContextFiles = slices.Clone(base.ContextFiles)
	base.SkillsDirs = slices.Clone(base.SkillsDirs)
	return base
}

// openRuntime returns cleanup for a session that fails before attachment.
// After attachment the session's close path owns that cleanup instead.
func (a *Agent) openRuntime(ctx context.Context, s *session) error {
	a.liveMu.Lock()
	if a.ending || a.ended {
		a.liveMu.Unlock()
		return errors.New("session: the connection or host has ended")
	}
	a.opening.Add(1)
	s.finishOpen = a.opening.Done
	a.liveMu.Unlock()
	prompt, err := systemPrompt(s.systemPrompt)
	if err != nil {
		return err
	}
	s.clientPrompt = prompt
	lifetime, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stopHost := context.AfterFunc(a.lifetime, cancel)
	stopRequest := context.AfterFunc(ctx, cancel)
	runtime, err := a.open(lifetime, a.baseTurn(s))
	stopRequest()
	s.turns.Attach(runtime, func() { stopHost(); cancel() })
	if err == nil && runtime.Turn == nil {
		err = errors.New("session: Open returned no turn function")
	}
	if err == nil && lifetime.Err() != nil {
		err = context.Cause(lifetime)
	}
	if err == nil && ctx.Err() != nil {
		err = context.Cause(ctx)
	}
	a.liveMu.Lock()
	ended := a.ending || a.ended
	a.liveMu.Unlock()
	if err == nil && ended {
		err = errors.New("session: the connection or host ended while opening its runtime")
	}
	if err != nil {
		return errors.Join(err, s.close(context.WithoutCancel(ctx)))
	}
	return nil
}

// discard closes a runtime opened for a request that failed to attach.
func (a *Agent) discard(ctx context.Context, s *session, attached *bool) {
	if s.finishOpen != nil {
		defer s.finishOpen()
	}
	if *attached {
		return
	}
	if err := s.close(context.WithoutCancel(ctx)); err != nil {
		a.logger.ErrorContext(ctx, "closing unattached session runtime", "session", s.id, "err", err)
	}
}
