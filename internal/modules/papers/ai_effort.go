package papers

import "strings"

// Empty preserves the provider's default. Never silently drop an explicitly
// selected effort to obtain a successful response with different semantics.
func paperAIValidEffort(effort string) bool {
	switch effort {
	case "", "low", "medium", "high", "xhigh":
		return true
	}
	return false
}
func paperAISupportsEffort(model string) bool {
	return paperAINewChatModel.MatchString(model) || strings.Contains(strings.ToLower(model), "codex")
}
