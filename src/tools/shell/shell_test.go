package shell_test

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/tools"
	"github.com/gfx-labs/towa/src/tools/shell"
)

func toolsConfig(t *testing.T) config.Tools {
	t.Helper()
	loaded, err := configtest.Load(config.Sources{})
	require.NoError(t, err)
	return loaded.Config.Tools
}

// stream collects what a command sends as progress.
type stream struct {
	mu   sync.Mutex
	text strings.Builder
}

func (s *stream) progress(_ context.Context, content []acp.ToolCallContent) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range content {
		s.text.WriteString(c.Content.Content.Text.Text)
	}
	return nil
}

func (s *stream) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.text.String()
}

func env(t *testing.T, s *stream) tools.Env {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	e := tools.Env{Cwd: dir}
	if s != nil {
		e.Progress = s.progress
	}
	return e
}

// cancelWhen runs a command and cancels it once ready reports true.
func cancelWhen(t *testing.T, cfg config.Tools, e tools.Env, in shell.Input, ready func() bool) shell.Result {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	type outcome struct {
		res shell.Result
		err error
	}
	done := make(chan outcome, 1)
	go func() {
		res, err := shell.Run(ctx, e, cfg, in)
		done <- outcome{res, err}
	}()
	require.Eventually(t, ready, 10*time.Second, 5*time.Millisecond)
	cancel()
	got := <-done
	require.NoError(t, got.err)
	return got.res
}
