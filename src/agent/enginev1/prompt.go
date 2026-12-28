package enginev1

import (
	"context"
	"errors"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/support/telemetry"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// checkPrompt reports a content block of a type that is not advertised.
func (a *Agent) checkPrompt(prompt []acp.ContentBlock) error {
	for i, block := range prompt {
		switch {
		case block.Image != nil && !a.supports.Prompt.Image:
			return invalid("prompt[%d]: image content is not supported", i)
		case block.Audio != nil && !a.supports.Prompt.Audio:
			return invalid("prompt[%d]: audio content is not supported", i)
		case block.Resource != nil && !a.supports.Prompt.EmbeddedContext:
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
	if err := a.announce(ctx, s); err != nil {
		return acp.PromptResponse{}, err
	}

	ctx, span := a.tracer.Start(telemetry.WithRemoteParent(ctx, p.Meta), acp.AgentMethodSessionPrompt,
		trace.WithAttributes(attribute.String("acp.session.id", string(s.id))))
	defer span.End()

	result, err := s.turns.Answer(ctx, arrival, a.message(s, arrival, parts))
	if errors.Is(err, engine.ErrClosed) {
		err = unknownSession(s.id)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		a.logger.ErrorContext(ctx, "turn failed", "session", s.id, "err", err)
		return acp.PromptResponse{}, stopError(err)
	}
	stop := attribute.String("acp.stop_reason", string(result.StopReason))
	span.SetAttributes(stop)
	a.turns.Add(ctx, 1, metric.WithAttributes(stop))
	resp := acp.PromptResponse{StopReason: acp.StopReason(result.StopReason)}
	if result.Stop != nil {
		resp.Meta = harness.Meta(nil, harness.Addition{Stop: result.Stop})
	}
	return resp, nil
}

// message is a prompt for the engine: how to make its turns, and the slash
// command that answers it, when it is one.
func (a *Agent) message(s *session, arrival uint64, prompt []transcript.Part) engine.Message {
	message := engine.Message{Turn: func() loop.Turn {
		turn := loop.Turn{
			SessionID:    event.SessionID(s.id),
			Cwd:          s.cwd,
			Prompt:       prompt,
			Dirs:         s.dirs,
			SystemPrompt: s.clientPrompt,
			ForkPrompt:   s.forkPrompt(),
			McpServers:   mcpServers(s.mcpServers),
			Sendable:     a.Gate().Sendable,
			Update:       func(ctx context.Context, update event.Update) error { return a.sendEvent(ctx, s, update) },
			Permit: func(ctx context.Context, tool string, effect tools.Effect, call event.ToolUpdate) (bool, error) {
				return a.permit(ctx, s, permitRequest{arrival: arrival, tool: tool, effect: effect, call: call})
			},
		}
		if a.registry().Option(engine.ModelOption) != nil {
			turn.SwitchModel = func(ctx context.Context, name string) error {
				return a.setOption(ctx, s, optionChange{id: engine.ModelOption, value: engine.Value{ID: name}})
			}
		}
		a.applyOptions(s, &turn)
		return turn
	}}
	if command, args, ok := a.registry().Command(prompt); ok && command.Run != nil {
		message.Command = func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
			return command.Run(ctx, engine.CommandCall{
				Turn: turn, Args: args, Option: s.option,
				SetOption: func(ctx context.Context, id string, value engine.Value) error {
					option := a.registry().Option(id)
					return a.setOption(ctx, s, optionChange{id: id, value: value, boolean: option != nil && option.Boolean})
				},
			})
		}
	}
	return message
}

// applyOptions lets the session's config values and _meta overrides change
// the turn.
func (a *Agent) applyOptions(s *session, turn *loop.Turn) {
	for id, value := range s.options() {
		if apply := a.registry().Option(id).Apply; apply != nil {
			apply(turn, value)
		}
	}
	for _, apply := range s.perTurn {
		apply(turn)
	}
}

// stopError turns a turn's failure into the error the client gets. A
// failure with a typed reason carries it in the error's data, so the client
// does not have to read the message.
func stopError(err error) error {
	if errors.Is(err, loop.ErrEmptyPrompt) {
		return invalid("%v", err)
	}
	// The loop reports a prompt a hook refused as its own error type. It is
	// carried to the client as a typed stop like the others.
	stopped, ok := errors.AsType[*loop.StopError](err)
	if denied, refused := errors.AsType[*loop.DeniedError](err); refused {
		stopped = &loop.StopError{Stop: harness.Stop{Kind: harness.StopDenied, Message: denied.Reason}}
	} else if !ok {
		return err
	}
	data := harness.Meta(map[string]any{"error": err.Error()}, harness.Addition{Stop: &stopped.Stop})
	// The turn did not start: the request was refused, the agent did not
	// fail.
	if stopped.Stop.Kind == harness.StopDenied {
		return acp.NewInvalidRequest(data)
	}
	if stopped.Stop.Kind == harness.StopAuth {
		return acp.NewAuthRequired(data)
	}
	return acp.NewInternalError(data)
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
	s.turns.Cancel(arrival)
	return nil
}
