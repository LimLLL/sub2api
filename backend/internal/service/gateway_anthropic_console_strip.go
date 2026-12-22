package service

// Opt-in removal of the Claude Code client identity from requests forwarded to Anthropic
// Console API keys (official api.anthropic.com).
//
// Users report "credit balance is too low" for requests carrying the Claude Code
// identity while ordinary Messages API requests using the same API credits succeed.
// Upstream issue #8525 isolates the claude-code beta, the CLI User-Agent + X-App
// and the identity system prompt as triggers; the billing-header system block and the
// Claude Code formatted metadata.user_id are stripped as well, plus body fields that are only
// valid alongside the claude-code beta. The result is an ordinary Messages API request
// against the same credits.
//
// Scope is deliberately narrow: Anthropic platform + API-key type + official host, and only
// while the env switch is on. OAuth / setup-token / Bedrock / Vertex / third-party relays /
// every other platform are never touched.

import (
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// anthropicConsoleStripClaudeCodeEnv enables the stripping when set to 1/true/yes/on.
// The switch defaults to off; no persisted account settings are changed.
const anthropicConsoleStripClaudeCodeEnv = "SUB2API_ANTHROPIC_CONSOLE_STRIP_CLAUDE_CODE"

const (
	claudeCodeIdentityPhrase = "Claude Code, Anthropic's official CLI for Claude"
	// Agent SDK clients (including `claude -p`) use this identity instead; on its own it
	// triggers the same "credit balance is too low" rejection.
	claudeAgentSDKIdentityPhrase = "a Claude agent, built on Anthropic's Claude Agent SDK"
	claudeAgentSDKSuffix         = ", running within the Claude Agent SDK"
	neutralClaudeIdentityPhrase  = "Claude, an AI assistant created by Anthropic"
	// Claude Code is built on the official TypeScript SDK, whose User-Agent is
	// "Anthropic/JS <version>"; this keeps the UA consistent with the X-Stainless-* headers.
	anthropicJSSDKUserAgentPrefix = "Anthropic/JS "
)

var claudeCodeIdentityReplacer = strings.NewReplacer(
	claudeCodeIdentityPhrase+claudeAgentSDKSuffix, neutralClaudeIdentityPhrase,
	claudeCodeIdentityPhrase, neutralClaudeIdentityPhrase,
	claudeAgentSDKIdentityPhrase, neutralClaudeIdentityPhrase,
)

// anthropicConsoleStrippedHeaders are the client identity headers removed by this opt-in rule.
var anthropicConsoleStrippedHeaders = []string{
	"x-app",
	"x-claude-code-session-id",
	"anthropic-dangerous-direct-browser-access",
}

var anthropicConsoleStripLogOnce sync.Once

// shouldStripAnthropicConsoleClaudeCode reports whether requests for this account get the
// Claude Code identity removed. The base URL check mirrors the forwarding target
// (getAnthropicGatewayBaseURL; empty means the built-in official URL).
func shouldStripAnthropicConsoleClaudeCode(account *Account) bool {
	if account == nil || account.Platform != PlatformAnthropic || account.Type != AccountTypeAPIKey {
		return false
	}
	if !parseDebugEnvBool(os.Getenv(anthropicConsoleStripClaudeCodeEnv)) {
		return false
	}
	if !isOfficialAnthropicAPIBaseURL(getAnthropicGatewayBaseURL(account)) {
		return false
	}
	anthropicConsoleStripLogOnce.Do(func() {
		logger.LegacyPrintf("service.gateway", "[AnthropicConsole] %s is on: stripping Claude Code identity from official API-key requests", anthropicConsoleStripClaudeCodeEnv)
	})
	return true
}

// stripAnthropicConsoleClaudeCodeBody returns body without the Claude Code identity for eligible
// accounts and body unchanged otherwise. The input slice is not modified, so callers may keep
// using the original body for retries.
func stripAnthropicConsoleClaudeCodeBody(account *Account, body []byte) ([]byte, error) {
	if !shouldStripAnthropicConsoleClaudeCode(account) {
		return body, nil
	}
	return stripClaudeCodeIdentityFromBody(body)
}

// stripClaudeCodeIdentityFromBody drops the x-anthropic-billing-header system block, rewrites the
// identity sentence in the remaining system text (the rest of the prompt is kept) and removes a
// metadata.user_id that is in Claude Code's format. Other user_id values are left alone.
func stripClaudeCodeIdentityFromBody(body []byte) ([]byte, error) {
	out := body
	var err error
	system := gjson.GetBytes(out, "system")
	switch {
	case system.Type == gjson.String:
		if text := neutralizeClaudeCodeIdentity(system.String()); text != system.String() {
			if strings.TrimSpace(text) == "" {
				out, err = sjson.DeleteBytes(out, "system")
			} else {
				out, err = sjson.SetBytes(out, "system", text)
			}
			if err != nil {
				return nil, fmt.Errorf("strip Anthropic Console system identity: %w", err)
			}
		}
	case system.IsArray():
		blocks := system.Array()
		removed := false
		// Reverse order keeps the remaining indexes valid while deleting.
		for i := len(blocks) - 1; i >= 0; i-- {
			text := blocks[i].Get("text")
			if text.Type != gjson.String {
				continue
			}
			path := "system." + strconv.Itoa(i)
			neutral := neutralizeClaudeCodeIdentity(text.String())
			if neutral == text.String() {
				continue
			}
			if strings.TrimSpace(neutral) == "" {
				out, err = sjson.DeleteBytes(out, path)
				removed = true
			} else {
				out, err = sjson.SetBytes(out, path+".text", neutral)
			}
			if err != nil {
				return nil, fmt.Errorf("strip Anthropic Console %s identity: %w", path, err)
			}
		}
		if removed && len(gjson.GetBytes(out, "system").Array()) == 0 {
			out, err = sjson.DeleteBytes(out, "system")
			if err != nil {
				return nil, fmt.Errorf("remove empty Anthropic Console system: %w", err)
			}
		}
	}

	if userID := gjson.GetBytes(out, "metadata.user_id"); userID.Type == gjson.String && ParseMetadataUserID(userID.String()) != nil {
		out, err = sjson.DeleteBytes(out, "metadata.user_id")
		if err != nil {
			return nil, fmt.Errorf("strip Anthropic Console metadata.user_id: %w", err)
		}
		if metadata := gjson.GetBytes(out, "metadata"); metadata.IsObject() && len(metadata.Map()) == 0 {
			out, err = sjson.DeleteBytes(out, "metadata")
			if err != nil {
				return nil, fmt.Errorf("remove empty Anthropic Console metadata: %w", err)
			}
		}
	}
	return stripClaudeCodeBetaGatedFields(out)
}

// stripClaudeCodeBetaGatedFields removes body fields that the API only accepts together with the
// claude-code beta token this rule strips; leaving them in produces a schema 400:
//   - thinking.display: only "summarized" / "omitted" are valid without the beta; other values
//     become "summarized" so thinking stays visible to the client.
//
// safeguards is not one of them: it pairs with its own beta, see stripUnpairedSafeguards.
func stripClaudeCodeBetaGatedFields(body []byte) ([]byte, error) {
	out := body
	var err error
	if display := gjson.GetBytes(out, "thinking.display"); display.Exists() &&
		(display.Type != gjson.String || (display.Str != "summarized" && display.Str != "omitted")) {
		if out, err = sjson.SetBytes(out, "thinking.display", "summarized"); err != nil {
			return nil, fmt.Errorf("normalize Anthropic Console thinking.display: %w", err)
		}
	}
	return out, nil
}

// neutralizeClaudeCodeIdentity also handles billing lines in string system prompts:
// Responses and Chat Completions compatibility conversion joins system text into a string.
// Keep every other line, including its whitespace, in the original order.
func neutralizeClaudeCodeIdentity(text string) string {
	if strings.Contains(text, claudeCodeBillingHeaderPrefix) {
		var kept strings.Builder
		for _, line := range strings.SplitAfter(text, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(line), claudeCodeBillingHeaderPrefix+":") {
				_, _ = kept.WriteString(line) // strings.Builder writes never fail
			}
		}
		text = kept.String()
	}
	return claudeCodeIdentityReplacer.Replace(text)
}

