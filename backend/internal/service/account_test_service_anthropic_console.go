package service

// Connection-test probe for Anthropic Console API keys (official api.anthropic.com).
//
// The default Claude probe carries the full Claude Code fingerprint (system prompt,
// session-style metadata, CLI client headers, claude-code beta). Upstream issue #8525
// reports "credit balance is too low" for this identity while a standard Messages API
// request with the same key and model succeeds using API credits. Official-endpoint API
// keys therefore get a plain SDK-style probe; third-party relays keep the default probe
// because some of them only admit Claude Code traffic.

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
)

const (
	anthropicConsoleHost = "api.anthropic.com"
	// Must not mention Claude Code or a CLI: either may get the probe classified as Claude Code.
	anthropicConsoleTestSystemPrompt = "You are Claude, an AI assistant created by Anthropic."
	// Format used by the official Python SDK: "<ClientClass>/Python <version>".
	anthropicConsoleTestUserAgent = "Anthropic/Python 0.49.0"
)

// isAnthropicConsoleAPIKeyAccount reports whether the account is an Anthropic API-key
// account targeting the official endpoint; an empty base_url resolves to it via GetBaseURL.
func isAnthropicConsoleAPIKeyAccount(account *Account) bool {
	if account == nil || account.Platform != PlatformAnthropic || account.Type != AccountTypeAPIKey {
		return false
	}
	return isAnthropicConsoleBaseURL(account.GetBaseURL())
}

// isAnthropicConsoleBaseURL reports whether baseURL points at the official Anthropic API host
// (exact hostname match, case-insensitive; port and path are ignored).
func isAnthropicConsoleBaseURL(baseURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(parsed.Hostname(), anthropicConsoleHost)
}

// createClaudeAccountTestPayload builds the probe body for testClaudeAccountConnection.
// Console API keys reuse the default payload (keeping its per-model rules such as
// temperature) with the Claude Code system prompt and session metadata replaced.
func createClaudeAccountTestPayload(account *Account, modelID string) (map[string]any, error) {
	payload, err := createTestPayload(modelID)
	if err != nil || !isAnthropicConsoleAPIKeyAccount(account) {
		return payload, err
	}
	payload["system"] = anthropicConsoleTestSystemPrompt
	delete(payload, "metadata")
	return payload, nil
}

// applyAnthropicConsoleTestHeaders strips the Claude Code client fingerprint from a Console
// API-key probe: drops every claude.DefaultHeaders() entry (User-Agent, X-App: cli,
// X-Stainless-*, ...), sets an SDK-style User-Agent and removes the claude-code beta token.
// Call it before ApplyHeaderOverrides so explicit administrator overrides still win.
func applyAnthropicConsoleTestHeaders(h http.Header, account *Account) {
	if !isAnthropicConsoleAPIKeyAccount(account) {
		return
	}
	for key := range claude.DefaultHeaders() {
		h.Del(key)
	}
	h.Set("User-Agent", anthropicConsoleTestUserAgent)

	beta := stripBetaTokens(h.Get("anthropic-beta"), []string{claude.BetaClaudeCode})
	if beta == "" {
		h.Del("anthropic-beta")
		return
	}
	h.Set("anthropic-beta", beta)
}
