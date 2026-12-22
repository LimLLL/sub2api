//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const ccStripTestBody = `{"model":"claude-haiku-4-5","max_tokens":64,` +
	`"system":[` +
	`{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.321.abc; cc_entrypoint=cli; cch=00000;"},` +
	`{"type":"text","text":"You are Claude Code, Anthropic's official CLI for Claude.","cache_control":{"type":"ephemeral"}},` +
	`{"type":"text","text":"Keep answers short."}],` +
	`"metadata":{"user_id":"user_` + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef" + `_account__session_123e4567-e89b-12d3-a456-426614174000"},` +
	`"messages":[{"role":"user","content":"hi"}]}`

// ccStripTestContext builds an inbound request carrying a Claude Code client fingerprint.
func ccStripTestContext(t *testing.T, path string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	h := c.Request.Header
	h.Set("User-Agent", "claude-cli/2.1.321 (external, cli)")
	h.Set("X-App", "cli")
	h.Set("X-Stainless-Package-Version", "0.94.0")
	h.Set("X-Claude-Code-Session-Id", "123e4567-e89b-12d3-a456-426614174000")
	h.Set("Anthropic-Dangerous-Direct-Browser-Access", "true")
	h.Set("Anthropic-Beta", claude.BetaClaudeCode+","+claude.BetaInterleavedThinking)
	return c
}

func requireClaudeCodeHeadersStripped(t *testing.T, h http.Header) {
	t.Helper()
	require.Equal(t, "Anthropic/JS 0.94.0", getHeaderRaw(h, "user-agent"))
	require.Equal(t, claude.BetaInterleavedThinking, getHeaderRaw(h, "anthropic-beta"))
	for _, name := range []string{"x-app", "x-claude-code-session-id", "anthropic-dangerous-direct-browser-access"} {
		require.Empty(t, headerValuesAnyCase(h, name), name)
	}
	require.Equal(t, "0.94.0", getHeaderRaw(h, "x-stainless-package-version"))
}

func requireClaudeCodeBodyStripped(t *testing.T, body []byte) {
	t.Helper()
	system := gjson.GetBytes(body, "system").Array()
	require.Len(t, system, 2)
	require.Equal(t, "You are Claude, an AI assistant created by Anthropic.", system[0].Get("text").String())
	require.Equal(t, "ephemeral", system[0].Get("cache_control.type").String())
	require.Equal(t, "Keep answers short.", system[1].Get("text").String())
	require.False(t, gjson.GetBytes(body, "metadata").Exists())
	require.NotContains(t, string(body), claudeCodeBillingHeaderPrefix)
	require.NotContains(t, string(body), claudeCodeIdentityPhrase)
	require.Equal(t, "hi", gjson.GetBytes(body, "messages.0.content").String())
}

func TestShouldStripAnthropicConsoleClaudeCode_Scope(t *testing.T) {
	account := func(platform, accountType, baseURL string) *Account {
		return &Account{Platform: platform, Type: accountType, Credentials: map[string]any{"base_url": baseURL}}
	}
	cases := []struct {
		name    string
		account *Account
		want    bool
	}{
		{"console default base_url", account(PlatformAnthropic, AccountTypeAPIKey, ""), true},
		{"console explicit", account(PlatformAnthropic, AccountTypeAPIKey, "https://api.anthropic.com"), true},
		{"console mixed case with path", account(PlatformAnthropic, AccountTypeAPIKey, "https://API.Anthropic.com/v1"), true},
		{"console explicit port", account(PlatformAnthropic, AccountTypeAPIKey, "https://api.anthropic.com:443"), true},
		{"third-party relay", account(PlatformAnthropic, AccountTypeAPIKey, "https://relay.example.com"), false},
		{"lookalike host", account(PlatformAnthropic, AccountTypeAPIKey, "https://api.anthropic.com.example.com"), false},
		{"claude oauth", account(PlatformAnthropic, AccountTypeOAuth, ""), false},
		{"claude setup-token", account(PlatformAnthropic, AccountTypeSetupToken, ""), false},
		{"anthropic upstream type", account(PlatformAnthropic, AccountTypeUpstream, "https://api.anthropic.com"), false},
		{"bedrock", account(PlatformAnthropic, AccountTypeBedrock, ""), false},
		{"vertex service account", account(PlatformAnthropic, AccountTypeServiceAccount, ""), false},
		{"other platform api key", account(PlatformKimi, AccountTypeAPIKey, "https://api.anthropic.com"), false},
		{"openai api key", account(PlatformOpenAI, AccountTypeAPIKey, "https://api.anthropic.com"), false},
		{"nil account", nil, false},
	}

	t.Run("switch on", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "true")
		for _, tc := range cases {
			require.Equal(t, tc.want, shouldStripAnthropicConsoleClaudeCode(tc.account), tc.name)
			out, err := stripAnthropicConsoleClaudeCodeBody(tc.account, []byte(ccStripTestBody))
			require.NoError(t, err)
			h := ccStripTestContext(t, "/v1/messages").Request.Header.Clone()
			before := h.Clone()
			stripAnthropicConsoleClaudeCodeHeaders(h, tc.account)
			if tc.want {
				requireClaudeCodeBodyStripped(t, out)
				requireClaudeCodeHeadersStripped(t, h)
			} else {
				require.Equal(t, ccStripTestBody, string(out), tc.name)
				require.Equal(t, before, h, tc.name)
			}
		}
	})
	t.Run("switch off", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "")
		for _, tc := range cases {
			require.False(t, shouldStripAnthropicConsoleClaudeCode(tc.account), tc.name)
			out, err := stripAnthropicConsoleClaudeCodeBody(tc.account, []byte(ccStripTestBody))
			require.NoError(t, err)
			require.Equal(t, ccStripTestBody, string(out), tc.name)
			h := ccStripTestContext(t, "/v1/messages").Request.Header.Clone()
			before := h.Clone()
			stripAnthropicConsoleClaudeCodeHeaders(h, tc.account)
			require.Equal(t, before, h, tc.name)
		}
	})
	for _, value := range []string{"1", "true", "yes", "on", " TRUE "} {
		t.Run("enabled value "+value, func(t *testing.T) {
			t.Setenv(anthropicConsoleStripClaudeCodeEnv, value)
			require.True(t, shouldStripAnthropicConsoleClaudeCode(cases[0].account))
		})
	}
}

func TestStripClaudeCodeIdentityFromBody(t *testing.T) {
	t.Run("array system, does not mutate input", func(t *testing.T) {
		input := []byte(ccStripTestBody)
		original := append([]byte(nil), input...)
		out, err := stripClaudeCodeIdentityFromBody(input)
		require.NoError(t, err)
		requireClaudeCodeBodyStripped(t, out)
		require.True(t, bytes.Equal(original, input))
	})
	t.Run("string system", func(t *testing.T) {
		out, err := stripClaudeCodeIdentityFromBody([]byte(`{"system":"You are Claude Code, Anthropic's official CLI for Claude. Be brief."}`))
		require.NoError(t, err)
		require.Equal(t, "You are Claude, an AI assistant created by Anthropic. Be brief.", gjson.GetBytes(out, "system").String())
	})
	t.Run("Agent SDK identities", func(t *testing.T) {
		for _, identity := range []string{
			"You are a Claude agent, built on Anthropic's Claude Agent SDK.",
			"You are Claude Code, Anthropic's official CLI for Claude, running within the Claude Agent SDK.",
		} {
			out, err := stripClaudeCodeIdentityFromBody([]byte(`{"system":[{"type":"text","text":"` + identity + `"}]}`))
			require.NoError(t, err)
			require.Equal(t, "You are Claude, an AI assistant created by Anthropic.", gjson.GetBytes(out, "system.0.text").String())
		}
	})
	t.Run("non Claude Code user_id and prompts are kept", func(t *testing.T) {
		input := []byte(`{"system":[{"type":"text","text":"You are a helpful assistant."}],"metadata":{"user_id":"customer-42"}}`)
		out, err := stripClaudeCodeIdentityFromBody(input)
		require.NoError(t, err)
		require.Equal(t, string(input), string(out))
	})
	t.Run("string billing line preserves surrounding prompt", func(t *testing.T) {
		input := []byte(`{"system":"Keep answers short.\n  x-anthropic-billing-header: cc_version=2.1.321.abc;\r\nYou are Claude Code, Anthropic's official CLI for Claude.\n"}`)
		out, err := stripClaudeCodeIdentityFromBody(input)
		require.NoError(t, err)
		require.Equal(t, "Keep answers short.\nYou are Claude, an AI assistant created by Anthropic.\n", gjson.GetBytes(out, "system").String())
	})
	t.Run("mixed array block preserves prompt after billing line", func(t *testing.T) {
		input := []byte(`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.321.abc;\nKeep this instruction.","cache_control":{"type":"ephemeral"}}]}`)
		out, err := stripClaudeCodeIdentityFromBody(input)
		require.NoError(t, err)
		require.Equal(t, "Keep this instruction.", gjson.GetBytes(out, "system.0.text").String())
		require.Equal(t, "ephemeral", gjson.GetBytes(out, "system.0.cache_control.type").String())
	})
	t.Run("billing-only system is removed", func(t *testing.T) {
		for _, input := range []string{
			`{"system":"x-anthropic-billing-header: cc_version=2.1.321.abc;"}`,
			`{"system":[{"type":"text","text":"x-anthropic-billing-header: cc_version=2.1.321.abc;"}]}`,
		} {
			out, err := stripClaudeCodeIdentityFromBody([]byte(input))
			require.NoError(t, err)
			require.JSONEq(t, `{}`, string(out))
		}
	})
	t.Run("JSON metadata user_id preserves other metadata", func(t *testing.T) {
		input := []byte(`{"metadata":{"user_id":"{\"device_id\":\"client-id\",\"account_uuid\":\"\",\"session_id\":\"session-id\"}","other":"keep"}}`)
		out, err := stripClaudeCodeIdentityFromBody(input)
		require.NoError(t, err)
		require.JSONEq(t, `{"metadata":{"other":"keep"}}`, string(out))
	})
}

