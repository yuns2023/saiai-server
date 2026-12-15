package service

import (
	"context"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Account deny lists: administrator-configured "this account must never serve
// these users / these API keys", for every platform and account type. They
// live in account_denied_users / account_denied_api_keys and are enforced from
// the API-key auth snapshot (APIKey.UserDeniedAccountIDs /
// KeyDeniedAccountIDs), never from the scheduler Account snapshot, so stale
// Account copies and whole-row writes cannot drop them.

const (
	maxAccountDeniedUsers   = 1000
	maxAccountDeniedAPIKeys = 200
)

var (
	ErrInvalidAccountDeniedUsers   = infraerrors.BadRequest("INVALID_DENIED_USERS", "denied_user_ids must contain existing, non-deleted users (at most 1000)")
	ErrInvalidAccountDeniedAPIKeys = infraerrors.BadRequest("INVALID_DENIED_API_KEYS", "denied_api_key_ids must contain existing, non-deleted API keys (at most 200)")
	errAccountDenyListsUnsupported = infraerrors.ServiceUnavailable("ACCOUNT_DENY_LISTS_UNAVAILABLE", "account deny lists are not supported by this store")
)

// AccountDenyListUpdate carries the admin's explicit intent to replace the
// deny lists. A nil field leaves that list unchanged; a non-nil empty slice
// clears it. Rows that reference soft-deleted users/keys are kept (hidden).
type AccountDenyListUpdate struct {
	UserIDs   *[]int64
	APIKeyIDs *[]int64
}

// IsEmpty reports that neither list is being written.
func (u AccountDenyListUpdate) IsEmpty() bool {
	return u.UserIDs == nil && u.APIKeyIDs == nil
}

// AccountDenyListChange is what a deny-list save touched: for each list that
// was written, the UNION of the previous and the new IDs (re-saving the same
// list re-invalidates the same identities).
type AccountDenyListChange struct {
	UserIDs   []int64
	APIKeyIDs []int64
}

// AccountDenyLists is the visible (non-soft-deleted) content for the admin UI.
type AccountDenyLists struct {
	UserIDs []int64
	APIKeys []CarpoolAPIKeyRef
}

// AccountDenyListCounts are the visible list sizes (admin account list badge).
type AccountDenyListCounts struct {
	Users   int
	APIKeys int
}

// AccountDenyListRepository is implemented by the account repository. It is a
// separate interface so the generic AccountRepository (and its Update) has no
// way to write the deny lists: only the admin edit path does, explicitly.
type AccountDenyListRepository interface {
	// UpdateLockedWithDenyLists is UpdateLocked plus the deny-list writes in
	// the same transaction (only the non-nil lists of deny are written).
	UpdateLockedWithDenyLists(ctx context.Context, id int64, apply func(*Account) error, deny AccountDenyListUpdate) (*Account, *AccountDenyListChange, error)
	GetAccountDenyLists(ctx context.Context, accountID int64) (*AccountDenyLists, error)
	CountAccountDenyLists(ctx context.Context, accountIDs []int64) (map[int64]AccountDenyListCounts, error)
}

// APIKeyAuthCacheReportingInvalidator is the error-reporting variant of the
// auth-cache invalidation used by deny-list saves: the save stays committed,
// a failure is reported to the admin as an incomplete invalidation.
type APIKeyAuthCacheReportingInvalidator interface {
	InvalidateAuthCacheByUserIDReporting(ctx context.Context, userID int64) error
	InvalidateAuthCacheByKeyReporting(ctx context.Context, key string) error
}

// UpdateAccountResult is optional output of UpdateAccount (set
// UpdateAccountInput.Result to receive it).
type UpdateAccountResult struct {
	// DenyLists is the visible deny-list content after a save that wrote it
	// (nil when the save did not touch the lists).
	DenyLists *AccountDenyLists
	// CacheInvalidationIncomplete: the deny lists were saved but the auth
	// cache of some affected keys may still hold the old lists (until the
	// auth-cache TTL expires).
	CacheInvalidationIncomplete bool
}

func validateAccountDenyListUpdate(u AccountDenyListUpdate) error {
	if u.UserIDs != nil {
		if len(*u.UserIDs) > maxAccountDeniedUsers {
			return ErrInvalidAccountDeniedUsers
		}
		for _, id := range *u.UserIDs {
			if id <= 0 {
				return ErrInvalidAccountDeniedUsers
			}
		}
	}
	if u.APIKeyIDs != nil {
		if len(*u.APIKeyIDs) > maxAccountDeniedAPIKeys {
			return ErrInvalidAccountDeniedAPIKeys
		}
		for _, id := range *u.APIKeyIDs {
			if id <= 0 {
				return ErrInvalidAccountDeniedAPIKeys
			}
		}
	}
	return nil
}

// GetAccountDenyLists returns the visible deny lists of an account.
func (s *adminServiceImpl) GetAccountDenyLists(ctx context.Context, accountID int64) (*AccountDenyLists, error) {
	repo, ok := s.accountRepo.(AccountDenyListRepository)
	if !ok {
		return nil, errAccountDenyListsUnsupported
	}
	return repo.GetAccountDenyLists(ctx, accountID)
}

// CountAccountDenyLists returns the visible deny-list sizes per account.
func (s *adminServiceImpl) CountAccountDenyLists(ctx context.Context, accountIDs []int64) (map[int64]AccountDenyListCounts, error) {
	repo, ok := s.accountRepo.(AccountDenyListRepository)
	if !ok {
		return nil, errAccountDenyListsUnsupported
	}
	return repo.CountAccountDenyLists(ctx, accountIDs)
}
