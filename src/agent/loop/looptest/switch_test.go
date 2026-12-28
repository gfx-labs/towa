package looptest

import (
	"context"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/agent/subagent"
	"github.com/gfx-labs/towa/src/auth"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/provider/chat"
	"github.com/gfx-labs/towa/src/provider/providertest"
	"github.com/gfx-labs/towa/src/provider/router"
	"github.com/gfx-labs/towa/src/store/dir"
	"github.com/gfx-labs/towa/src/support/httpclient"
	"github.com/gfx-labs/towa/src/transcript/event"
)

// limitedName and recordedName are the configured models of rateLimited.
const limitedName, recordedName = "limited:local/limited-model", ProviderID + ":local/" + Model

// rateLimited returns a loop whose first entry answers every request with a
// 429 and whose second replays ReadTurn, a turn for it, and the count of
// requests the first entry got.
func rateLimited(t *testing.T) (*loop.Loop, loop.Turn, *atomic.Int64) {
	t.Helper()
	var limitedRequests atomic.Int64
	limited := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		limitedRequests.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(limited.Close)

	hosts := make([]*url.URL, ReadTurn.Requests)
	for i := range hosts {
		u, err := url.Parse(providertest.Replay(t, RecordingPath(ReadTurn, i+1)).URL)
		require.NoError(t, err)
		hosts[i] = u
	}
	recordedHTTP := httpclient.New()
	recordedHTTP.Transport = &sequence{next: recordedHTTP.Transport, hosts: hosts}
	recorded, err := chat.New(chat.Config{
		HTTPClient: recordedHTTP, UserAgent: "towa/test",
		Provider: config.Provider{ID: ProviderID, Kind: config.ProviderChat, BaseURL: "http://replay.invalid/v1"},
	})
	require.NoError(t, err)
	limitedClient, err := chat.New(chat.Config{
		HTTPClient: httpclient.New(), UserAgent: "towa/test",
		Provider: config.Provider{ID: "limited", Kind: config.ProviderChat, BaseURL: limited.URL + "/v1"},
	})
	require.NoError(t, err)

	loaded, err := configtest.Load(config.Sources{})
	require.NoError(t, err)
	cfg := loaded.Config
	cfg.Limits.Retry.MaxRetries = 0
	source, err := auth.NewSource(t.Context(), auth.Options{
		Accounts:   []config.Account{{ID: Account, Provider: ProviderID, Kind: config.AccountAPIKey, APIKeyEnv: "OLLAMA_API_KEY"}},
		Store:      auth.NewStore(t.TempDir()),
		HTTPClient: httpclient.New(),
		// Neither server checks the key, so this one is not a secret.
		Getenv:       func(string) string { return "ollama" },
		TokenTimeout: time.Minute,
	})
	require.NoError(t, err)
	routed, err := router.New(router.Options{Chain: []router.Entry{
		{Name: limitedName, Provider: limitedClient, ProviderID: "limited", Account: Account, Model: "limited-model"},
		{Name: recordedName, Provider: recorded, ProviderID: ProviderID, Account: Account, Model: ReadTurn.Model},
	}, Auth: source, Retry: cfg.Limits.Retry, Rand: rand.Float64})
	require.NoError(t, err)

	st, err := dir.New(dir.Options{Root: t.TempDir(), Compression: dir.CompressionNone})
	require.NoError(t, err)
	opts, err := loopOptions(ReadTurn, cfg, routed, st)
	require.NoError(t, err)
	l, err := loop.New(opts)
	require.NoError(t, err)
	cwd := t.TempDir()
	for name, text := range ReadTurn.Files {
		require.NoError(t, os.WriteFile(filepath.Join(cwd, name), []byte(text), 0o600))
	}
	f := &Fixture{Cwd: cwd, scenario: ReadTurn}
	turn := f.Turn(event.SessionID(uuid.NewV7().String()), func(context.Context, event.Update) error { return nil })
	return l, turn, &limitedRequests
}

// After a rate limit moves a request to the next entry and that entry
// answers, the session switches to that entry's model, and the turn's later
// requests go to it without asking the limited one again.
func TestTheSessionSwitchesToTheModelThatAnsweredAfterARateLimit(t *testing.T) {
	l, turn, limitedRequests := rateLimited(t)
	var switched []string
	turn.SwitchModel = func(_ context.Context, name string) error {
		switched = append(switched, name)
		return nil
	}
	_, err := l.Run(t.Context(), turn)
	require.NoError(t, err)
	require.Equal(t, int64(1), limitedRequests.Load())
	require.Equal(t, []string{recordedName}, switched)
}

// A subagent that falls back after a rate limit leaves the model of the
// session that started it alone.
func TestASubagentsFallbackDoesNotSwitchItsParent(t *testing.T) {
	l, parent, limitedRequests := rateLimited(t)
	parent.SwitchModel = func(_ context.Context, name string) error {
		t.Errorf("the parent was switched to %s", name)
		return nil
	}
	spawner, err := subagent.New(subagent.Options{Config: config.Subagents{MaxDepth: 1}})
	require.NoError(t, err)
	result, err := spawner.Run(t.Context(), subagent.Parent{Loop: l, Turn: parent}, subagent.Input{Prompt: ReadTurn.Prompt})
	require.NoError(t, err)
	require.Contains(t, result.Final, "7421")
	require.Equal(t, int64(1), limitedRequests.Load())
}
