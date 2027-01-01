package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
)

// Hosted owner (P1): an upstream account can belong to the platform user who
// brought it. Admins assign the owner; owners get a read-only view of their
// accounts and of the usage served by them.
//
// Attribution never uses cached Account objects: usage rows snapshot the owner
// from the database inside the usage INSERT (usage_logs.account_owner_user_id),
// and every owner query filters on that snapshot, so usage from before an
// assignment (or from another owner's period) is never shown.

var (
	ErrAccountOwnerTransferForbidden = infraerrors.Conflict(
		"ACCOUNT_OWNER_TRANSFER_FORBIDDEN",
		"this account already belonged to another user; it can only be cleared or set back to that user (delete and re-import the account to give it to someone else)",
	)
	// ErrHostedGroupOwnerMismatch: a guarded owner assignment (expect_hosted_group_id)
	// found the account's hosted group bindings no longer exactly that owner's group.
	ErrHostedGroupOwnerMismatch = infraerrors.Conflict(
		"HOSTED_GROUP_OWNER_MISMATCH",
		"the account's hosted group bindings are no longer exactly this owner's hosted group; reload the account and its groups",
	)
	ErrHostedOwnedAccountNotFound = infraerrors.NotFound("HOSTED_ACCOUNT_NOT_FOUND", "hosted account not found")
	ErrHostedOwnerUsageRange      = infraerrors.BadRequest("INVALID_USAGE_RANGE", "start and end must be RFC3339 times with start < end and a span of at most 31 days")
	ErrHostedOwnerUsageLimit      = infraerrors.BadRequest("INVALID_USAGE_LIMIT", "limit must be between 1 and 100")
	ErrHostedOwnerUsageCursor     = infraerrors.BadRequest("INVALID_CURSOR", "invalid cursor")
	ErrHostedOwnerInvalidOwnerID  = infraerrors.BadRequest("INVALID_OWNER_USER_ID", "owner_user_id must be a positive integer or null")
	// ErrHostedOwnerInvalidExpectGroup: expect_hosted_group_id must be a
	// positive integer and comes with a non-null owner_user_id.
	ErrHostedOwnerInvalidExpectGroup = infraerrors.BadRequest("INVALID_EXPECT_HOSTED_GROUP_ID", "expect_hosted_group_id must be a positive integer and needs a non-null owner_user_id")
)

const (
	HostedOwnerUsageMaxSpan      = 31 * 24 * time.Hour
	HostedOwnerUsageMaxLimit     = 100
	HostedOwnerUsageDefaultLimit = 50
	// hostedOwnerMaxAccounts bounds every per-owner account list (current and
	// historical). Real owners have a handful of accounts.
	hostedOwnerMaxAccounts = 200
	// hostedOwnerAdminMaxAccounts bounds the admin owner filter/export, which
	// loads one owner's accounts and filters them in memory. Documented limit:
	// an owner with more accounts than this is truncated in that view.
	hostedOwnerAdminMaxAccounts = 2000
	// hostedOwnerCursorMaxLen bounds the opaque cursor before decoding.
	hostedOwnerCursorMaxLen = 128
	hostedOwnerCursorPrefix = "v1:"
)

// HostedOwnerUsageTotals splits usage served by one owned account into the
// owner's own requests and everyone else's, at standard (official) price.
type HostedOwnerUsageTotals struct {
	SelfRequests       int64   `json:"self_requests"`
	SelfStandardCost   float64 `json:"self_standard_cost"`
	OthersRequests     int64   `json:"others_requests"`
	OthersStandardCost float64 `json:"others_standard_cost"`
	// SelfServiceFee is the hosting service fee the owner was charged for
	// their own hosted-group requests (hosted rows only; ordinary PAYG use of
	// the same account through other groups is not a service fee).
	SelfServiceFee float64 `json:"self_service_fee"`
	// OwnerEarning is what sales on this account earned the owner in the
	// window: the owner's own accrue and reverse ledger entries created in
	// it (a reverse counts when it is written, even for an older sale). Exact
	// decimal string (USD), "0" when none, negative when reverses outweigh
	// sales. Read from the earnings ledger, never from usage rows.
	OwnerEarning string `json:"owner_earning"`
}

