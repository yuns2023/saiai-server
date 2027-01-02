package service

import (
	"context"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/grok"
)

func antigravityIdentityFromAccount(account *Account) (googleID string, accountID int64) {
	if account == nil {
		return "", 0
	}
	return strings.TrimSpace(account.GetExtraString(antigravity.ExtraKeyGoogleID)), account.ID
}

// resolveAntigravityOutboundUserAgent resolves the User-Agent sent upstream
// for an Antigravity gateway request. When normalization is enabled (default),
// it returns an account-pinned official CLI User-Agent (deterministic OS/Arch
// paired with the configured version/cl). When disabled, it preserves the
// sanitized inbound User-Agent with fallbackUA as fallback.
func resolveAntigravityOutboundUserAgent(account *Account, incomingUA, fallbackUA string) string {
	googleID, accountID := antigravityIdentityFromAccount(account)
	return resolveAntigravityOutboundUserAgentForIdentity(googleID, accountID, incomingUA, fallbackUA)
}

func resolveAntigravityOutboundUserAgentForIdentity(googleID string, accountID int64, incomingUA, fallbackUA string) string {
	policy := domain.CurrentAntigravityClientIdentity()
	if policy.NormalizeEnabled {
		return antigravity.BuildNormalizedUserAgent(policy.ClientVersion, policy.ClientCL, googleID, accountID)
	}
	if trimmedUA := strings.TrimSpace(incomingUA); trimmedUA != "" && len(trimmedUA) <= antigravity.MaxClientUserAgentBytes && !antigravity.HasControlChar(trimmedUA) {
		return trimmedUA
	}
	if trimmedFallback := strings.TrimSpace(fallbackUA); trimmedFallback != "" {
		return trimmedFallback
	}
	return antigravity.DefaultUserAgent
}

// resolveAntigravityOutboundAccountTrack resolves X-Aicode-Account-Track. When
// normalization is enabled it aligns gateway traffic with background Cloud Code
// calls ("consumer"); when disabled it forwards the sanitized inbound header.
func resolveAntigravityOutboundAccountTrack(incomingTrack string) string {
	if domain.CurrentAntigravityClientIdentity().NormalizeEnabled {
		return antigravity.DefaultAccountTrack
	}
	if track := strings.TrimSpace(incomingTrack); track != "" && len(track) <= antigravity.MaxAccountTrackBytes && !antigravity.HasControlChar(track) {
		return track
	}
	return ""
}

// withAntigravityAccountUserAgent attaches the account's normalized outbound
// User-Agent to ctx for background Antigravity Cloud Code calls so onboarding,
// quota checks, and gateway traffic share one consistent fingerprint per account.
func withAntigravityAccountUserAgent(ctx context.Context, account *Account) context.Context {
	googleID, accountID := antigravityIdentityFromAccount(account)
	return withAntigravityIdentityUserAgent(ctx, googleID, accountID)
}

func withAntigravityIdentityUserAgent(ctx context.Context, googleID string, accountID int64) context.Context {
	policy := domain.CurrentAntigravityClientIdentity()
	if !policy.NormalizeEnabled {
		return ctx
	}
	ua := antigravity.BuildNormalizedUserAgent(policy.ClientVersion, policy.ClientCL, googleID, accountID)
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