func TestAnthropicConsoleStrip_CompatibilitySystem(t *testing.T) {
	t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
	const system = "Keep answers short.\nx-anthropic-billing-header: cc_version=2.1.321.abc;\nYou are Claude Code, Anthropic's official CLI for Claude."
	for _, protocol := range []string{"responses", "chat_completions"} {
		t.Run(protocol, func(t *testing.T) {
			var responses *apicompat.ResponsesRequest
			if protocol == "responses" {
				responses = &apicompat.ResponsesRequest{
					Model:        "claude-haiku-4-5",
					Instructions: system,
					Input:        json.RawMessage(`[{"role":"user","content":"hi"}]`),
				}
			} else {
				encoded, err := json.Marshal(map[string]any{
					"model": "claude-haiku-4-5",
					"messages": []map[string]string{
						{"role": "system", "content": system},
						{"role": "user", "content": "hi"},
					},
				})
				require.NoError(t, err)
				var chat apicompat.ChatCompletionsRequest
				require.NoError(t, json.Unmarshal(encoded, &chat))
				responses, err = chatCompletionsToResponses(&config.Config{}, &chat)
				require.NoError(t, err)
			}
			anthropic, err := apicompat.ResponsesToAnthropicRequest(responses)
			require.NoError(t, err)
			body, err := json.Marshal(anthropic)
			require.NoError(t, err)
			svc := &GatewayService{cfg: &config.Config{}}
			_, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/responses"), newAnthropicAPIKeyAccountForTest(), body, "key", "apikey", "claude-haiku-4-5", true, false)
			require.NoError(t, err)
			// Assert the contract only, not apicompat's join format, so upstream changes there don't break this.
			require.NotContains(t, string(wireBody), claudeCodeBillingHeaderPrefix)
			require.NotContains(t, string(wireBody), claudeCodeIdentityPhrase)
			require.Contains(t, string(wireBody), "Keep answers short.")
			require.Contains(t, string(wireBody), "You are Claude, an AI assistant created by Anthropic.")
		})
	}
}

