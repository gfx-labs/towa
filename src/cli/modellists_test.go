package cli

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/auth"
	"github.com/gfx-labs/towa/src/config"
	"github.com/gfx-labs/towa/src/config/configtest"
	"github.com/gfx-labs/towa/src/provider/anthropic"
	"github.com/gfx-labs/towa/src/provider/models"
	"github.com/gfx-labs/towa/src/provider/providertest"
	"github.com/gfx-labs/towa/src/support/httpclient"
	"github.com/gfx-labs/towa/src/support/telemetry"
)

// When an account's model list fails to load while a fallback account succeeds,
// startup records the failed account as unavailable, fetches each account at
// most once per refresh, and registers the surviving fallback chain.
func TestUnlistedModelsSkipsUnavailableAccountsAndDeduplicatesFetches(t *testing.T) {
	replay := providertest.Replay(
		t,
		filepath.Join("..", "provider", "anthropic", "testdata", "oauth_models.json"),
		providertest.IgnoreHeader("X-Client-Request-Id", "User-Agent"),
	)
	healthyAuth := "Bearer " + auth.PlaceholderToken("claude-3")

	var mu sync.Mutex
	fetches := map[string]int{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		mu.Lock()
		fetches[token]++
		mu.Unlock()
		if token == healthyAuth {
			replay.Config.Handler.ServeHTTP(w, r)
			return
		}
		http.Error(w, `{"error":"credential_unavailable"}`, http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)

	loaded, err := configtest.Load(config.Sources{})
	require.NoError(t, err)
	cfg := loaded.Config
	cfg.Accounts = []config.Account{
		{ID: "claude-1", Provider: config.ProviderClaude, Kind: config.AccountProxiedOAuth},
		{ID: "claude-2", Provider: config.ProviderClaude, Kind: config.AccountProxiedOAuth},
		{ID: "claude-3", Provider: config.ProviderClaude, Kind: config.AccountProxiedOAuth},
		{ID: "api", Provider: config.ProviderCodex, Kind: config.AccountAPIKey, APIKeyEnv: "TEST_OPENAI_KEY"},
	}
	cfg.Models = []string{
		"claude:claude-1/claude-opus-5-5",
		"claude:claude-1/claude-haiku-4-5",
		"claude:claude-2/claude-opus-5-5",
		"claude:claude-3/claude-opus-5-5",
		"codex:api/gpt-6.1-sol",
	}

	home := t.TempDir()
	host := Host{
		Stdout:  io.Discard,
		Stderr:  io.Discard,
		Environ: []string{"HOME=" + home, "XDG_STATE_HOME=" + filepath.Join(home, "state"), "TEST_OPENAI_KEY=placeholder"},
	}
	tel, err := telemetry.Start(t.Context(), cfg.Telemetry, version(), io.Discard)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, tel.Shutdown(context.Background())) })

	client := httpclient.New()
	providers, err := NewProviders(t.Context(), cfg, host, client)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, providers.Close()) })
	claude, err := anthropic.New(anthropic.Config{
		HTTPClient: client, Version: version(), BaseURL: server.URL,
		Provider: anthropic.Provider, ErrorBodyBytes: anthropic.DefaultErrorBodyBytes,
	})
	require.NoError(t, err)
	providers.clients[config.ProviderClaude] = claude

	g := &generation{
		runtimeFactory: &runtimeFactory{host: host, tel: tel, client: client},
		cfg:            cfg,
		providers:      providers,
	}
	g.unlisted, err = g.unlistedModels(t.Context(), time.Now())
	require.NoError(t, err)

	// Each failing account was fetched once even though two models use claude-1.
	mu.Lock()
	gotFetches := map[string]int{
		"claude-1": fetches["Bearer "+auth.PlaceholderToken("claude-1")],
		"claude-2": fetches["Bearer "+auth.PlaceholderToken("claude-2")],
		"claude-3": fetches["Bearer "+auth.PlaceholderToken("claude-3")],
	}
	mu.Unlock()
	require.Equal(t, map[string]int{"claude-1": 1, "claude-2": 1, "claude-3": 1}, gotFetches)

	// Only failed lister accounts are marked unavailable (not healthy accounts
	// and not accounts whose endpoint returns ErrNoModelList).
	require.True(t, g.unlisted.Unavailable["claude:claude-1"])
	require.True(t, g.unlisted.Unavailable["claude:claude-2"])
	require.False(t, g.unlisted.Unavailable["claude:claude-3"])
	require.False(t, g.unlisted.Unavailable["codex:api"])

	// Startup model registration succeeds and resolves to the surviving entries.
	_, err = modelRegistry(g, tel)
	require.NoError(t, err)
	selected, err := models.Select(cfg.Models, g.unlisted, "")
	require.NoError(t, err)
	require.Len(t, selected.Entries, 2)
	require.Equal(t, "claude:claude-3/claude-opus-5-5", selected.Entries[0].String())
	require.Equal(t, "codex:api/gpt-6.1-sol", selected.Entries[1].String())
}