// OwnedHostedAccount is the owner-facing allowlist view of one account. It
// deliberately excludes the admin name (except as an admin owner's fallback
// title, see ApplicationName), notes, credentials, Extra, proxy,
// groups and scheduling configuration (admin names can embed seller emails).
type OwnedHostedAccount struct {
	AccountID   int64  `json:"account_id"`
	Current     bool   `json:"current"`
	DisplayName string `json:"display_name"`
	// ApplicationName / UpstreamEmail / MarketStatus label a current account
	// for its owner (always null for past accounts): the name the owner gave
	// in their own approved self-onboard application (for an admin owner
	// without one: the admin account name, never for others), the upstream login
	// e-mail, and the status of the owner's sharing listing
	// (listed | unlisted | revoked; null = never configured). They come from
	// the same statement that decides the account is current.
	ApplicationName *string `json:"application_name"`
	UpstreamEmail   *string `json:"upstream_email"`
	MarketStatus    *string `json:"market_status"`
	// ClaudePlanKind / HostedPlanKind / MarketPlan (current accounts only):
	// the owner-declared real plan (label, null = not labelled) and the plan
	// the listing sells under (null = no listing of the owner).
	ClaudePlanKind *string    `json:"claude_plan_kind"`
	HostedPlanKind *string    `json:"hosted_plan_kind"`
	MarketPlan     *string    `json:"market_plan"`
	Platform       *string    `json:"platform"`
	Type           *string    `json:"type"`
	Status         *string    `json:"status"`
	UpdatedAt      *time.Time `json:"updated_at"`
	Stale          bool       `json:"stale"`
	// OwnerPaused / WithdrawRequested: the owner's own pause and removal
	// request (false for past accounts).
	OwnerPaused       bool                   `json:"owner_paused"`
	WithdrawRequested bool                   `json:"withdraw_requested"`
	Windows           []HostedQuotaWindow    `json:"windows"`
	Last24h           HostedOwnerUsageTotals `json:"last_24h"`
	Last7d            HostedOwnerUsageTotals `json:"last_7d"`
}

// OwnedHostedAccountList is the response of GET /hosted/owned-accounts.
type OwnedHostedAccountList struct {
	Items []OwnedHostedAccount `json:"items"`
}

// HostedOwnerUsageRow is one usage row as shown to the account owner. Other
// users' rows never carry identity or billing fields.
type HostedOwnerUsageRow struct {
	CreatedAt           time.Time `json:"created_at"`
	Model               string    `json:"model"`
	InputTokens         int64     `json:"input_tokens"`
	OutputTokens        int64     `json:"output_tokens"`
	CacheCreationTokens int64     `json:"cache_creation_tokens"`
	CacheReadTokens     int64     `json:"cache_read_tokens"`
	StandardCost        float64   `json:"standard_cost"`
	IsSelf              bool      `json:"is_self"`
	APIKeyName          *string   `json:"api_key_name"`
	Charged             *float64  `json:"charged"`
}

// HostedOwnerUsagePage is the response of GET /hosted/owned-accounts/:id/usage.
type HostedOwnerUsagePage struct {
	Items      []HostedOwnerUsageRow `json:"items"`
	NextCursor *string               `json:"next_cursor"`
}

// HostedOwnerUsageRecord is a repository row: the public row plus the keyset
// position. Repositories must only fill APIKeyName/Charged for the owner's
// own rows.
type HostedOwnerUsageRecord struct {
	ID  int64
	Row HostedOwnerUsageRow
}

// HostedOwnerUsageQuery is a validated usage page request. Start/End are a
// half-open UTC range; After, when set, is the exclusive keyset position
// (created_at DESC, id DESC).
type HostedOwnerUsageQuery struct {
	OwnerUserID int64
	AccountID   int64
	Start       time.Time
	End         time.Time
	Limit       int
	After       *HostedOwnerUsageCursor
}

type HostedOwnerUsageCursor struct {
	CreatedAt time.Time
	ID        int64
}

// HostedOwnerCurrentAccount is a live account the user owns now, with the
// owner-visible labels read in the same statement (see OwnedHostedAccount).
type HostedOwnerCurrentAccount struct {
	AccountID       int64
	ApplicationName *string
	UpstreamEmail   *string
	MarketStatus    *string
	ClaudePlanKind  *string
	HostedPlanKind  *string
	MarketPlan      *string
}

// HostedOwnerEarningTotals are one account's owner earnings in the card
// windows (see HostedOwnerUsageTotals.OwnerEarning).
type HostedOwnerEarningTotals struct {
	Last24h decimal.Decimal
	Last7d  decimal.Decimal
}