func TestAnthropicConsoleStrip_HeaderCasing(t *testing.T) {
	t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
	account := newAnthropicAPIKeyAccountForTest()
	h := http.Header{
		"uSeR-aGeNt":                  {"claude-cli/2.1.321 (external, cli)"},
		"x-Stainless-Package-Version": {"0.94.0"},
		"X-APP":                       {"cli"},
		"x-CLAUDE-code-SESSION-id":    {"session-id"},
		"ANTHROPIC-dangerous-direct-browser-access": {"true"},
		"aNtHrOpIc-BeTa": {claude.BetaClaudeCode, claude.BetaInterleavedThinking},
	}
	stripAnthropicConsoleClaudeCodeHeaders(h, account)
	require.Equal(t, "Anthropic/JS 0.94.0", getHeaderRaw(h, "user-agent"))
	require.Equal(t, claude.BetaInterleavedThinking, getHeaderRaw(h, "anthropic-beta"))
	for _, name := range anthropicConsoleStrippedHeaders {
		require.Empty(t, headerValuesAnyCase(h, name))
	}
	t.Run("no fabricated SDK version", func(t *testing.T) {
		h := http.Header{"User-Agent": {"claude-cli/2.1.321"}, "Anthropic-Beta": {claude.BetaClaudeCode}}
		stripAnthropicConsoleClaudeCodeHeaders(h, account)
		require.Equal(t, "Anthropic/JS", getHeaderRaw(h, "user-agent"))
		require.Empty(t, headerValuesAnyCase(h, "anthropic-beta"))
	})
}

