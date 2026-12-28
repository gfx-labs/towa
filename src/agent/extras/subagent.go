package extras

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"

	"github.com/gfx-labs/towa/src/agent/harness"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/agent/subagent"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// NameSubagent is the child-turn tool's name.
const NameSubagent = "subagent"

// Subagent adapts process-wide child admission to one tool. Each invocation
// reads the actual current turn. The runner must open a fresh child runtime.
// jobSet is the calling session's: each child is a job of it.
func Subagent(spawner *subagent.Spawner, runner subagent.Runner, jobSet *jobs.Set) (tools.Tool, error) {
	if spawner == nil {
		return tools.Tool{}, errors.New("subagent: no spawner")
	}
	if runner == nil {
		return tools.Tool{}, errors.New("subagent: no child runtime runner")
	}
	if jobSet == nil {
		return tools.Tool{}, errors.New("subagent: no job set")
	}
	t := newTool(NameSubagent, "Run a child agent and wait for it to finish. The child starts with none of this conversation, so the prompt must hold everything it needs: the task, the paths and what to report back. It has this session's tools and working directory. Several calls in one response run at the same time, so give them work that does not touch the same files. Returns JSON with the child's last message in final, or an error. With run_in_background set, the call returns at once with the child's id, and you are given the same JSON when the child ends. The user can send you messages while a background child runs, and it goes on.", event.ToolKindOther, []byte(`{"type":"object","required":["prompt"],"properties":{"intent":{"type":"string"},"prompt":{"type":"string","minLength":1,"description":"The whole task for the child, written for a reader who has seen nothing else."},"model":{"type":"string","description":"A configured name allowed by subagents.models. Omit to inherit the current model."},"description":{"type":"string","description":"A few words saying what the child is for. The user sees this."},"run_in_background":{"type":"boolean","description":"Return at once with the child's id, to work or exchange messages with it while it runs."}}}`))
	t.Summary = "Run a child agent on a task"
	t.Guidance = []string{
		"Give " + NameSubagent + " a task that stands on its own and whose working would fill your context, such as a wide search or an independent piece of work. Do small things yourself.",
		"When several such tasks do not depend on each other, make their " + NameSubagent + " calls in one response.",
		"Set run_in_background on a " + NameSubagent + " call when it may take more than a moment, since the user cannot talk to you while a call without it runs. Also set it when you have work to do meanwhile, or when you and the child may need to exchange messages with " + NameMessageAgent + ". When you have nothing left to do but wait, end your response: you are given each message and result as it comes.",
	}
	t.Effect = tools.Executes
	t.Concurrent = true
	t.Describe = func(raw jsontext.Value) (tools.Description, error) {
		var in struct {
			Description string `json:"description"`
			Intent      string `json:"intent"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return tools.Description{}, err
		}
		title := in.Description
		if title == "" {
			title = in.Intent
		}
		if title == "" {
			title = NameSubagent
		}
		return tools.Description{Title: title, Kind: event.ToolKindOther}, nil
	}
	t.Run = subagentTool{spawner: spawner, runner: runner, jobs: jobSet}.run
	return t, nil
}

// subagentTool holds what one call needs besides its input.
type subagentTool struct {
	spawner *subagent.Spawner
	runner  subagent.Runner
	jobs    *jobs.Set
}

func (s subagentTool) run(ctx context.Context, call tools.Call) (tools.Result, error) {
	var in struct {
		Prompt      string `json:"prompt"`
		Model       string `json:"model"`
		Description string `json:"description"`
		Background  bool   `json:"run_in_background"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return tools.Result{}, err
	}
	current, ok := loop.Current(ctx)
	if !ok {
		return tools.Result{}, errors.New("subagent: call has no current turn")
	}
	if call.Env.SessionID != current.Turn.SessionID {
		return tools.Result{}, fmt.Errorf("subagent: calling session %q differs from current turn %q", call.Env.SessionID, current.Turn.SessionID)
	}
	label := in.Description
	if label == "" {
		label = NameSubagent
	}
	if in.Background {
		// The loop stops the job when the turn ends, or leaves it to the
		// next turn. Its usage is charged to the turn that started it.
		ctx = context.WithoutCancel(ctx)
	}
	job, err := s.jobs.StartAgent(ctx, call.ClientID, label, func(ctx context.Context, job *jobs.Job) (transcript.Outcome, string) {
		ctx = context.WithValue(ctx, linkKey{}, link{parent: s.jobs, job: job, background: in.Background})
		res, err := s.spawner.Run(ctx, subagent.Parent{Loop: s.runner, Turn: current.Turn, Progress: call.Env.Progress},
			subagent.Input{Prompt: in.Prompt, Model: in.Model, Description: in.Description, Jobs: job.Inbox})
		// Closed before the messages are taken, so that one sent now is
		// refused and not lost.
		err = errors.Join(err, job.Inbox.Close())
		outcome, body := childReport(res, err, job.Inbox.TakeMessages())
		if in.Background {
			body = fmt.Sprintf("Subagent %s (%q) ended:\n%s", job.ID, job.Label, body)
		}
		return outcome, body
	})
	if err != nil {
		return tools.Result{}, err
	}
	if in.Background {
		return tools.TextResult(transcript.OutcomeCompleted, fmt.Sprintf(
			"Subagent running in background with ID: %s. You will be told when it ends.", job.ID)), nil
	}
	<-job.Done()
	s.jobs.MarkReported(job)
	outcome, body := job.Report()
	return tools.TextResult(outcome, body), nil
}

// childReport is the tool's JSON for how a child ended. unread are messages
// that came too late for the child to read.
func childReport(res subagent.Result, err error, unread []jobs.Message) (transcript.Outcome, string) {
	out, outcome := childOutput(res, err)
	for _, m := range unread {
		out.Unread = append(out.Unread, m.Text)
	}
	body, err := json.Marshal(out)
	if err != nil {
		return transcript.OutcomeFailed, fmt.Sprintf("The subagent's result could not be encoded: %v", err)
	}
	return outcome, string(body)
}

// childOutput turns the child's result, or its failure, into the tool's JSON shape.
func childOutput(res subagent.Result, err error) (subagentOutput, transcript.Outcome) {
	if err == nil {
		return subagentOutput{Final: res.Final, SessionID: res.SessionID, StopReason: res.StopReason, Usage: res.Usage, Charged: res.Charged}, transcript.OutcomeCompleted
	}
	failed, ok := errors.AsType[*subagent.Error](err)
	if !ok {
		failed = &subagent.Error{Kind: subagent.KindFailed, SessionID: res.SessionID, Usage: res.Usage, Charged: res.Charged, StopReason: res.StopReason, Err: err}
	}
	return subagentOutput{
		Final: res.Final, SessionID: failed.SessionID, StopReason: failed.StopReason, Usage: failed.Usage, Charged: failed.Charged,
		Error: &subagentFailure{Kind: failed.Kind, Message: failed.Error(), Limit: failed.Limit, Stop: failed.Stop},
	}, transcript.OutcomeFailed
}

type subagentOutput struct {
	Final      string           `json:"final,omitzero"`
	SessionID  event.SessionID  `json:"session_id,omitzero"`
	StopReason event.StopReason `json:"stop_reason,omitzero"`
	Usage      *event.Usage     `json:"usage,omitzero"`
	Charged    bool             `json:"charged"`
	Unread     []string         `json:"unread_messages,omitzero"`
	Error      *subagentFailure `json:"error,omitzero"`
}

type subagentFailure struct {
	Kind    subagent.Kind `json:"kind"`
	Message string        `json:"message"`
	Limit   string        `json:"limit,omitzero"`
	Stop    *harness.Stop `json:"stop,omitzero"`
}
