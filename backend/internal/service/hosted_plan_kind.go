package service

import infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

// Claude plan kinds: the real plan an owner declares for a hosted account.
// A setup-token has inference scope only, so the kind cannot be verified: it
// is a label shown to the owner and to administrators. Selling and routing
// use the market plan slug (MarketPlanForKind) chosen on the listing; buyers
// never see the kind.
const (
	HostedPlanKindPro          = "pro"
	HostedPlanKindTeamStandard = "team_standard"
	HostedPlanKindMax          = "max"
	HostedPlanKindTeamPremium  = "team_premium"
	HostedPlanKindUltra        = "ultra"
)

// ErrAccountPlanKindConflict: the account's kind changed since the caller
// read it (conditional update lost); reload and try again.
var ErrAccountPlanKindConflict = infraerrors.Conflict("ACCOUNT_PLAN_KIND_CONFLICT", "the account type changed meanwhile; reload and try again")

// ValidHostedPlanKind reports whether kind is one of the five kinds.
func ValidHostedPlanKind(kind string) bool {
	return MarketPlanForKind(kind) != ""
}

// MarketPlanForKind maps a kind to the market plan slug it sells under:
// Pro and Team Standard → pro, Max and Team Premium → max, Ultra → ultra.
// "" for an unknown kind.
func MarketPlanForKind(kind string) string {
	switch kind {
	case HostedPlanKindPro, HostedPlanKindTeamStandard:
		return "pro"
	case HostedPlanKindMax, HostedPlanKindTeamPremium:
		return "max"
	case HostedPlanKindUltra:
		return "ultra"
	default:
		return ""
	}
}
