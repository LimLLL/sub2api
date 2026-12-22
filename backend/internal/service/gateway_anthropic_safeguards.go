package service

import (
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// anthropicBetaDangerousToolUsePrefix matches every dated version of the beta that Claude Code
// auto mode sends together with the safeguards field, so a new date needs no change here.
const anthropicBetaDangerousToolUsePrefix = "dangerous-tool-use-"

// stripUnpairedSafeguards removes the safeguards field (auto mode's server-side safety check
// request) only when the final anthropic-beta header lacks its paired beta: the API answers an
// unpaired field with "safeguards: Extra inputs are not permitted". A paired field must reach the
// upstream, because without the resulting safeguard_results Claude Code 2.1.319+ behind a gateway
// refuses the actions that need the check. The pair does not depend on the claude-code beta.
func stripUnpairedSafeguards(body []byte, anthropicBetaHeader string) ([]byte, bool) {
	if !gjson.GetBytes(body, "safeguards").Exists() {
		return body, false
	}
	for _, token := range strings.Split(anthropicBetaHeader, ",") {
		if strings.HasPrefix(strings.TrimSpace(token), anthropicBetaDangerousToolUsePrefix) {
			return body, false
		}
	}
	// Cannot fail on a body gjson just read the field from; keep the original if it does.
	out, err := sjson.DeleteBytes(body, "safeguards")
	if err != nil {
		return body, false
	}
	return out, true
}
