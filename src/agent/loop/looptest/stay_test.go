package looptest

import (
	"context"
	"errors"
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

	acp "github.com/gfx-labs/go-acp"
	"github.com/gfx-labs/towa/src/agent/loop"
	"github.com/gfx-labs/towa/src/auth"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/provider/chat"
	"github.com/gfx-labs/towa/src/provider/providertest"
	"github.com/gfx-labs/towa/src/provider/router"
	"github.com/gfx-labs/towa/src/store/dir"
	"github.com/gfx-labs/towa/src/support/httpclient"
)

// After a rate limit moves a request to the next entry and that entry
// answers, the turn's later requests, and the next router on the same
// Stay, go to that entry without asking the limited one again.
func TestARateLimitedEntryIsLeftAfterTheFallbackAnswers(t *testing.T) {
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
	var stay router.Stay
	chain := []router.Entry{
		{Provider: limitedClient, ProviderID: "limited", Account: Account, Model: "limited-model"},
		{Provider: recorded, ProviderID: ProviderID, Account: Account, Model: ReadTurn.Model},
	}
	newRouter := func() *router.Router {
		routed, err := router.New(router.Options{Chain: chain, Auth: source, Retry: cfg.Limits.Retry, Rand: rand.Float64, Stay: &stay})
		require.NoError(t, err)
		return routed
	}

	st, err := dir.New(dir.Options{Root: t.TempDir(), Compression: dir.CompressionNone})
	require.NoError(t, err)
	opts, err := loopOptions(ReadTurn, cfg, newRouter(), st)
	require.NoError(t, err)
	l, err := loop.New(opts)
	require.NoError(t, err)
	cwd := t.TempDir()
	for name, text := range ReadTurn.Files {
		require.NoError(t, os.WriteFile(filepath.Join(cwd, name), []byte(text), 0o600))
	}
	f := &Fixture{Cwd: cwd, scenario: ReadTurn}
	_, err = l.Run(t.Context(), f.Turn(acp.SessionId(uuid.NewV7().String()), func(context.Context, acp.SessionUpdate) error { return nil }))
	require.NoError(t, err)
	require.Equal(t, int64(1), limitedRequests.Load())

	// A later turn's router starts at the entry that answered. Both
	// recordings are used, so its request fails there, and that failure is
	// not one that moves on to the limited entry.
	var last error
	for _, err := range newRouter().Stream(t.Context(), provider.Request{}) {
		last = err
	}
	failed, ok := errors.AsType[*router.Failed](last)
	require.True(t, ok, "%v", last)
	require.Equal(t, ProviderID, failed.Entry.ProviderID)
	require.Equal(t, int64(1), limitedRequests.Load())
}