// HostedOwnerHistoricalAccount is an account the user owned at some point.
type HostedOwnerHistoricalAccount struct {
	AccountID int64
	Platform  *string
}

// HostedGroupOwner is the user a hosted group belongs to (hosted_owner_groups).
type HostedGroupOwner struct {
	UserID int64
	Email  string
}

// AccountOwnerChange is the result of an admin owner assignment.
type AccountOwnerChange struct {
	AccountID   int64   `json:"account_id"`
	OwnerUserID *int64  `json:"owner_user_id"`
	OwnerEmail  *string `json:"owner_email"`
}

// HostedOwnerRepository persists ownership and serves owner-scoped queries.
// Every usage query must filter on usage_logs.account_owner_user_id.
type HostedOwnerRepository interface {
	// SetAccountOwner applies the ownership state machine in one transaction:
	// lock the account row, no-op on the same value, reject (409) a transfer
	// to a user other than any previous owner, write the column + history.
	SetAccountOwner(ctx context.Context, accountID int64, ownerUserID *int64, adminUserID int64) (changed bool, err error)
	// SetAccountOwnerForHostedGroup is SetAccountOwner(ownerUserID) guarded,
	// in the same transaction after the account row lock, by the account's
	// admin bindings mapping (hosted_owner_groups) to exactly {(groupID,
	// ownerUserID)}; otherwise ErrHostedGroupOwnerMismatch, nothing written.
	SetAccountOwnerForHostedGroup(ctx context.Context, accountID, ownerUserID, groupID, adminUserID int64) (changed bool, err error)
	// ListCurrentOwnedAccountIDs returns non-deleted accounts owned now.
	ListCurrentOwnedAccountIDs(ctx context.Context, ownerUserID int64, limit int) ([]int64, error)
	// ListCurrentOwnedAccounts returns the non-deleted accounts owned now
	// with their owner-visible labels, in one statement (ordered by id).
	ListCurrentOwnedAccounts(ctx context.Context, ownerUserID int64, limit int) ([]HostedOwnerCurrentAccount, error)
	// ListEverOwnedAccounts returns accounts the user owned at any time
	// (ownership history), including deleted ones; Platform may be nil.
	ListEverOwnedAccounts(ctx context.Context, ownerUserID int64, limit int) ([]HostedOwnerHistoricalAccount, error)
	// CanViewOwnedAccount reports whether the user owns the account now or
	// owned it in the past.
	CanViewOwnedAccount(ctx context.Context, ownerUserID, accountID int64) (bool, error)
	// SummarizeOwnedUsage aggregates owner-snapshot usage per account over
	// [since7d, until) with a 24h sub-window starting at since24h.
	SummarizeOwnedUsage(ctx context.Context, ownerUserID int64, accountIDs []int64, since7d, since24h, until time.Time) (last24h, last7d map[int64]HostedOwnerUsageTotals, err error)
	// SummarizeOwnedEarnings sums the owner's accrue and reverse ledger
	// entries created in [since7d, until) per account (24h sub-window from
	// since24h). Only entries of ownerUserID (> 0) on shared_sale events of
	// the same owner; accounts without entries are absent.
	SummarizeOwnedEarnings(ctx context.Context, ownerUserID int64, since7d, since24h, until time.Time) (map[int64]HostedOwnerEarningTotals, error)
	ListOwnedUsage(ctx context.Context, q HostedOwnerUsageQuery) ([]HostedOwnerUsageRecord, error)
	// GetUserEmails returns emails of the given users (admin display only).
	GetUserEmails(ctx context.Context, userIDs []int64) (map[int64]string, error)
	// ListHostedGroupOwners maps those of the groups that are a user's hosted
	// group (hosted_owner_groups) to that user (admin display only).
	ListHostedGroupOwners(ctx context.Context, groupIDs []int64) (map[int64]HostedGroupOwner, error)
	// UserExists reports whether a non-deleted user exists.
	UserExists(ctx context.Context, userID int64) (bool, error)
}

type HostedOwnerService struct {
	repo     HostedOwnerRepository
	accounts AccountRepository
	now      func() time.Time
}

func NewHostedOwnerService(repo HostedOwnerRepository, accounts AccountRepository) *HostedOwnerService {
	return &HostedOwnerService{repo: repo, accounts: accounts, now: time.Now}
}