func TestAnthropicConsoleStrip_BuildUpstreamRequest(t *testing.T) {
	svc := &GatewayService{cfg: &config.Config{}}

	t.Run("console api key with switch on", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
		account := newAnthropicAPIKeyAccountForTest()
		input := []byte(ccStripTestBody)
		c := ccStripTestContext(t, "/v1/messages")
		originalHeaders := c.Request.Header.Clone()
		req, wireBody, err := svc.buildUpstreamRequest(context.Background(), c, account, input, "upstream-anthropic-key", "apikey", "claude-haiku-4-5", false, false)
		require.NoError(t, err)
		requireClaudeCodeHeadersStripped(t, req.Header)
		requireClaudeCodeBodyStripped(t, wireBody)
		require.Equal(t, ccStripTestBody, string(input))
		require.Equal(t, originalHeaders, c.Request.Header)

		relay := newAnthropicAPIKeyAccountForTest()
		relay.Credentials["base_url"] = "https://relay.example.com"
		req, wireBody, err = svc.buildUpstreamRequest(context.Background(), c, relay, input, "relay-key", "apikey", "claude-haiku-4-5", false, false)
		require.NoError(t, err)
		require.Equal(t, ccStripTestBody, string(wireBody))
		require.Equal(t, "cli", getHeaderRaw(req.Header, "x-app"))
	})

	t.Run("switch off forwards Claude Code identity unchanged", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "")
		account := newAnthropicAPIKeyAccountForTest()
		req, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/messages"), account, []byte(ccStripTestBody), "upstream-anthropic-key", "apikey", "claude-haiku-4-5", false, false)
		require.NoError(t, err)
		require.Equal(t, "claude-cli/2.1.321 (external, cli)", getHeaderRaw(req.Header, "user-agent"))
		require.Contains(t, getHeaderRaw(req.Header, "anthropic-beta"), claude.BetaClaudeCode)
		require.Equal(t, "cli", getHeaderRaw(req.Header, "x-app"))
		require.Contains(t, string(wireBody), claudeCodeIdentityPhrase)
		require.Contains(t, string(wireBody), claudeCodeBillingHeaderPrefix)
	})

	t.Run("third-party relay keeps Claude Code identity", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
		account := newAnthropicAPIKeyAccountForTest()
		account.Credentials["base_url"] = "https://relay.example.com"
		req, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/messages"), account, []byte(ccStripTestBody), "upstream-anthropic-key", "apikey", "claude-haiku-4-5", false, false)
		require.NoError(t, err)
		require.Equal(t, "cli", getHeaderRaw(req.Header, "x-app"))
		require.Contains(t, string(wireBody), claudeCodeIdentityPhrase)
	})

	t.Run("admin header overrides still win", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
		account := newAnthropicAPIKeyAccountForTest()
		account.Credentials[credKeyHeaderOverrideEnabled] = true
		account.Credentials[credKeyHeaderOverrides] = map[string]any{
			"user-agent":     "admin-chosen-ua",
			"x-app":          "admin-chosen-app",
			"anthropic-beta": claude.BetaClaudeCode + "," + claude.BetaContextManagement,
		}
		body, err := sjson.SetBytes([]byte(ccStripTestBody), "context_management", map[string]any{"edits": []any{}})
		require.NoError(t, err)
		req, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/messages"), account, body, "upstream-anthropic-key", "apikey", "claude-haiku-4-5", false, false)
		require.NoError(t, err)
		require.Equal(t, "admin-chosen-ua", getHeaderRaw(req.Header, "user-agent"))
		require.Equal(t, "admin-chosen-app", getHeaderRaw(req.Header, "x-app"))
		require.Equal(t, claude.BetaClaudeCode+","+claude.BetaContextManagement, getHeaderRaw(req.Header, "anthropic-beta"))
		require.True(t, gjson.GetBytes(wireBody, "context_management").Exists())
	})
}

