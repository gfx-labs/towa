package agentctx

import (
	"fmt"
	"strings"
	"unique"

	"github.com/gfx-labs/towa/src/provider"
)

// Names of the built-in sections, in the order they take in the prompt.
// Sections added by configuration precede the client's appended prompt.
// The fork prompt, if any, comes last. Every section after the first is
// sent inside a tag of its name.
const (
	// SectionPrompt is the harness's instructions. It opens the prompt and
	// has no tag.
	SectionPrompt = "prompt"
	// SectionTools lists the tools, one line each.
	SectionTools = "tools"
	// SectionRules is the guidance about the tools.
	SectionRules = "rules"
	// SectionGlobalInstructions holds the user's context files, which hold
	// for every project.
	SectionGlobalInstructions = "global_instructions"
	// SectionProjectInstructions holds the repository's AGENTS.md files.
	SectionProjectInstructions = "project_instructions"
	// SectionSkills lists the skills.
	SectionSkills = "skills"
	// SectionWorkDir names the working directory.
	SectionWorkDir = "working_directory"
	// SectionClient is the system prompt the ACP client sent.
	SectionClient = "client"
)

var builtinSections = []string{
	SectionPrompt, SectionTools, SectionRules, SectionGlobalInstructions, SectionProjectInstructions, SectionSkills, SectionWorkDir, SectionClient,
}

// ToolLine is one tool in the prompt's list of tools.
type ToolLine struct {
	Name string
	// Summary says in a few words what the tool does.
	Summary string
}

// Prompt is what the system prompt is built from. A section whose text is
// empty is left out.
type Prompt struct {
	// Instructions is the text of the prompt section.
	Instructions string
	// Tools are the tools this request offers, in the tools' order.
	Tools []ToolLine
	// Rules are the guidance lines of those tools, then the lines that
	// hold for every tool.
	Rules []string
	// Loaded is what Load returned. It may be nil.
	Loaded *Loaded
	// WorkDir is the session's working directory.
	WorkDir string
	// AdditionalDirs are the session's other workspace roots.
	AdditionalDirs []string
	// SkillTool is the name of the tool that loads a skill. When it is
	// empty the skills are listed with the path of their SKILL.md only.
	SkillTool string
	// Client is the client's system prompt, or nil.
	Client *SystemPrompt
	// Fork is the system instruction saved with a fork, if enabled.
	Fork string
}

// SystemPrompt is a system prompt the client gave the session.
type SystemPrompt struct {
	// Override replaces the instruction sections with Text. Otherwise Text
	// is added after them.
	Override bool
	Text     string
}

// Build returns the system prompt's sections in order: the instructions,
// tools, rules, global instructions, project instructions, skills, working
// directory, the sections added by configuration, and the client's appended
// prompt, followed by the fork prompt if enabled.
//
// The instructions are plain text. Every section after them is wrapped in
// a tag of its name, as pi's prompt is, so that the model can tell where a
// context file or a skill list ends and the next section begins.
//
// A client prompt in append mode follows the configured sections. In override
// mode it replaces the prompt, tools and rules sections, untagged as the
// instructions are, and everything after them stays. Neither mode touches
// the tool definitions, the MCP servers or the permissions, which are not
// part of the prompt.
func Build(p Prompt) ([]provider.SystemBlock, error) {
	var client SystemPrompt
	if p.Client != nil {
		client = *p.Client
	}

	var blocks []provider.SystemBlock
	opening := func(name, text string) {
		if strings.TrimSpace(text) != "" {
			blocks = append(blocks, provider.SystemBlock{Name: name, Text: text})
		}
	}
	add := func(name, text string) {
		if text = strings.Trim(text, "\n"); strings.TrimSpace(text) != "" {
			blocks = append(blocks, provider.SystemBlock{Name: name, Text: "<" + name + ">\n" + text + "\n</" + name + ">"})
		}
	}

	if client.Override {
		opening(SectionClient, client.Text)
	} else {
		opening(SectionPrompt, p.Instructions)
		add(SectionTools, toolList(p.Tools))
		add(SectionRules, list(p.Rules))
	}
	var loaded Loaded
	if p.Loaded != nil {
		loaded = *p.Loaded
	}
	add(SectionGlobalInstructions, contextFiles(loaded.Files, ScopeGlobal, "The user's instructions for every project:"))
	add(SectionProjectInstructions, contextFiles(loaded.Files, ScopeProject, "Instructions from this repository's AGENTS.md files. Where they conflict with the global instructions, these take precedence:"))
	add(SectionSkills, skillsText(loaded.Skills, p.SkillTool))
	add(SectionWorkDir, workDirText(p.WorkDir, p.AdditionalDirs))
	for _, section := range loaded.Sections {
		for _, name := range builtinSections {
			if section.Name == name {
				return nil, fmt.Errorf("agentctx: context.sections: %q is the name of a built-in section", name)
			}
		}
		add(section.Name, section.Text)
	}
	if !client.Override {
		add(SectionClient, client.Text)
	}
	// The dot keeps the name separate from configured section names.
	add("towa.fork", p.Fork)
	// The blocks are the same for every session with the same inputs, so
	// they are interned: open sessions keep one copy of each.
	for i := range blocks {
		blocks[i].Text = unique.Make(blocks[i].Text).Value()
	}
	return blocks, nil
}

// toolList is one list item per tool: its name and what it does.
func toolList(tools []ToolLine) string {
	lines := make([]string, len(tools))
	for i, t := range tools {
		lines[i] = t.Name + ": " + t.Summary
	}
	return list(lines)
}

// list is one list item per line.
func list(lines []string) string {
	var b strings.Builder
	for i, line := range lines {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString("- ")
		b.WriteString(line)
	}
	return b.String()
}

// escapeAttribute keeps a path from ending the attribute it is in.
var escapeAttribute = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// contextFiles joins the context files of one scope after an opening line,
// each in a file tag that names its path.
func contextFiles(files []File, scope Scope, opening string) string {
	var b strings.Builder
	for _, f := range files {
		if f.Scope != scope || strings.TrimSpace(f.Text) == "" {
			continue
		}
		if b.Len() == 0 {
			b.WriteString(opening)
		}
		fmt.Fprintf(&b, "\n\n<file path=\"%s\">\n%s\n</file>", escapeAttribute.Replace(f.Path), strings.Trim(f.Text, "\n"))
	}
	return b.String()
}

func skillsText(skills []Skill, tool string) string {
	if len(skills) == 0 {
		return ""
	}
	var b strings.Builder
	if tool != "" {
		fmt.Fprintf(&b, "Skills hold instructions for particular kinds of task. Load a skill with the %s tool when the task needs something it covers that your other instructions do not already give you. Do not load a skill again while its instructions are still in the conversation.\n", tool)
	} else {
		b.WriteString("Skills hold instructions for particular kinds of task. Read a skill's file when the task needs something it covers that your other instructions do not already give you. Do not read it again while its contents are still in the conversation.\n")
	}
	for _, s := range skills {
		// A description may span lines in its front matter. One line
		// per skill keeps the list readable.
		fmt.Fprintf(&b, "\n- %s: %s (%s)", s.Name, strings.Join(strings.Fields(s.Description), " "), s.Path)
	}
	return b.String()
}

func workDirText(workDir string, additional []string) string {
	if workDir == "" {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Working directory: %s", workDir)
	for _, dir := range additional {
		fmt.Fprintf(&b, "\nAdditional directory: %s", dir)
	}
	return b.String()
}
