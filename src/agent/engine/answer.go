package engine

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/support/telemetry"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Prompt is a message of the client's user.
type Prompt struct {
	// Arrival is the message's place in the order the client sent its
	// messages, counted from 1.
	Arrival uint64
	Parts   []transcript.Part
	// Meta is the request's _meta, which can name the trace it is part of.
	Meta map[string]jsontext.Value
}

// Answer answers a prompt, once the answers to earlier ones have stopped:
// it runs a turn, and then the turns that background work starts. It returns
// when nothing is left to do for the prompt, with how the last turn ended.
// That is the cancelled stop reason when a later cancel supersedes it or ctx
// ends. A later prompt does the same to a turn that runs, while background
// work goes on and is left to that prompt.
func (s *Session) Answer(ctx context.Context, p Prompt) (loop.Result, error) {
	if err := s.announce(ctx); err != nil {
		return loop.Result{}, err
	}
	h := s.conn.host
	ctx, span := h.tracer.Start(telemetry.WithRemoteParent(ctx, p.Meta), "session/prompt",
		trace.WithAttributes(attribute.String("acp.session.id", string(s.id))))
	defer span.End()

	result, err := s.turns.answer(ctx, p.Arrival, s.message(p))
	if errors.Is(err, errClosed) {
		err = unknownSession(s.id)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		h.logger.ErrorContext(ctx, "turn failed", "session", s.id, "err", err)
		return loop.Result{}, err
	}
	stop := attribute.String("acp.stop_reason", string(result.StopReason))
	span.SetAttributes(stop)
	h.turns.Add(ctx, 1, metric.WithAttributes(stop))
	return result, nil
}

// Cancel cancels the prompts that arrived before arrival, and the session's
// background work.
func (s *Session) Cancel(arrival uint64) { s.turns.cancel(arrival) }

// message is a prompt for the queue: how to make its turns, and the slash
// command that answers it, when it is one.
func (s *Session) message(p Prompt) message {
	registry := s.conn.host.registry()
	m := message{turn: func() loop.Turn { return s.turn(p.Parts, p.Arrival) }}
	if command, args, ok := registry.Command(p.Parts); ok && command.Run != nil {
		m.command = func(ctx context.Context, turn loop.Turn) (loop.Result, error) {
			return command.Run(ctx, CommandCall{
				Turn: turn, Args: args, Option: s.option,
				SetOption: func(ctx context.Context, id string, value Value) error {
					option := s.conn.host.registry().Option(id)
					return s.setOption(ctx, OptionValue{ID: id, Value: value, Boolean: option != nil && option.Boolean}, false)
				},
			})
		}
	}
	return m
}

// turn is a turn with the session's settings as they are now, for the prompt
// with the given arrival.
func (s *Session) turn(prompt []transcript.Part, arrival uint64) loop.Turn {
	client, registry := s.conn.client, s.conn.host.registry()
	turn := loop.Turn{
		SessionID:    s.id,
		Cwd:          s.cwd,
		Prompt:       prompt,
		Dirs:         s.dirs,
		SystemPrompt: s.systemPrompt,
		McpServers:   s.mcpServers,
		Sendable:     client.Sendable,
		Update:       func(ctx context.Context, update event.Update) error { return client.Update(ctx, s.id, update) },
		Permit: func(ctx context.Context, tool string, effect tools.Effect, call event.ToolUpdate) (bool, error) {
			return s.permit(ctx, arrival, effect, Ask{Tool: tool, Call: call})
		},
	}
	if s.fork != nil {
		turn.ForkPrompt = s.fork.Prompt
	}
	if registry.Option(ModelOption) != nil {
		turn.SwitchModel = func(ctx context.Context, name string) error {
			return s.setOption(ctx, OptionValue{ID: ModelOption, Value: Value{ID: name}}, false)
		}
	}
	// The config values and the _meta overrides change the turn.
	for id, value := range s.options() {
		// A reload can have dropped the option since.
		if option := registry.Option(id); option != nil && option.Apply != nil {
			option.Apply(&turn, value)
		}
	}
	for _, apply := range s.perTurn {
		apply(&turn)
	}
	return turn
}

// permit decides whether one tool call of the prompt with the given arrival
// may run. See loop.Turn.Permit.
func (s *Session) permit(ctx context.Context, arrival uint64, effect tools.Effect, ask Ask) (bool, error) {
	if effect == tools.ReadOnly {
		return true, nil
	}
	if s.fork != nil && s.fork.ReadOnly {
		return false, &loop.NotRunError{Outcome: transcript.OutcomeFailed, Text: "Writes and execution are disabled in this read-only forked session."}
	}
	s.mu.Lock()
	free := s.values[ModeOption].ID != ModeAsk || s.allowed[ask.Tool]
	s.mu.Unlock()
	if free {
		return true, nil
	}
	decision, err := s.conn.client.Permission(ctx, s.id, ask)
	if err != nil {
		return false, err
	}
	switch decision {
	case AllowAlways:
		s.mu.Lock()
		s.allowed[ask.Tool] = true
		s.mu.Unlock()
		return true, nil
	case AllowOnce:
		return true, nil
	case Cancelled:
		// The client answers this way for a turn it has cancelled. Its
		// cancel may still be on the way, so the turn is stopped here and
		// ends as cancelled either way.
		s.turns.cancelOne(arrival)
		return false, context.Canceled
	}
	return false, nil
}
