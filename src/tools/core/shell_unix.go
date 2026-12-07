//go:build !windows

package core

import (
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/jobs"
)

func shellBuilders(cfg config.Tools, jobSet *jobs.Set) []toolBuilder {
	return []toolBuilder{
		{"bash", func(spec provider.Tool) tools.Tool { return bashTool(spec, cfg, jobSet, "") }},
		{"bash_output", func(spec provider.Tool) tools.Tool { return jobOutputTool(spec, cfg, jobSet) }},
		{"bash_stop", func(spec provider.Tool) tools.Tool { return jobStopTool(spec, jobSet) }},
	}
}
