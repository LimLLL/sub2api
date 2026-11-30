//go:build unit

package service

import (
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// runAnthropicConsoleTestProbe runs the real Claude connection test against a recording
// upstream and returns the outbound request and body.
func runAnthropicConsoleTestProbe(t *testing.T, account *Account) (*http.Request, []byte) {
	t.Helper()
	upstream := &anthropicHTTPUpstreamRecorder{resp: adaptiveCNAnthropicTestResponse()}
	svc := &AccountTestService{cfg: &config.Config{}, httpUpstream: upstream}
	c, rec := newTestContext()
	require.NoError(t, svc.testClaudeAccountConnection(c, account, "claude-haiku-4-5"))
	require.Contains(t, rec.Body.String(), `"success":true`)
	require.NotNil(t, upstream.lastReq)
	return upstream.lastReq, upstream.lastBody
}

func TestAnthropicConsoleTestProbe_OfficialAPIKeyDropsClaudeCodeFingerprint(t *testing.T) {
	for _, tt := range []struct{ name, baseURL string }{
		{"default base_url", ""},
		{"explicit official", "https://api.anthropic.com"},
		{"mixed case with trailing slash", "https://API.anthropic.com/"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			account := newAnthropicAPIKeyAccountForTest()
			account.Credentials["base_url"] = tt.baseURL

			req, body := runAnthropicConsoleTestProbe(t, account)

			require.Equal(t, "claude-haiku-4-5", gjson.GetBytes(body, "model").String())
			require.True(t, gjson.GetBytes(body, "stream").Bool())
			require.Equal(t, anthropicConsoleTestSystemPrompt, gjson.GetBytes(body, "system").String())
			require.False(t, gjson.GetBytes(body, "metadata").Exists())
			require.NotContains(t, string(body), claudeCodeSystemPrompt)

			require.Equal(t, anthropicConsoleTestUserAgent, req.Header.Get("User-Agent"))
			for key := range claude.DefaultHeaders() {
				if key != "User-Agent" {
					require.Empty(t, req.Header.Values(key), key)
				}
			}
			// Derived from APIKeyBetaHeader so upstream changes to that constant don't break the test.
			var wantBeta []string
			for _, token := range strings.Split(claude.APIKeyBetaHeader, ",") {
				if token != claude.BetaClaudeCode {
					wantBeta = append(wantBeta, token)
				}
			}
			require.Equal(t, strings.Join(wantBeta, ","), req.Header.Get("anthropic-beta"))
			require.Equal(t, "upstream-anthropic-key", getHeaderRaw(req.Header, "x-api-key"))
		})
	}
}

func TestAnthropicConsoleTestProbe_ThirdPartyBaseURLKeepsClaudeCodeProbe(t *testing.T) {
	account := newAnthropicAPIKeyAccountForTest()
	account.Credentials["base_url"] = "https://relay.example.com"

	req, body := runAnthropicConsoleTestProbe(t, account)

	require.Equal(t, claudeCodeSystemPrompt, gjson.GetBytes(body, "system.0.text").String())
	require.True(t, gjson.GetBytes(body, "metadata.user_id").Exists())
	for key, value := range claude.DefaultHeaders() {
		require.Equal(t, value, req.Header.Get(key), key)
	}
	require.Equal(t, claude.APIKeyBetaHeader, req.Header.Get("anthropic-beta"))
}

func TestAnthropicConsoleTestProbe_HeaderOverridesStillWin(t *testing.T) {
	account := newAnthropicAPIKeyAccountForTest()
	account.Credentials[credKeyHeaderOverrideEnabled] = true
	account.Credentials[credKeyHeaderOverrides] = map[string]any{
		"user-agent":     "admin-chosen-ua",
		"anthropic-beta": claude.BetaClaudeCode,
	}

	req, _ := runAnthropicConsoleTestProbe(t, account)

	require.Equal(t, "admin-chosen-ua", getHeaderRaw(req.Header, "user-agent"))
	require.Equal(t, claude.BetaClaudeCode, getHeaderRaw(req.Header, "anthropic-beta"))
}

func TestAnthropicConsoleTestProbe_OAuthUnchanged(t *testing.T) {
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	require.False(t, isAnthropicConsoleAPIKeyAccount(account))

	payload, err := createClaudeAccountTestPayload(account, "claude-haiku-4-5")
	require.NoError(t, err)
	require.Contains(t, payload, "metadata")
	system, ok := payload["system"].([]map[string]any)
	require.True(t, ok)
	require.Equal(t, claudeCodeSystemPrompt, system[0]["text"])

	h := http.Header{}
	for key, value := range claude.DefaultHeaders() {
		h.Set(key, value)
	}
	h.Set("anthropic-beta", claude.DefaultBetaHeader)
	applyAnthropicConsoleTestHeaders(h, account)
	for key, value := range claude.DefaultHeaders() {
		require.Equal(t, value, h.Get(key), key)
	}
	require.Equal(t, claude.DefaultBetaHeader, h.Get("anthropic-beta"))
}
