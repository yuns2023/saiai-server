package service

import (
	"context"
	"errors"
	"slices"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

type trustedUserContextKey struct{}
type accountUserIDContextKey struct{}
type accountAPIKeyIDContextKey struct{}
type accountDenySetsContextKey struct{}

// accountDenySets holds the administrator-configured account deny lists that
// apply to the authenticated request: accounts that must never serve the Key
// owner (user) or this Key. Both slices are sorted, deduplicated and shared
// read-only with the auth cache; never mutate them.
type accountDenySets struct {
	user []int64
	key  []int64
}

// Account deny reasons, used in selection diagnostics only (never exposed to
// clients).
const (
	AccountDenyReasonAPIKey = "denied_api_key"
	AccountDenyReasonUser   = "denied_user"
)

// WithAccountDenySets carries the authenticated Key's account deny sets.
// Populate it only from the auth snapshot (GetByKeyForAuth), never from
// request headers. The slices must be sorted and are treated as read-only.
func WithAccountDenySets(ctx context.Context, userDenied, keyDenied []int64) context.Context {
	return context.WithValue(ctx, accountDenySetsContextKey{}, accountDenySets{user: userDenied, key: keyDenied})
}

// WithAuthenticatedAPIKey writes the request identity used for account
// admission (trust flag, user ID, Key ID and account deny sets). Call it once
// after API-key authentication succeeds, in every auth middleware.
func WithAuthenticatedAPIKey(ctx context.Context, apiKey *APIKey) context.Context {
	if apiKey == nil {
		return ctx
	}
	trusted := apiKey.User != nil && apiKey.User.IsTrusted
	ctx = WithTrustedUser(ctx, trusted)
	ctx = WithAccountUserID(ctx, apiKey.UserID)
	ctx = WithAccountAPIKeyID(ctx, apiKey.ID)
	return WithAccountDenySets(ctx, apiKey.UserDeniedAccountIDs, apiKey.KeyDeniedAccountIDs)
}

// AccountDenyReason reports why the authenticated request must not use the
// account ("" = not denied). Requests without deny sets in ctx (system tasks,
// status page) are never denied.
func AccountDenyReason(ctx context.Context, accountID int64) string {
	if ctx == nil || accountID <= 0 {
		return ""
	}
	sets, ok := ctx.Value(accountDenySetsContextKey{}).(accountDenySets)
	if !ok {
		return ""
	}
	if _, found := slices.BinarySearch(sets.key, accountID); found {
		return AccountDenyReasonAPIKey
	}
	if _, found := slices.BinarySearch(sets.user, accountID); found {
		return AccountDenyReasonUser
	}
	return ""
}

// ErrAccountDeniedForRequest is returned by single-account getters when the
// admin deny list forbids the account for this request. It is internal: the
// client only ever sees the generic "no available accounts" (or the
// continuation-specific) error. Sticky callers skip the account without
// dropping the binding, which may be valid for other keys.
var ErrAccountDeniedForRequest = errors.New("account denied for this request")

// filterAccountsDeniedForRequest drops accounts denied for this request. The
// input slice may be shared (scheduler snapshot cache) and is never mutated;
// a new slice is returned only when something was dropped.
func filterAccountsDeniedForRequest(ctx context.Context, accounts []Account) []Account {
	if ctx == nil || len(accounts) == 0 {
		return accounts
	}
	sets, ok := ctx.Value(accountDenySetsContextKey{}).(accountDenySets)
	if !ok || (len(sets.user) == 0 && len(sets.key) == 0) {
		return accounts
	}
	firstDenied := -1
	for i := range accounts {
		if AccountDeniedForRequest(ctx, accounts[i].ID) {
			firstDenied = i
			break
		}
	}
	if firstDenied < 0 {
		return accounts
	}
	out := make([]Account, 0, len(accounts)-1)
	out = append(out, accounts[:firstDenied]...)
	for i := firstDenied + 1; i < len(accounts); i++ {
		if !AccountDeniedForRequest(ctx, accounts[i].ID) {
			out = append(out, accounts[i])
		}
	}
	return out
}

// filterAccountsAllowedForRequest drops accounts that this request may not use
// (admin deny lists, trusted-user restrictions, and account-level specified
// users/API keys allowlists). The input slice may be shared (scheduler snapshot
// cache) and is never mutated; a new slice is returned only when something was
// dropped.
func filterAccountsAllowedForRequest(ctx context.Context, accounts []Account) []Account {
	if len(accounts) == 0 {
		return accounts
	}
	firstDisallowed := -1
	for i := range accounts {
		if !accountAllowsUser(ctx, &accounts[i]) {
			firstDisallowed = i
			break
		}
	}
	if firstDisallowed < 0 {
		return accounts
	}
	out := make([]Account, 0, len(accounts)-1)
	out = append(out, accounts[:firstDisallowed]...)
	for i := firstDisallowed + 1; i < len(accounts); i++ {
		if accountAllowsUser(ctx, &accounts[i]) {
			out = append(out, accounts[i])
		}
	}
	return out
}

// AccountDeniedForRequest reports whether the admin deny list forbids the
// account for this request.
func AccountDeniedForRequest(ctx context.Context, accountID int64) bool {
	return AccountDenyReason(ctx, accountID) != ""
}

// APIKeyDeniesAccount reports whether a (freshly loaded) Key's deny sets
// forbid the account. Used where a long-lived connection re-checks policy.
func APIKeyDeniesAccount(apiKey *APIKey, accountID int64) bool {
	if apiKey == nil || accountID <= 0 {
		return false
	}
	if _, found := slices.BinarySearch(apiKey.KeyDeniedAccountIDs, accountID); found {
		return true
	}
	_, found := slices.BinarySearch(apiKey.UserDeniedAccountIDs, accountID)
	return found
}

// NormalizeAccountIDSet returns a sorted, deduplicated copy of ids with
// non-positive entries removed. Never returns nil.
func NormalizeAccountIDSet(ids []int64) []int64 {
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// maxCarpoolAPIKeys bounds the per-account key allowlist; each entry is
// validated with one lookup on save.
const maxCarpoolAPIKeys = 200

// CarpoolAPIKeyRef is one entry of a carpool account's key allowlist. Only ID
// is used for admission; UserID and Name are read back from the key row for
// display and hosted cost disclosure.
type CarpoolAPIKeyRef struct {
	ID     int64  `json:"id"`
	UserID int64  `json:"user_id"`
	Name   string `json:"name"`
}

func WithAccountUserID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, accountUserIDContextKey{}, id)
}

