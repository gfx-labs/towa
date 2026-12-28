package subagent

import (
	"context"
	"strings"

	"github.com/gfx-labs/towa/src/transcript/event"
)

// view shows a child's turn under the parent's tool call. A tool call update
// carries a list of content blocks and nothing nested, and the loop sends
// the whole list again with every addition. So the view adds one block per
// event worth a line, never one per streamed piece:
//
//   - the text the child wrote before a tool call, as one block when the
//     call starts,
//   - one line with the title of each tool call the child starts,
//   - one line for each of them that fails.
//
// A call the child's model is still writing is announced under its tool's
// name and gets its title when its argument is whole. Its line is added
// then, so that it carries the title.
//
// The text of the child's last response is not added: it is the call's
// result. Thoughts, tool inputs and outputs, diffs, plans, usage and retry
// reports are not shown. They are in the child's session.
//
// The loop sends a turn's updates one at a time, so a view needs no lock.
type view struct {
	progress func(ctx context.Context, content []event.Content) error
	text     strings.Builder
	titles   map[string]string
	// waiting holds the calls announced without their argument, which have
	// no line yet.
	waiting map[string]bool
}

func (v *view) update(ctx context.Context, u event.Update) error {
	if v.progress == nil {
		return nil
	}
	switch {
	case u.Agent != nil:
		v.text.WriteString(u.Agent.Text)
	case u.ToolCall != nil:
		id := u.ToolCall.ID
		if v.titles == nil {
			v.titles = map[string]string{}
			v.waiting = map[string]bool{}
		}
		v.titles[id] = u.ToolCall.Title
		if len(u.ToolCall.Input) == 0 {
			v.waiting[id] = true
			return nil
		}
		return v.started(ctx, id)
	case u.ToolUpdate != nil:
		id := u.ToolUpdate.ID
		if title := u.ToolUpdate.Title; title != nil {
			v.titles[id] = *title
		}
		status := u.ToolUpdate.Status
		if v.waiting[id] {
			if err := v.started(ctx, id); err != nil {
				return err
			}
		}
		if status == nil || *status != event.ToolFailed {
			return nil
		}
		line := "failed: " + v.titles[id]
		return v.progress(ctx, []event.Content{event.Text(line)})
	}
	return nil
}

// started adds the line of a call, after the text the child wrote before it.
func (v *view) started(ctx context.Context, id string) error {
	delete(v.waiting, id)
	var content []event.Content
	if v.text.Len() > 0 {
		content = append(content, event.Text(v.text.String()))
		v.text.Reset()
	}
	return v.progress(ctx, append(content, event.Text(v.titles[id])))
}
