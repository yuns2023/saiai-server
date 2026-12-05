package service

import "strings"

// BuyerModelRateMultipliers is the copy of ModelRateMultipliers shown to
// buyers: only multiples that can actually apply. It is empty (never nil) for
// hosted groups (applyUserBillingFactors never applies a model rate there),
// and it leaves out a rule whose every matching model is refused by a
// blocked_model_patterns entry. Admin views keep the full configuration.
func (g *Group) BuyerModelRateMultipliers() map[string]float64 {
	if g == nil || g.UsesHostedUsage() {
		return map[string]float64{}
	}
	out := make(map[string]float64, len(g.ModelRateMultipliers))
	for pattern, rate := range g.ModelRateMultipliers {
		if modelRateRuleFullyBlocked(pattern, g.BlockedModelPatterns) {
			continue
		}
		out[pattern] = rate
	}
	return out
}

// modelRateRuleFullyBlocked reports whether some blocked pattern provably
// covers every model the rate rule matches: the same pattern, or a blocked
// pattern with a single trailing * whose prefix starts the rule (the rule's
// prefix for "x-*", the model ID itself otherwise). Any other shape (a * in
// the middle, a partial overlap) is treated as not covered, so the multiple
// stays visible.
func modelRateRuleFullyBlocked(rule string, blocked []string) bool {
	rule = strings.ToLower(strings.TrimSpace(rule))
	if rule == "" {
		return false
	}
	ruleStem := strings.TrimSuffix(rule, "*")
	for _, raw := range blocked {
		b := strings.ToLower(strings.TrimSpace(raw))
		if b == "" {
			continue
		}
		if b == rule {
			return true
		}
		if strings.IndexByte(b, '*') == len(b)-1 && strings.HasPrefix(ruleStem, b[:len(b)-1]) {
			return true
		}
	}
	return false
}