func TestAnthropicConsoleStrip_OtherBuilders(t *testing.T) {
	t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
	svc := &GatewayService{cfg: &config.Config{}}
	account := newAnthropicAPIKeyAccountForTest()

	t.Run("messages passthrough", func(t *testing.T) {
		req, wireBody, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), ccStripTestContext(t, "/v1/messages"), account, []byte(ccStripTestBody), "upstream-anthropic-key")
		require.NoError(t, err)
		requireClaudeCodeHeadersStripped(t, req.Header)
		requireClaudeCodeBodyStripped(t, wireBody)
	})

	t.Run("count_tokens", func(t *testing.T) {
		req, wireBody, err := svc.buildCountTokensRequest(context.Background(), ccStripTestContext(t, "/v1/messages/count_tokens"), account, []byte(ccStripTestBody), "upstream-anthropic-key", "apikey", "claude-haiku-4-5", false)
		require.NoError(t, err)
		requireClaudeCodeHeadersStripped(t, req.Header)
		requireClaudeCodeBodyStripped(t, wireBody)
	})

	t.Run("count_tokens passthrough", func(t *testing.T) {
		req, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), ccStripTestContext(t, "/v1/messages/count_tokens"), account, []byte(ccStripTestBody), "upstream-anthropic-key")
		require.NoError(t, err)
		requireClaudeCodeHeadersStripped(t, req.Header)
		wireBody, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		requireClaudeCodeBodyStripped(t, wireBody)
	})
}

func TestAnthropicConsoleStrip_OAuthHeadersUntouched(t *testing.T) {
	t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	h := ccStripTestContext(t, "/v1/messages").Request.Header.Clone()
	before := h.Clone()
	stripAnthropicConsoleClaudeCodeHeaders(h, account)
	require.Equal(t, before, h)
	out, err := stripAnthropicConsoleClaudeCodeBody(account, []byte(ccStripTestBody))
	require.NoError(t, err)
	require.Equal(t, ccStripTestBody, string(out))
	require.True(t, strings.HasPrefix(h.Get("User-Agent"), "claude-cli/"))
}

