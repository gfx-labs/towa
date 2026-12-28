package extras

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/prompt/agentctx"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/skill"
	"github.com/gfx-labs/towa/src/transcript"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// Skill loads one of the session's listed skills. An empty, non-nil list is
// allowed: its calls report that no named skill exists.
func Skill(cfg config.Context, skills []agentctx.Skill) (tools.Tool, error) {
	if !cfg.SkillsEnabled {
		return tools.Tool{}, fmt.Errorf("skill_manage: %w", ErrDisabled)
	}
	maxBytes := cfg.MaxFileBytes
	if skills == nil {
		return tools.Tool{}, errors.New("skill_manage: no skill listing")
	}
	if maxBytes < 0 {
		return tools.Tool{}, errors.New("skill_manage: negative file limit")
	}
	skills = slices.Clone(skills)
	t := newTool(NameSkill, "Load a skill listed in the system prompt, by name. Returns the skill's full instructions and the directory its files are in. Load one only when the task needs what it covers and your other instructions do not already give it. Do not load it again while its instructions are still in the conversation.", event.ToolKindRead, []byte(`{"type":"object","required":["name"],"properties":{"intent":{"type":"string"},"action":{"type":"string","enum":["load"]},"name":{"type":"string","description":"The skill's name as the system prompt lists it."}}}`))
	t.Summary = "Load a skill's instructions by name"
	t.Run = skillTool{skills: skills, maxBytes: maxBytes}.run
	return t, nil
}

// skillTool holds what one call needs besides its input.
type skillTool struct {
	skills   []agentctx.Skill
	maxBytes int64
}

func (s skillTool) run(ctx context.Context, call tools.Call) (tools.Result, error) {
	var in struct {
		Name   string `json:"name"`
		Action string `json:"action"`
	}
	if err := json.Unmarshal(call.Input, &in); err != nil {
		return tools.Result{}, err
	}
	if in.Action != "" && in.Action != "load" {
		return tools.TextResult(transcript.OutcomeFailed, "Only the load action is supported."), nil
	}
	name := strings.TrimLeft(strings.TrimSpace(in.Name), "/")
	res, err := skill.Load(ctx, s.skills, s.maxBytes, skill.Input{Name: name})
	if err != nil {
		e, ok := errors.AsType[*skill.Error](err)
		if !ok {
			return tools.Result{}, err
		}
		return tools.TextResult(transcript.OutcomeFailed, skillError(e)), nil
	}
	return tools.TextResult(transcript.OutcomeCompleted, fmt.Sprintf("## Skill: %s\n\n**Base directory**: %s\n\n%s", res.Name, res.Dir, res.Text)), nil
}

func skillError(e *skill.Error) string {
	switch e.Kind {
	case skill.KindEmptyName:
		return "'name' is required for load action"
	case skill.KindUnknown:
		return fmt.Sprintf("Skill '%s' not found. Available skills: %s", e.Name, strings.Join(e.Available, ", "))
	case skill.KindTooLarge:
		return fmt.Sprintf("Skill '%s' is %d bytes, over context.max_file_bytes (%d).", e.Name, e.Size, e.Limit)
	default:
		return e.Error()
	}
}