// HostedAccountDisplayName is the only account label shown to non-admin
// users: admin account names can embed seller emails and internal notes.
func HostedAccountDisplayName(accountID int64) string {
	return fmt.Sprintf("托管号 #%d", accountID)
}

// ListOwnedAccounts returns the user's current accounts (with status and
// quota windows) followed by accounts they owned in the past (usage only).
func (s *HostedOwnerService) ListOwnedAccounts(ctx context.Context, userID int64) (*OwnedHostedAccountList, error) {
	if userID <= 0 {
		return &OwnedHostedAccountList{Items: []OwnedHostedAccount{}}, nil
	}
	// "Current" and the labels come from one statement on the live owner
	// column; the account read below only adds status and quota windows.
	currentAccounts, err := s.repo.ListCurrentOwnedAccounts(ctx, userID, hostedOwnerMaxAccounts)
	if err != nil {
		return nil, err
	}
	ever, err := s.repo.ListEverOwnedAccounts(ctx, userID, hostedOwnerMaxAccounts)
	if err != nil {
		return nil, err
	}
	now := s.now().UTC()

	labels := make(map[int64]HostedOwnerCurrentAccount, len(currentAccounts))
	currentIDs := make([]int64, 0, len(currentAccounts))
	for _, c := range currentAccounts {
		labels[c.AccountID] = c
		currentIDs = append(currentIDs, c.AccountID)
	}
	items := make([]OwnedHostedAccount, 0, len(currentIDs)+len(ever))
	current := make(map[int64]bool, len(currentIDs))
	if len(currentIDs) > 0 {
		accounts, err := s.accounts.GetByIDs(ctx, currentIDs)
		if err != nil {
			return nil, err
		}
		for _, account := range accounts {
			if account == nil {
				continue
			}
			label, ok := labels[account.ID]
			if !ok {
				continue
			}
			snapshot := hostedAccountSnapshot(account, now)
			platform, accountType, status := account.Platform, account.Type, snapshot.Status
			windows := snapshot.Windows
			if windows == nil {
				windows = []HostedQuotaWindow{}
			}
			hostedPlanKind := label.HostedPlanKind
			if hostedPlanKind == nil {
				hostedPlanKind = label.ClaudePlanKind
			}
			current[account.ID] = true
			items = append(items, OwnedHostedAccount{
				AccountID:         account.ID,
				Current:           true,
				DisplayName:       HostedAccountDisplayName(account.ID),
				ApplicationName:   label.ApplicationName,
				UpstreamEmail:     label.UpstreamEmail,
				MarketStatus:      label.MarketStatus,
				ClaudePlanKind:    label.ClaudePlanKind,
				HostedPlanKind:    hostedPlanKind,
				MarketPlan:        label.MarketPlan,
				Platform:          &platform,
				Type:              &accountType,
				Status:            &status,
				UpdatedAt:         snapshot.UpdatedAt,
				Stale:             snapshot.Stale,
				OwnerPaused:       account.OwnerPausedAt != nil,
				WithdrawRequested: account.OwnerWithdrawRequestedAt != nil,
				Windows:           windows,
			})
		}
	}
	for _, past := range ever {
		if current[past.AccountID] {
			continue
		}
		items = append(items, OwnedHostedAccount{
			AccountID:   past.AccountID,
			Current:     false,
			DisplayName: HostedAccountDisplayName(past.AccountID),
			Platform:    past.Platform,
			Windows:     []HostedQuotaWindow{},
		})
	}
	if len(items) == 0 {
		return &OwnedHostedAccountList{Items: items}, nil
	}

	ids := make([]int64, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.AccountID)
	}
	since7d, since24h := now.Add(-7*24*time.Hour), now.Add(-24*time.Hour)
	last24h, last7d, err := s.repo.SummarizeOwnedUsage(ctx, userID, ids, since7d, since24h, now)
	if err != nil {
		return nil, err
	}
	earnings, err := s.repo.SummarizeOwnedEarnings(ctx, userID, since7d, since24h, now)
	if err != nil {
		return nil, err
	}
	for i := range items {
		id := items[i].AccountID
		items[i].Last24h = last24h[id]
		items[i].Last7d = last7d[id]
		// Missing = no entries in the window: decimal zero prints "0".
		items[i].Last24h.OwnerEarning = earnings[id].Last24h.String()
		items[i].Last7d.OwnerEarning = earnings[id].Last7d.String()
	}
	return &OwnedHostedAccountList{Items: items}, nil
}

