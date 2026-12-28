package extras

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"strings"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// NameMessageAgent is the tool that sends a message between a subagent and
// its parent.
const NameMessageAgent = "message_agent"

// parentName is how a subagent names the agent that started it.
const parentName = "parent"

// link is a subagent's way to its parent, in the context its tools run with.
type link struct {
	// parent is the set of the parent's session, which job is in.
	parent *jobs.Set
	job    *jobs.Job
	// background is false when the parent waits for the subagent, and so
	// reads nothing until it ends.
	background bool
}

type linkKey struct{}

// MessageAgent returns the message tool. jobSet is the calling session's,
// and child says that session is a subagent's.
func MessageAgent(jobSet *jobs.Set, child bool) (tools.Tool, error) {
	if jobSet == nil {
		return tools.Tool{}, errors.New("message_agent: no job set")
	}
	t := newTool(NameMessageAgent, "Send a message to a subagent you started with run_in_background, by its id, or to the agent that started you, as \"parent\". The other agent reads it before its next model request, also while it works. The call returns once the message is sent. A message to you comes the same way.", event.ToolKindOther, []byte(`{"type":"object","required":["to","message"],"properties":{"to":{"type":"string","minLength":1,"description":"The id of a running subagent, such as agent1, or parent."},"message":{"type":"string","minLength":1},"wait_for_reply":{"type":"boolean","description":"Only to parent: wait for its reply and return it. Set it when you cannot go on without an answer."}}}`))
	t.Summary = "Send a message to a running subagent or to your parent agent"
	if child {
		t.Guidance = []string{"You are a subagent: another agent started you and is given your last message when you end. Use " + NameMessageAgent + " to \"" + parentName + "\" for what it should know or decide before then, not for your result."}
	}
	t.Describe = func(raw jsontext.Value) (tools.Description, error) {
		var in messageInput
		if err := json.Unmarshal(raw, &in); err != nil {
			return tools.Description{}, err
		}
		return tools.Description{Title: fmt.Sprintf("Message %s: %s", in.To, in.Message), Kind: event.ToolKindOther}, nil
	}
	t.Run = messageTool{jobs: jobSet}.run
	return t, nil
}

type messageInput struct {
	To      string `json:"to"`
	Message string `json:"message"`
	Wait    bool   `json:"wait_for_reply"`
}

type messageTool struct{ jobs *jobs.Set }

func (m messageTool) run(ctx context.Context, call tools.Call) (tools.Result, error) {
	var in messageInput
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return tools.Result{}, err
	}
	if in.To == parentName {
		return toParent(ctx, in)
	}
	if in.Wait {
		return refused("wait_for_reply is only for a message to your parent. Nothing was sent. Send it without, and end your response when you have nothing left to do: you are given the reply when it comes."), nil
	}
	switch err := m.jobs.Tell(in.To, jobs.Message{From: "your " + parentName, Text: in.Message}); {
	case errors.Is(err, jobs.ErrClosed):
		return refused(fmt.Sprintf("Nothing was sent: subagent %s has ended.", in.To)), nil
	case errors.Is(err, jobs.ErrNoAgent):
		running := "none is running"
		if ids := m.jobs.Agents(); len(ids) > 0 {
			running = "running are " + strings.Join(ids, ", ")
		}
		return refused(fmt.Sprintf("Nothing was sent: there is no subagent %q, %s.", in.To, running)), nil
	case err != nil:
		return tools.Result{}, err
	}
	return tools.TextResult(transcript.OutcomeCompleted, "Sent."), nil
}

func toParent(ctx context.Context, in messageInput) (tools.Result, error) {
	l, ok := ctx.Value(linkKey{}).(link)
	if !ok {
		return refused("Nothing was sent: no agent started this session."), nil
	}
	message := jobs.Message{From: fmt.Sprintf("subagent %s (%q)", l.job.ID, l.job.Label), Text: in.Message}
	if !in.Wait {
		if err := l.parent.Post(message); err != nil {
			return tools.Result{}, err
		}
		return tools.TextResult(transcript.OutcomeCompleted, "Sent."), nil
	}
	if !l.background {
		return refused("Nothing was sent: your parent waits for you to end and cannot reply before that. Go on without an answer, or end with the question as your last message."), nil
	}
	replies, err := l.parent.Ask(ctx, l.job, message)
	if errors.Is(err, jobs.ErrAsking) {
		return refused("Nothing was sent: another call already waits for your parent's reply."), nil
	}
	if err != nil {
		return tools.Result{}, err
	}
	return tools.TextResult(transcript.OutcomeCompleted, loop.MessageText(replies)), nil
}

func refused(text string) tools.Result {
	return tools.TextResult(transcript.OutcomeFailed, text)
}