func TestStripClaudeCodeBetaGatedFields(t *testing.T) {
	t.Run("normalizes display, keeps the rest", func(t *testing.T) {
		input := []byte(`{"thinking":{"type":"adaptive","display":"full"},"safeguards":[{"type":"dangerous_tool_use"}],"output_config":{"effort":"high"}}`)
		out, err := stripClaudeCodeBetaGatedFields(input)
		require.NoError(t, err)
		require.JSONEq(t, `{"thinking":{"type":"adaptive","display":"summarized"},"safeguards":[{"type":"dangerous_tool_use"}],"output_config":{"effort":"high"}}`, string(out))
	})
	t.Run("valid display values are kept", func(t *testing.T) {
		for _, display := range []string{"summarized", "omitted"} {
			input := []byte(`{"thinking":{"type":"adaptive","display":"` + display + `"}}`)
			out, err := stripClaudeCodeBetaGatedFields(input)
			require.NoError(t, err)
			require.Equal(t, string(input), string(out))
		}
	})
	t.Run("no thinking means no display is added", func(t *testing.T) {
		input := []byte(`{"messages":[]}`)
		out, err := stripClaudeCodeBetaGatedFields(input)
		require.NoError(t, err)
		require.Equal(t, string(input), string(out))
	})
}

func TestAnthropicConsoleStrip_BetaGatedFieldsInBuilders(t *testing.T) {
	body, err := sjson.SetBytes([]byte(ccStripTestBody), "safeguards", []map[string]any{{"type": "dangerous_tool_use"}})
	require.NoError(t, err)
	body, err = sjson.SetBytes(body, "thinking", map[string]any{"type": "adaptive", "display": "full"})
	require.NoError(t, err)
	svc := &GatewayService{cfg: &config.Config{}}

	t.Run("switch on", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
		_, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/messages"), newAnthropicAPIKeyAccountForTest(), body, "upstream-anthropic-key", "apikey", "claude-haiku-4-5", true, false)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(wireBody, "safeguards").Exists())
		require.Equal(t, "summarized", gjson.GetBytes(wireBody, "thinking.display").String())
		require.Equal(t, "adaptive", gjson.GetBytes(wireBody, "thinking.type").String())

		req, err := svc.buildCountTokensRequestAnthropicAPIKeyPassthrough(context.Background(), ccStripTestContext(t, "/v1/messages/count_tokens"), newAnthropicAPIKeyAccountForTest(), body, "upstream-anthropic-key")
		require.NoError(t, err)
		ctBody, err := io.ReadAll(req.Body)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(ctBody, "safeguards").Exists())
		require.Equal(t, "adaptive", gjson.GetBytes(ctBody, "thinking.type").String())
		require.Equal(t, "summarized", gjson.GetBytes(ctBody, "thinking.display").String())

		_, ctBody, err = svc.buildCountTokensRequest(context.Background(), ccStripTestContext(t, "/v1/messages/count_tokens"), newAnthropicAPIKeyAccountForTest(), body, "upstream-anthropic-key", "apikey", "claude-haiku-4-5", true)
		require.NoError(t, err)
		require.False(t, gjson.GetBytes(ctBody, "safeguards").Exists())
		require.Equal(t, "adaptive", gjson.GetBytes(ctBody, "thinking.type").String())
		require.Equal(t, "summarized", gjson.GetBytes(ctBody, "thinking.display").String())
	})

	t.Run("switch off keeps display for the claude-code beta", func(t *testing.T) {
		t.Setenv(anthropicConsoleStripClaudeCodeEnv, "")
		_, wireBody, err := svc.buildUpstreamRequest(context.Background(), ccStripTestContext(t, "/v1/messages"), newAnthropicAPIKeyAccountForTest(), body, "upstream-anthropic-key", "apikey", "claude-haiku-4-5", true, false)
		require.NoError(t, err)
		require.Equal(t, "full", gjson.GetBytes(wireBody, "thinking.display").String())
	})
}