// WithAccountAPIKeyID carries the authenticated SAIAI Key ID for carpool key
// allowlists. Never populate it from request headers.
func WithAccountAPIKeyID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, accountAPIKeyIDContextKey{}, id)
}

// WithTrustedUser carries the authenticated SAIAI Key owner's administrator-managed
// trust flag. Never populate this value from provider metadata or request headers.
func WithTrustedUser(ctx context.Context, trusted bool) context.Context {
	return context.WithValue(ctx, trustedUserContextKey{}, trusted)
}

// IsTrustedUser defaults to false for missing identity and older auth snapshots.
func IsTrustedUser(ctx context.Context) bool {
	trusted, _ := ctx.Value(trustedUserContextKey{}).(bool)
	return trusted
}

// IsTrustedUserOnly applies only to Anthropic OAuth/setup-token carpool accounts.
// It is orthogonal to device admission, quotas, priority, and request rewriting.
func (a *Account) IsTrustedUserOnly() bool {
	if a == nil || !a.IsAnthropicOAuthOrSetupToken() || a.GetClaudeOAuthMode() != ClaudeOAuthModeCarpool {
		return false
	}
	enabled, _ := a.Extra["claude_oauth_carpool_trusted_only"].(bool)
	return enabled
}

func accountAllowsUser(ctx context.Context, account *Account) bool {
	if account == nil {
		return false
	}
	// The admin deny list applies to every platform and account type and wins
	// over trust and specified users/keys allowlists.
	if AccountDeniedForRequest(ctx, account.ID) {
		return false
	}
	if account.IsTrustedUserOnly() && !IsTrustedUser(ctx) {
		return false
	}
	// Account-level specified users/API keys allowlist applies to every platform
	// and account type (Anthropic all modes/API keys, OpenAI/Codex, Antigravity,
	// Gemini, etc.).
	enabled, _ := account.Extra["claude_oauth_carpool_users_only"].(bool)
	if !enabled {
		return true
	}
	id, _ := ctx.Value(accountUserIDContextKey{}).(int64)
	if id <= 0 {
		return false
	}
	for _, allowed := range account.CarpoolUserIDs {
		if id == allowed {
			return true
		}
	}
	keyID, _ := ctx.Value(accountAPIKeyIDContextKey{}).(int64)
	if keyID <= 0 {
		return false
	}
	for _, allowed := range account.CarpoolAPIKeys {
		if keyID == allowed.ID {
			return true
		}
	}
	return false
}

// resolveCarpoolAPIKeys deduplicates the requested key IDs and rejects missing
// or deleted keys, so a bad entry fails the whole save instead of being dropped.
func (s *adminServiceImpl) resolveCarpoolAPIKeys(ctx context.Context, ids []int64) ([]CarpoolAPIKeyRef, error) {
	if len(ids) > maxCarpoolAPIKeys {
		return nil, infraerrors.BadRequest("INVALID_CARPOOL_API_KEYS", "carpool_api_key_ids must contain at most 200 positive key IDs")
	}
	refs := make([]CarpoolAPIKeyRef, 0, len(ids))
	seen := make(map[int64]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_CARPOOL_API_KEYS", "carpool_api_key_ids must contain at most 200 positive key IDs")
		}
		key, err := s.apiKeyRepo.GetByID(ctx, id)
		if errors.Is(err, ErrAPIKeyNotFound) {
			return nil, infraerrors.BadRequest("INVALID_CARPOOL_API_KEYS", "api key not found")
		}
		if err != nil {
			return nil, err
		}
		refs = append(refs, CarpoolAPIKeyRef{ID: key.ID, UserID: key.UserID, Name: key.Name})
	}
	return refs, nil
}
