package core

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"

	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/todo"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

func planTool(spec provider.Tool, deps Deps) tools.Tool {
	return tools.Tool{
		Spec: spec, Effect: tools.ReadOnly,
		Describe: func(jsontext.Value) (tools.Description, error) {
			return tools.Description{Title: "Update plan", Kind: event.ToolKindThink}, nil
		},
		Run: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			var args struct {
				Todos []struct {
					Content    string      `json:"content"`
					Status     todo.Status `json:"status"`
					ActiveForm string      `json:"activeForm"`
					// The confidences, the plan and the goals are the model's own
					// record. The tool's schema has checked them and nothing
					// here reads them.
					Confidence           string `json:"confidence"`
					CompletionConfidence string `json:"completion_confidence"`
				} `json:"todos"`
				Plan  jsontext.Value `json:"plan"`
				Goals jsontext.Value `json:"goals"`
			}
			if err := json.Unmarshal(call.Input, &args, json.RejectUnknownMembers(true)); err != nil {
				return tools.TextResult(transcript.OutcomeFailed, "Invalid todo input: "+err.Error()), nil
			}
			list := todo.List{}
			for _, item := range args.Todos {
				list.Items = append(list.Items, todo.Item{Content: item.Content, Status: item.Status, ActiveForm: item.ActiveForm})
			}
			checked, err := todo.Check(list)
			if err != nil {
				return tools.TextResult(transcript.OutcomeFailed, err.Error()), nil
			}
			if err := deps.ShowPlan(ctx, call.Env, checked.Entries); err != nil {
				return tools.Result{}, err
			}
			return tools.TextResult(transcript.OutcomeCompleted, "The task list was updated."), nil
		},
	}
}