// stripAnthropicConsoleClaudeCodeHeaders removes Claude Code client markers from the outbound
// headers of eligible accounts: Claude Code-only headers, the claude-cli User-Agent (replaced
// with the TypeScript SDK format) and the claude-code beta token. Call it right before
// ApplyHeaderOverrides so explicit administrator overrides still win.
func stripAnthropicConsoleClaudeCodeHeaders(h http.Header, account *Account) {
	if h == nil || !shouldStripAnthropicConsoleClaudeCode(account) {
		return
	}
	for _, name := range anthropicConsoleStrippedHeaders {
		deleteHeaderAnyCase(h, name)
	}

	for _, userAgent := range headerValuesAnyCase(h, "user-agent") {
		if !claudeCodeUAPattern.MatchString(strings.TrimSpace(userAgent)) {
			continue
		}
		version := strings.TrimSpace(strings.Join(headerValuesAnyCase(h, "x-stainless-package-version"), " "))
		deleteHeaderAnyCase(h, "user-agent")
		// Without a package-version header, do not invent an SDK version.
		setHeaderRaw(h, resolveWireCasing("user-agent"), strings.TrimSpace(anthropicJSSDKUserAgentPrefix+version))
		break
	}

	betaValues := headerValuesAnyCase(h, "anthropic-beta")
	if len(betaValues) == 0 {
		return
	}
	beta := strings.Join(betaValues, ",")
	stripped := stripBetaTokens(beta, []string{claude.BetaClaudeCode})
	if stripped == beta {
		return
	}
	deleteHeaderAnyCase(h, "anthropic-beta")
	if stripped != "" {
		setHeaderRaw(h, resolveWireCasing("anthropic-beta"), stripped)
	}
}

// deleteHeaderAnyCase removes every key matching name case-insensitively: passthrough keeps
// client or wire casing, which canonical Header.Del does not reach.
func deleteHeaderAnyCase(h http.Header, name string) {
	for key := range h {
		if strings.EqualFold(key, name) {
			delete(h, key)
		}
	}
}

func headerValuesAnyCase(h http.Header, name string) []string {
	var values []string
	for key, vals := range h {
		if strings.EqualFold(key, name) {
			values = append(values, vals...)
		}
	}
	return values
}
