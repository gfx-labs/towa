//go:build windows

package core

import (
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
	"github.com/gfx-labs/towa/src/tools/shell"
)

func shellBuilders(cfg config.Tools, jobSet *jobs.Set) []toolBuilder {
	ps := shell.PowerShellProgram(cfg.Shell.Program)
	out := []toolBuilder{
		{"powershell", func(spec provider.Tool) tools.Tool { return bashTool(spec, cfg, jobSet, ps) }},
		{"powershell_output", func(spec provider.Tool) tools.Tool { return jobOutputTool(spec, cfg, jobSet) }},
		{"powershell_stop", func(spec provider.Tool) tools.Tool { return jobStopTool(spec, jobSet) }},
	}
	if gitBash := shell.GitBashProgram(cfg.Shell.Program); gitBash != "" {
		out = append(out,
			toolBuilder{"bash", func(spec provider.Tool) tools.Tool { return bashTool(spec, cfg, jobSet, gitBash) }},
			toolBuilder{"bash_output", func(spec provider.Tool) tools.Tool { return jobOutputTool(spec, cfg, jobSet) }},
			toolBuilder{"bash_stop", func(spec provider.Tool) tools.Tool { return jobStopTool(spec, jobSet) }},
		)
	}
	return out
}
