package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

func antigravityIdentitySeedFromAccount(account *Account) (seed string, accountID int64) {
	if account == nil {
		return "", 0
	}
	if persisted := strings.TrimSpace(account.GetExtraString(antigravity.ExtraKeyClientSeed)); persisted != "" {
		return persisted, account.ID
	}
	return strings.TrimSpace(account.GetExtraString(antigravity.ExtraKeyGoogleID)), account.ID
}

// resolveAntigravityOutboundHeaders loads the Antigravity client identity
// policy once and resolves both outbound User-Agent and X-Aicode-Account-Track
// from that single snapshot so concurrent hot toggles cannot emit a mixed pair.
func resolveAntigravityOutboundHeaders(account *Account, incomingUA, fallbackUA, incomingTrack string) (ua, track string) {
	seed, accountID := antigravityIdentitySeedFromAccount(account)
	return resolveAntigravityOutboundHeadersWithPolicy(
		domain.CurrentAntigravityClientIdentity(),
		seed,
		accountID,
		incomingUA,
		fallbackUA,
		incomingTrack,
	)
}

func resolveAntigravityOutboundHeadersWithPolicy(
	policy domain.AntigravityClientIdentity,
	seed string,
	accountID int64,
	incomingUA, fallbackUA, incomingTrack string,
) (ua, track string) {
	if policy.NormalizeEnabled {
		return antigravity.BuildNormalizedUserAgent(policy.ClientVersion, policy.ClientCL, seed, accountID),
			antigravity.DefaultAccountTrack
	}
	if trimmedUA := strings.TrimSpace(incomingUA); trimmedUA != "" && len(trimmedUA) <= antigravity.MaxClientUserAgentBytes && !antigravity.HasControlChar(trimmedUA) {
		ua = trimmedUA
	} else if trimmedFallback := strings.TrimSpace(fallbackUA); trimmedFallback != "" {
		ua = trimmedFallback
	} else {
		ua = antigravity.DefaultUserAgent
	}
	if trimmedTrack := strings.TrimSpace(incomingTrack); trimmedTrack != "" && len(trimmedTrack) <= antigravity.MaxAccountTrackBytes && !antigravity.HasControlChar(trimmedTrack) {
		track = trimmedTrack
	}
	return ua, track
}

// withAntigravityAccountUserAgent attaches the account's normalized outbound
// User-Agent to ctx for background Antigravity Cloud Code calls so onboarding,
// quota checks, and gateway traffic share one consistent fingerprint per account.
func withAntigravityAccountUserAgent(ctx context.Context, account *Account) context.Context {
	seed, accountID := antigravityIdentitySeedFromAccount(account)
	return withAntigravityIdentityUserAgent(ctx, seed, accountID)
}

func withAntigravityIdentityUserAgent(ctx context.Context, seed string, accountID int64) context.Context {
	policy := domain.CurrentAntigravityClientIdentity()
	if !policy.NormalizeEnabled {
		return ctx
	}
	ua := antigravity.BuildNormalizedUserAgent(policy.ClientVersion, policy.ClientCL, seed, accountID)
	return antigravity.WithRequestUserAgent(ctx, ua)
}

// resolveGrokOutboundIdentityOverride returns a non-nil IdentityOverride when
// Grok client identity normalization is enabled, or nil in passthrough mode.
func resolveGrokOutboundIdentityOverride() *grok.IdentityOverride {
	policy := domain.CurrentGrokClientIdentity()
	if !policy.NormalizeEnabled {
		return nil
	}
	norm := grok.NormalizedIdentity(policy.ClientIdentifier, policy.ClientVersion)
	return &norm
}

// withGrokNormalizedIdentity attaches the current configured Grok client
// identity to ctx for background OAuth/billing control-plane calls so they
// match gateway requests and stay hot-updatable when xAI bumps min version.
func withGrokNormalizedIdentity(ctx context.Context) context.Context {
	policy := domain.CurrentGrokClientIdentity()
	return grok.WithRequestIdentity(ctx, grok.NormalizedIdentity(policy.ClientIdentifier, policy.ClientVersion))
}
