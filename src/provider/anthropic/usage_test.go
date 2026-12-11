package anthropic_test

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/gfx-labs/towa/src/auth"
	"github.com/gfx-labs/towa/src/provider"
	"github.com/gfx-labs/towa/src/provider/anthropic"
	"github.com/gfx-labs/towa/src/provider/providertest"
	"github.com/gfx-labs/towa/src/support/httpclient"
)

// The usage of a subscription login, recorded on 2026-11-12: a weekly
// window in use, a limit of one model, and no five hour window. Its
// profile, with the login's email, was recorded on 2026-12-10.
func TestUsageReadsTheSubscriptionsLimits(t *testing.T) {
	paths := map[string]string{
		"/api/oauth/usage":   filepath.Join("testdata", "oauth_usage.json"),
		"/api/oauth/profile": filepath.Join("testdata", "oauth_profile.json"),
	}
	cred := auth.Credential{Account: "recorded", Scheme: auth.SchemeOAuth, Token: providertest.Redacted}
	httpClient := httpclient.New()
	var baseURL string
	if os.Getenv(recordEnv) != "" {
		cred.Token = os.Getenv("TOWA_CLAUDE_OAUTH_TOKEN")
		if cred.Token == "" {
			t.Skip("the credential is not in the environment")
		}
		// The profile names the user: TOWA_CLAUDE_REDACT lists, separated by
		// commas, what else must not reach the recording.
		secrets := append([]string{cred.Token}, strings.Split(os.Getenv("TOWA_CLAUDE_REDACT"), ",")...)
		recorders := map[string]http.RoundTripper{}
		for endpoint, path := range paths {
			recorders[endpoint] = &providertest.Recorder{Next: httpClient.Transport, Path: path, Secrets: secrets}
		}
		httpClient.Transport = byPath(recorders)
	} else {
		mux := http.NewServeMux()
		for endpoint, path := range paths {
			if _, err := providertest.Load(path); errors.Is(err, fs.ErrNotExist) {
				t.Skipf("%s has not been recorded", path)
			}
			mux.Handle(endpoint, providertest.Replay(t, path, providertest.IgnoreHeader("X-Client-Request-Id")).Config.Handler)
		}
		server := httptest.NewServer(mux)
		t.Cleanup(server.Close)
		baseURL = server.URL
	}
	client, err := anthropic.New(anthropic.Config{HTTPClient: httpClient, Version: version, BaseURL: baseURL})
	require.NoError(t, err)

	usage, err := client.Usage(t.Context(), cred)
	require.NoError(t, err)
	require.Empty(t, usage.Plan)
	require.NotEmpty(t, usage.Email)
	require.Len(t, usage.Limits, 2)
	require.Equal(t, "seven_day", usage.Limits[0].Name)
	require.Equal(t, "weekly_scoped Fable", usage.Limits[1].Name)
	for _, limit := range usage.Limits {
		require.GreaterOrEqual(t, limit.UsedPercent, 0.0)
		require.LessOrEqual(t, limit.UsedPercent, 100.0)
		require.False(t, limit.ResetsAt.IsZero())
	}

	// An API key has no subscription, and no request is sent for one.
	_, err = client.Usage(t.Context(), auth.Credential{Account: "key", Scheme: auth.SchemeAPIKey, Token: "k"})
	require.ErrorIs(t, err, provider.ErrNoUsage)
}

// byPath sends each request to the round tripper for its URL path.
type byPath map[string]http.RoundTripper

func (b byPath) RoundTrip(req *http.Request) (*http.Response, error) {
	next, ok := b[req.URL.Path]
	if !ok {
		return nil, fmt.Errorf("no recorder for %s", req.URL.Path)
	}
	return next.RoundTrip(req)
}
