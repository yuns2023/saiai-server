package service

import infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"

// Hosted plan kinds: the real plan an owner declares for a hosted account.
// It is a label shown to the owner and to administrators. Selling and routing
// use the market plan slug (MarketPlanForKind) chosen on the listing; buyers
// never see the kind.
const (
	// Anthropic / Claude
	HostedPlanKindPro          = "pro"
	HostedPlanKindTeamStandard = "team_standard"
	HostedPlanKindMax          = "max"
	HostedPlanKindTeamPremium  = "team_premium"
	HostedPlanKindUltra        = "ultra"

	// OpenAI / Codex
	HostedPlanKindCodexPlus = "codex_plus"
	HostedPlanKindCodexPro  = "codex_pro"
	HostedPlanKindCodexTeam = "codex_team"

	// Antigravity
	HostedPlanKindAgyStandard = "agy_standard"
	HostedPlanKindAgyPro      = "agy_pro"
	HostedPlanKindAgyUltra    = "agy_ultra"

	// Grok
	HostedPlanKindGrokPro   = "grok_pro"
	HostedPlanKindGrokHeavy = "grok_heavy"
)

// AccountPlanKindUpdate is the committed result of SetAccountPlanKind.
type AccountPlanKindUpdate struct {
	Platform string
	PlanKind *string
}

// ErrAccountPlanKindConflict: the account's kind changed since the caller
// read it (conditional update lost); reload and try again.
var ErrAccountPlanKindConflict = infraerrors.Conflict("ACCOUNT_PLAN_KIND_CONFLICT", "the account type changed meanwhile; reload and try again")

// SupportsHostedPlanKindPlatform reports whether platform supports an
// owner-declared hosted plan kind label.
func SupportsHostedPlanKindPlatform(platform string) bool {
	switch platform {
	case PlatformAnthropic, PlatformOpenAI, PlatformAntigravity, PlatformGrok:
		return true
	default:
		return false
	}
}

// HostedPlanKindsForPlatform returns the ordered list of allowed owner-declared
// plan kinds for platform (nil for unsupported platforms).
func HostedPlanKindsForPlatform(platform string) []string {
	switch platform {
	case PlatformAnthropic:
		return []string{
			HostedPlanKindPro,
			HostedPlanKindTeamStandard,
			HostedPlanKindMax,
			HostedPlanKindTeamPremium,
			HostedPlanKindUltra,
		}
	case PlatformOpenAI:
		return []string{
			HostedPlanKindCodexPlus,
			HostedPlanKindCodexPro,
			HostedPlanKindCodexTeam,
		}
	case PlatformAntigravity:
		return []string{
			HostedPlanKindAgyStandard,
			HostedPlanKindAgyPro,
			HostedPlanKindAgyUltra,
		}
	case PlatformGrok:
		return []string{
			HostedPlanKindGrokPro,
			HostedPlanKindGrokHeavy,
		}
	default:
		return nil
	}
}

// ValidHostedPlanKind reports whether kind is one of the five Claude kinds.
func ValidHostedPlanKind(kind string) bool {
	switch kind {
	case HostedPlanKindPro, HostedPlanKindTeamStandard, HostedPlanKindMax, HostedPlanKindTeamPremium, HostedPlanKindUltra:
		return true
	default:
		return false
	}
}

// ValidAnyHostedPlanKind reports whether kind is a valid declared plan kind
// for any supported hosted platform.
func ValidAnyHostedPlanKind(kind string) bool {
	return ValidHostedPlanKind(kind) ||
		ValidHostedPlanKindForPlatform(PlatformOpenAI, kind) ||
		ValidHostedPlanKindForPlatform(PlatformAntigravity, kind) ||
		ValidHostedPlanKindForPlatform(PlatformGrok, kind)
}

// ValidHostedPlanKindForPlatform reports whether kind is a valid declared plan
// kind for the given self-onboarding platform.
func ValidHostedPlanKindForPlatform(platform, kind string) bool {
	switch platform {
	case PlatformAnthropic:
		return ValidHostedPlanKind(kind)
	case PlatformOpenAI:
		switch kind {
		case HostedPlanKindCodexPlus, HostedPlanKindCodexPro, HostedPlanKindCodexTeam:
			return true
		}
	case PlatformAntigravity:
		switch kind {
		case HostedPlanKindAgyStandard, HostedPlanKindAgyPro, HostedPlanKindAgyUltra:
			return true
		}
	case PlatformGrok:
		switch kind {
		case HostedPlanKindGrokPro, HostedPlanKindGrokHeavy:
			return true
		}
	}
	return false
}

// MarketPlanForKind maps a kind to the market plan slug it sells under:
// Claude: Pro / Team Standard → pro, Max / Team Premium → max, Ultra → ultra;
// Codex / Antigravity / Grok: 1-to-1 slug mapping.
// "" for an unknown kind.
func MarketPlanForKind(kind string) string {
	switch kind {
	case HostedPlanKindPro, HostedPlanKindTeamStandard:
		return "pro"
	case HostedPlanKindMax, HostedPlanKindTeamPremium:
		return "max"
	case HostedPlanKindUltra:
		return "ultra"
	case HostedPlanKindCodexPlus:
		return "codex_plus"
	case HostedPlanKindCodexPro:
		return "codex_pro"
	case HostedPlanKindCodexTeam:
		return "codex_team"
	case HostedPlanKindAgyStandard:
		return "agy_standard"
	case HostedPlanKindAgyPro:
		return "agy_pro"
	case HostedPlanKindAgyUltra:
		return "agy_ultra"
	case HostedPlanKindGrokPro:
		return "grok_pro"
	case HostedPlanKindGrokHeavy:
		return "grok_heavy"
	default:
		return ""
	}
}