// HostedOwnerUsageParams are the raw query parameters of the usage endpoint.
type HostedOwnerUsageParams struct {
	Start  string
	End    string
	Limit  string
	Cursor string
}

// ListOwnedAccountUsage returns one page of owner-snapshot usage for an
// account the user owns now or owned before. Other accounts are 404.
func (s *HostedOwnerService) ListOwnedAccountUsage(ctx context.Context, userID, accountID int64, params HostedOwnerUsageParams) (*HostedOwnerUsagePage, error) {
	if userID <= 0 || accountID <= 0 {
		return nil, ErrHostedOwnedAccountNotFound
	}
	query, err := parseHostedOwnerUsageQuery(userID, accountID, params)
	if err != nil {
		return nil, err
	}
	allowed, err := s.repo.CanViewOwnedAccount(ctx, userID, accountID)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, ErrHostedOwnedAccountNotFound
	}
	fetch := query
	fetch.Limit = query.Limit + 1
	records, err := s.repo.ListOwnedUsage(ctx, fetch)
	if err != nil {
		return nil, err
	}
	page := &HostedOwnerUsagePage{Items: make([]HostedOwnerUsageRow, 0, minInt(len(records), query.Limit))}
	for i, record := range records {
		if i == query.Limit {
			last := records[i-1]
			cursor := encodeHostedOwnerCursor(HostedOwnerUsageCursor{CreatedAt: last.Row.CreatedAt, ID: last.ID})
			page.NextCursor = &cursor
			break
		}
		row := record.Row
		if !row.IsSelf {
			// Defense in depth: never leak identity or billing of others.
			row.APIKeyName = nil
			row.Charged = nil
		}
		page.Items = append(page.Items, row)
	}
	return page, nil
}

// SetAccountOwner assigns or clears the owner of an account (admin action).
func (s *HostedOwnerService) SetAccountOwner(ctx context.Context, accountID int64, ownerUserID *int64, adminUserID int64) (*AccountOwnerChange, error) {
	return s.setAccountOwner(ctx, accountID, ownerUserID, adminUserID, 0)
}

// SetAccountOwnerForHostedGroup assigns the owner only while the account's
// hosted group bindings are exactly the owner's hosted group groupID (the
// admin's one-click "set the owner of this hosted group" after saving the
// account's groups); otherwise ErrHostedGroupOwnerMismatch.
func (s *HostedOwnerService) SetAccountOwnerForHostedGroup(ctx context.Context, accountID, ownerUserID, groupID, adminUserID int64) (*AccountOwnerChange, error) {
	if groupID <= 0 {
		return nil, ErrHostedOwnerInvalidExpectGroup
	}
	owner := ownerUserID
	return s.setAccountOwner(ctx, accountID, &owner, adminUserID, groupID)
}

func (s *HostedOwnerService) setAccountOwner(ctx context.Context, accountID int64, ownerUserID *int64, adminUserID, expectHostedGroupID int64) (*AccountOwnerChange, error) {
	if accountID <= 0 {
		return nil, ErrAccountNotFound
	}
	if ownerUserID != nil {
		if *ownerUserID <= 0 {
			return nil, ErrHostedOwnerInvalidOwnerID
		}
		exists, err := s.repo.UserExists(ctx, *ownerUserID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, ErrUserNotFound
		}
	}
	var err error
	if expectHostedGroupID > 0 {
		if ownerUserID == nil {
			return nil, ErrHostedOwnerInvalidExpectGroup
		}
		_, err = s.repo.SetAccountOwnerForHostedGroup(ctx, accountID, *ownerUserID, expectHostedGroupID, adminUserID)
	} else {
		_, err = s.repo.SetAccountOwner(ctx, accountID, ownerUserID, adminUserID)
	}
	if err != nil {
		return nil, err
	}
	change := &AccountOwnerChange{AccountID: accountID}
	if ownerUserID != nil {
		id := *ownerUserID
		change.OwnerUserID = &id
		// The change is already committed: the email is display-only, so a
		// lookup failure must not report the assignment as failed.
		if emails, err := s.repo.GetUserEmails(ctx, []int64{id}); err == nil {
			if email, ok := emails[id]; ok {
				change.OwnerEmail = &email
			}
		}
	}
	return change, nil
}

