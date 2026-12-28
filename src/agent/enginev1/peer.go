package enginev1

import (
	"context"
	"fmt"
	"time"

	acp "github.com/gfx-labs/go-acp"

	"github.com/gfx-labs/towa/src/agent/engine"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// peer is the agent's client as the engine reaches it.
type peer struct{ *Agent }

var _ engine.Client = peer{}

func (p peer) Sendable(update event.Update) bool { return p.Gate().Sendable(update) }

func (p peer) BooleanOptions() bool { return p.Gate().BooleanOptions() }

// send sends one update for a session, unless it is of a type the client
// did not advertise.
func (p peer) send(ctx context.Context, id event.SessionID, update acp.SessionUpdate) error {
	if !p.Gate().sendable(update) {
		return nil
	}
	return p.client.SessionUpdate(ctx, acp.SessionNotification{SessionId: acp.SessionId(id), Update: update})
}

func (p peer) Update(ctx context.Context, id event.SessionID, update event.Update) error {
	wire, ok := wireUpdate(update)
	if !ok {
		return nil
	}
	return p.send(ctx, id, wire)
}

// OptionsChanged sends the options, and the mode also under its older name:
// this version has session modes besides config options.
func (p peer) OptionsChanged(ctx context.Context, id event.SessionID, change engine.OptionsChange) error {
	if change.Mode {
		if err := p.send(ctx, id, acp.SessionUpdate{CurrentModeUpdate: &acp.SessionCurrentModeUpdate{
			SessionUpdate: "current_mode_update", CurrentModeId: currentMode(change.Settings),
		}}); err != nil {
			return err
		}
	}
	if change.Answered {
		return nil
	}
	return p.send(ctx, id, acp.SessionUpdate{ConfigOptionUpdate: &acp.SessionConfigOptionUpdate{
		SessionUpdate: "config_option_update", ConfigOptions: p.configOptions(change.Settings),
	}})
}

func (p peer) Commands(ctx context.Context, id event.SessionID, commands []engine.Command) error {
	return p.send(ctx, id, acp.SessionUpdate{AvailableCommandsUpdate: &acp.SessionAvailableCommandsUpdate{
		SessionUpdate: "available_commands_update", AvailableCommands: available(commands),
	}})
}

func (p peer) Described(ctx context.Context, id event.SessionID, about engine.Description) error {
	info := &acp.SessionSessionInfoUpdate{SessionUpdate: "session_info_update"}
	if about.Title != "" {
		info.Title = acp.PatchSet(about.Title)
	}
	if !about.Updated.IsZero() {
		info.UpdatedAt = acp.PatchSet(about.Updated.UTC().Format(time.RFC3339))
	}
	return p.send(ctx, id, acp.SessionUpdate{SessionInfoUpdate: info})
}

func (p peer) AfterResponse(ctx context.Context, fn func()) bool { return acp.AfterResponse(ctx, fn) }

// Permission option ids offered to the client.
const (
	allowOnce   = "allow_once"
	allowAlways = "allow_always"
	reject      = "reject_once"
)

func (p peer) Permission(ctx context.Context, id event.SessionID, ask engine.Ask) (engine.Decision, error) {
	// When ctx ends, the connection asks the client to cancel the request
	// and this returns ctx's error.
	resp, err := p.client.RequestPermission(ctx, acp.RequestPermissionRequest{
		SessionId: acp.SessionId(id),
		ToolCall:  wireToolUpdate(ask.Call),
		Options: []acp.PermissionOption{
			{OptionId: allowOnce, Name: "Allow", Kind: acp.PermissionOptionKindAllowOnce},
			{OptionId: allowAlways, Name: "Always allow " + ask.Tool, Kind: acp.PermissionOptionKindAllowAlways},
			{OptionId: reject, Name: "Reject", Kind: acp.PermissionOptionKindRejectOnce},
		},
	})
	switch {
	case err != nil:
		return engine.Reject, fmt.Errorf("session: permission request for %s: %w", ask.Tool, err)
	case resp.Outcome.Cancelled != nil:
		return engine.Cancelled, nil
	case resp.Outcome.Selected == nil:
		return engine.Reject, fmt.Errorf("session: permission response for %s has no outcome", ask.Tool)
	}
	switch chosen := resp.Outcome.Selected.OptionId; chosen {
	case allowOnce:
		return engine.AllowOnce, nil
	case allowAlways:
		return engine.AllowAlways, nil
	case reject:
		return engine.Reject, nil
	default:
		return engine.Reject, fmt.Errorf("session: permission response for %s selects %q, which was not offered", ask.Tool, chosen)
	}
}
