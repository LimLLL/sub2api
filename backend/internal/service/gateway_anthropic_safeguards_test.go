//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/claude"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

func TestStripUnpairedSafeguards(t *testing.T) {
	const body = `{"safeguards":[{"type":"dangerous_tool_use"}],"stream":true}`
	for _, tc := range []struct {
		name, beta string
		keep       bool
	}{
		{"paired", "effort-2025-11-24, dangerous-tool-use-2026-09-03", true},
		{"paired with a later version", "dangerous-tool-use-2027-01-01", true},
		{"claude-code beta alone is not the pair", claude.BetaClaudeCode, false},
		{"no beta", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, changed := stripUnpairedSafeguards([]byte(body), tc.beta)
			require.Equal(t, !tc.keep, changed)
			require.Equal(t, tc.keep, gjson.GetBytes(out, "safeguards").Exists())
			require.True(t, gjson.GetBytes(out, "stream").Bool())
		})
	}
}

// Auto mode on a stripped Console account needs the pair to arrive while the claude-code beta does not.
func TestAnthropicConsoleStrip_KeepsAutoModeServerCheck(t *testing.T) {
	t.Setenv(anthropicConsoleStripClaudeCodeEnv, "1")
	const dangerousToolUse = "dangerous-tool-use-2026-09-03"
	body, err := sjson.SetBytes([]byte(ccStripTestBody), "safeguards", []map[string]any{{"type": "dangerous_tool_use"}})
	require.NoError(t, err)
	svc := &GatewayService{cfg: &config.Config{}}
	account := newAnthropicAPIKeyAccountForTest()
	c := ccStripTestContext(t, "/v1/messages")
	c.Request.Header.Set("Anthropic-Beta", claude.BetaClaudeCode+","+dangerousToolUse)

	req, wireBody, err := svc.buildUpstreamRequest(context.Background(), c, account, body, "key", "apikey", "claude-haiku-4-5", true, false)
	require.NoError(t, err)
	require.Equal(t, dangerousToolUse, getHeaderRaw(req.Header, "anthropic-beta"))
	require.Equal(t, "dangerous_tool_use", gjson.GetBytes(wireBody, "safeguards.0.type").String())

	req, wireBody, err = svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(context.Background(), c, account, body, "key")
	require.NoError(t, err)
	require.Equal(t, dangerousToolUse, getHeaderRaw(req.Header, "anthropic-beta"))
	require.Equal(t, "dangerous_tool_use", gjson.GetBytes(wireBody, "safeguards.0.type").String())
}