// HostedGroupOwners returns, for those of the groups that are a user's
// hosted group, that user (admin group views).
func (s *HostedOwnerService) HostedGroupOwners(ctx context.Context, groupIDs []int64) (map[int64]HostedGroupOwner, error) {
	if len(groupIDs) == 0 {
		return map[int64]HostedGroupOwner{}, nil
	}
	return s.repo.ListHostedGroupOwners(ctx, groupIDs)
}

// OwnerEmails returns owner emails for admin account views.
func (s *HostedOwnerService) OwnerEmails(ctx context.Context, accounts []Account) (map[int64]string, error) {
	seen := make(map[int64]bool)
	ids := make([]int64, 0)
	for i := range accounts {
		if id := accounts[i].OwnerUserID; id != nil && *id > 0 && !seen[*id] {
			seen[*id] = true
			ids = append(ids, *id)
		}
	}
	if len(ids) == 0 {
		return map[int64]string{}, nil
	}
	return s.repo.GetUserEmails(ctx, ids)
}

// ListAccountsOwnedBy returns the non-deleted accounts currently owned by a
// user (admin filter/export). Bounded by hostedOwnerAdminMaxAccounts; an
// owner with more accounts is truncated in those views (documented limit).
func (s *HostedOwnerService) ListAccountsOwnedBy(ctx context.Context, ownerUserID int64) ([]Account, error) {
	if ownerUserID <= 0 {
		return []Account{}, nil
	}
	ids, err := s.repo.ListCurrentOwnedAccountIDs(ctx, ownerUserID, hostedOwnerAdminMaxAccounts)
	if err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []Account{}, nil
	}
	accounts, err := s.accounts.GetByIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]Account, 0, len(accounts))
	for _, account := range accounts {
		if account != nil {
			out = append(out, *account)
		}
	}
	return out, nil
}

func parseHostedOwnerUsageQuery(userID, accountID int64, params HostedOwnerUsageParams) (HostedOwnerUsageQuery, error) {
	query := HostedOwnerUsageQuery{OwnerUserID: userID, AccountID: accountID, Limit: HostedOwnerUsageDefaultLimit}
	start, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(params.Start))
	if err != nil {
		return query, ErrHostedOwnerUsageRange
	}
	end, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(params.End))
	if err != nil {
		return query, ErrHostedOwnerUsageRange
	}
	start, end = start.UTC(), end.UTC()
	if !start.Before(end) || end.Sub(start) > HostedOwnerUsageMaxSpan {
		return query, ErrHostedOwnerUsageRange
	}
	query.Start, query.End = start, end
	if raw := strings.TrimSpace(params.Limit); raw != "" {
		limit, err := strconv.Atoi(raw)
		if err != nil || limit < 1 || limit > HostedOwnerUsageMaxLimit {
			return query, ErrHostedOwnerUsageLimit
		}
		query.Limit = limit
	}
	if raw := strings.TrimSpace(params.Cursor); raw != "" {
		cursor, err := decodeHostedOwnerCursor(raw)
		if err != nil {
			return query, ErrHostedOwnerUsageCursor
		}
		query.After = &cursor
	}
	return query, nil
}

// The cursor only positions the page; authorization always comes from the
// owner and account predicates in SQL, so a forged cursor can only move
// within rows the caller may already read.
func encodeHostedOwnerCursor(c HostedOwnerUsageCursor) string {
	raw := fmt.Sprintf("%s%d:%d", hostedOwnerCursorPrefix, c.CreatedAt.UTC().UnixMicro(), c.ID)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

func decodeHostedOwnerCursor(value string) (HostedOwnerUsageCursor, error) {
	var out HostedOwnerUsageCursor
	if len(value) > hostedOwnerCursorMaxLen {
		return out, fmt.Errorf("cursor too long")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return out, err
	}
	raw := string(decoded)
	if !strings.HasPrefix(raw, hostedOwnerCursorPrefix) {
		return out, fmt.Errorf("cursor version")
	}
	parts := strings.Split(strings.TrimPrefix(raw, hostedOwnerCursorPrefix), ":")
	if len(parts) != 2 {
		return out, fmt.Errorf("cursor shape")
	}
	micros, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || micros <= 0 {
		return out, fmt.Errorf("cursor time")
	}
	id, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || id <= 0 {
		return out, fmt.Errorf("cursor id")
	}
	out.CreatedAt = time.UnixMicro(micros).UTC()
	out.ID = id
	return out, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
