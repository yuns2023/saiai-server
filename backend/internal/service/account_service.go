package service

import (
	"context"
	"fmt"
	"maps"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

var (
	ErrAccountNotFound          = infraerrors.NotFound("ACCOUNT_NOT_FOUND", "account not found")
	ErrAccountNilInput          = infraerrors.BadRequest("ACCOUNT_NIL_INPUT", "account input cannot be nil")
	ErrQuotaSnapshotUnsupported = infraerrors.BadRequest("ACCOUNT_QUOTA_SNAPSHOT_UNSUPPORTED", "quota snapshots can only be cleared for Anthropic OAuth/setup-token or OpenAI OAuth accounts")
)

const AccountListGroupUngrouped int64 = -1

type AccountRepository interface {
	Create(ctx context.Context, account *Account) error
	GetByID(ctx context.Context, id int64) (*Account, error)
	// GetByIDs fetches accounts by IDs in a single query.
	// It should return all accounts found (missing IDs are ignored).
	GetByIDs(ctx context.Context, ids []int64) ([]*Account, error)
	// ExistsByID 检查账号是否存在，仅返回布尔值，用于删除前的轻量级存在性检查
	ExistsByID(ctx context.Context, id int64) (bool, error)
	// GetByCRSAccountID finds an account previously synced from CRS.
	// Returns (nil, nil) if not found.
	GetByCRSAccountID(ctx context.Context, crsAccountID string) (*Account, error)
	// ListCRSAccountIDs returns a map of crs_account_id -> local account ID
	// for all accounts that have been synced from CRS.
	ListCRSAccountIDs(ctx context.Context) (map[string]int64, error)
	Update(ctx context.Context, account *Account) error
	Delete(ctx context.Context, id int64) error

	List(ctx context.Context, params pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error)
	// ListWithFilters lists accounts for the admin UI. The zero sort keeps
	// the historical id DESC order.
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, platform, accountType, status, search string, groupID int64, sort AccountListSort) ([]Account, *pagination.PaginationResult, error)
	ListByGroup(ctx context.Context, groupID int64) ([]Account, error)
	ListActive(ctx context.Context) ([]Account, error)
	ListByPlatform(ctx context.Context, platform string) ([]Account, error)

	UpdateLastUsed(ctx context.Context, id int64) error
	BatchUpdateLastUsed(ctx context.Context, updates map[int64]time.Time) error
	SetError(ctx context.Context, id int64, errorMsg string) error
	ClearError(ctx context.Context, id int64) error
	SetSchedulable(ctx context.Context, id int64, schedulable bool) error
	AutoPauseExpiredAccounts(ctx context.Context, now time.Time) (int64, error)
	BindGroups(ctx context.Context, accountID int64, groupIDs []int64) error

	ListSchedulable(ctx context.Context) ([]Account, error)
	ListSchedulableByGroupID(ctx context.Context, groupID int64) ([]Account, error)
	ListSchedulableByPlatform(ctx context.Context, platform string) ([]Account, error)
	ListSchedulableByGroupIDAndPlatform(ctx context.Context, groupID int64, platform string) ([]Account, error)
	ListSchedulableByPlatforms(ctx context.Context, platforms []string) ([]Account, error)
	ListSchedulableByGroupIDAndPlatforms(ctx context.Context, groupID int64, platforms []string) ([]Account, error)
	ListSchedulableUngroupedByPlatform(ctx context.Context, platform string) ([]Account, error)
	ListSchedulableUngroupedByPlatforms(ctx context.Context, platforms []string) ([]Account, error)

	SetRateLimited(ctx context.Context, id int64, resetAt time.Time) error
	SetModelRateLimit(ctx context.Context, id int64, scope string, resetAt time.Time) error
	SetOverloaded(ctx context.Context, id int64, until time.Time) error
	SetTempUnschedulable(ctx context.Context, id int64, until time.Time, reason string) error
	ClearTempUnschedulable(ctx context.Context, id int64) error
	ClearRateLimit(ctx context.Context, id int64) error
	ClearQuotaSnapshot(ctx context.Context, id int64) error
	ClearModelRateLimits(ctx context.Context, id int64) error
	UpdateSessionWindow(ctx context.Context, id int64, start, end *time.Time, status string) error
	// UpdateLocked applies a change to the current row under a row lock and
	// writes it in the same transaction (no network I/O inside apply). It
	// starts its own transaction and rejects a caller's.
	UpdateLocked(ctx context.Context, id int64, apply func(*Account) error) (*Account, error)
	UpdateExtra(ctx context.Context, id int64, updates map[string]any) error
	// UpdateCredentials replaces only the credentials column (token refresh).
	// Unlike Update it leaves extra, status and runtime columns alone, so a
	// rate limit or disable written meanwhile is kept.
	UpdateCredentials(ctx context.Context, id int64, credentials map[string]any) error
	// MergeCredentials merges patch into the stored credentials when guard
	// holds; it reports false (no error) when the guard fails.
	MergeCredentials(ctx context.Context, id int64, patch map[string]any, guard CredentialsGuard) (bool, error)
	BulkUpdate(ctx context.Context, ids []int64, updates AccountBulkUpdate) (int64, error)
	// IncrementQuotaUsed 原子递增 API Key 账号的配额用量（总/日/周）
	IncrementQuotaUsed(ctx context.Context, id int64, amount float64) error
	// ResetQuotaUsed 重置 API Key 账号所有维度的配额用量为 0
	ResetQuotaUsed(ctx context.Context, id int64) error
}

// CredentialsGuard conditions MergeCredentials on the stored credentials.
type CredentialsGuard struct {
	// AccessToken, if set, must equal the stored access_token: a patch based
	// on a failed request does not touch a token refreshed since.
	AccessToken string
	// EmptyKeys must be absent, empty or ASCII-whitespace-only in the stored
	// credentials: a backfill does not overwrite a value set meanwhile.
	EmptyKeys []string
}

// AccountBulkUpdate describes the fields that can be updated in a bulk operation.
// Nil pointers mean "do not change".
type AccountBulkUpdate struct {
	Name                   *string
	ProxyID                *int64
	Concurrency            *int
	Priority               *int
	RateMultiplier         *float64
	PaygDiscountMultiplier *float64
	LoadFactor             *int
	Status                 *string
	Schedulable            *bool
	Credentials            map[string]any
	Extra                  map[string]any
	// ExtraDefaults are set per row, in the same statement, for keys that are
	// missing or JSON null after Extra is merged; existing values are kept.
	ExtraDefaults map[string]any
	// ExtraDeleteKeys removes listed top-level keys from extra after Extra is merged.
	ExtraDeleteKeys []string
}

// CreateAccountRequest 创建账号请求
type CreateAccountRequest struct {
	Name               string         `json:"name"`
	Notes              *string        `json:"notes"`
	Platform           string         `json:"platform"`
	Type               string         `json:"type"`
	Credentials        map[string]any `json:"credentials"`
	Extra              map[string]any `json:"extra"`
	ProxyID            *int64         `json:"proxy_id"`
	Concurrency        int            `json:"concurrency"`
	Priority           int            `json:"priority"`
	GroupIDs           []int64        `json:"group_ids"`
	ExpiresAt          *time.Time     `json:"expires_at"`
	AutoPauseOnExpired *bool          `json:"auto_pause_on_expired"`
}

// UpdateAccountRequest 更新账号请求
type UpdateAccountRequest struct {
	Name               *string         `json:"name"`
	Notes              *string         `json:"notes"`
	Credentials        *map[string]any `json:"credentials"`
	Extra              *map[string]any `json:"extra"`
	ProxyID            *int64          `json:"proxy_id"`
	Concurrency        *int            `json:"concurrency"`
	Priority           *int            `json:"priority"`
	Status             *string         `json:"status"`
	GroupIDs           *[]int64        `json:"group_ids"`
	ExpiresAt          *time.Time      `json:"expires_at"`
	AutoPauseOnExpired *bool           `json:"auto_pause_on_expired"`
}

// AccountService 账号管理服务
type AccountService struct {
	accountRepo AccountRepository
	groupRepo   GroupRepository
}

type groupExistenceBatchChecker interface {
	ExistsByIDs(ctx context.Context, ids []int64) (map[int64]bool, error)
}

// NewAccountService 创建账号服务实例
func NewAccountService(accountRepo AccountRepository, groupRepo GroupRepository) *AccountService {
	return &AccountService{
		accountRepo: accountRepo,
		groupRepo:   groupRepo,
	}
}

// Create 创建账号
func (s *AccountService) Create(ctx context.Context, req CreateAccountRequest) (*Account, error) {
	if err := ValidateSupportedPlatform(req.Platform); err != nil {
		return nil, err
	}
	// 验证分组是否存在（如果指定了分组）
	if len(req.GroupIDs) > 0 {
		if err := s.validateGroupIDsExist(ctx, req.GroupIDs); err != nil {
			return nil, err
		}
	}

	// 创建账号
	account := &Account{
		Name:        req.Name,
		Notes:       normalizeAccountNotes(req.Notes),
		Platform:    req.Platform,
		Type:        req.Type,
		Credentials: req.Credentials,
		Extra:       req.Extra,
		ProxyID:     req.ProxyID,
		Concurrency: req.Concurrency,
		Priority:    req.Priority,
		Status:      StatusActive,
		ExpiresAt:   req.ExpiresAt,
	}
	if req.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *req.AutoPauseOnExpired
	} else {
		account.AutoPauseOnExpired = true
	}

	if err := s.accountRepo.Create(ctx, account); err != nil {
		return nil, fmt.Errorf("create account: %w", err)
	}

	// 绑定分组
	if len(req.GroupIDs) > 0 {
		if err := s.accountRepo.BindGroups(ctx, account.ID, req.GroupIDs); err != nil {
			return nil, fmt.Errorf("bind groups: %w", err)
		}
	}

	return account, nil
}

// GetByID 根据ID获取账号
func (s *AccountService) GetByID(ctx context.Context, id int64) (*Account, error) {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}
	return account, nil
}

// List 获取账号列表
func (s *AccountService) List(ctx context.Context, params pagination.PaginationParams) ([]Account, *pagination.PaginationResult, error) {
	accounts, pagination, err := s.accountRepo.List(ctx, params)
	if err != nil {
		return nil, nil, fmt.Errorf("list accounts: %w", err)
	}
	return accounts, pagination, nil
}

// ListByPlatform 根据平台获取账号列表
func (s *AccountService) ListByPlatform(ctx context.Context, platform string) ([]Account, error) {
	accounts, err := s.accountRepo.ListByPlatform(ctx, platform)
	if err != nil {
		return nil, fmt.Errorf("list accounts by platform: %w", err)
	}
	return accounts, nil
}

// ListByGroup 根据分组获取账号列表
func (s *AccountService) ListByGroup(ctx context.Context, groupID int64) ([]Account, error) {
	accounts, err := s.accountRepo.ListByGroup(ctx, groupID)
	if err != nil {
		return nil, fmt.Errorf("list accounts by group: %w", err)
	}
	return accounts, nil
}

// Update 更新账号
func (s *AccountService) Update(ctx context.Context, id int64, req UpdateAccountRequest) (*Account, error) {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get account: %w", err)
	}

	if account.Platform == PlatformAntigravity {
		return s.updateAntigravityAccount(ctx, id, account, req)
	}
	if account.Platform == PlatformGrok {
		return s.updateGrokAccount(ctx, id, account, req)
	}

	// 更新字段
	if req.Name != nil {
		account.Name = *req.Name
	}
	if req.Notes != nil {
		account.Notes = normalizeAccountNotes(req.Notes)
	}

	if req.Credentials != nil {
		account.Credentials = *req.Credentials
	}

	if req.Extra != nil {
		account.Extra = *req.Extra
	}

	if req.ProxyID != nil {
		account.ProxyID = req.ProxyID
	}

	if req.Concurrency != nil {
		account.Concurrency = *req.Concurrency
	}

	if req.Priority != nil {
		account.Priority = *req.Priority
	}

	if req.Status != nil {
		account.Status = *req.Status
	}
	if req.ExpiresAt != nil {
		account.ExpiresAt = req.ExpiresAt
	}
	if req.AutoPauseOnExpired != nil {
		account.AutoPauseOnExpired = *req.AutoPauseOnExpired
	}

	// 先验证分组是否存在（在任何写操作之前）
	if req.GroupIDs != nil {
		if err := s.validateGroupIDsExist(ctx, *req.GroupIDs); err != nil {
			return nil, err
		}
	}

	// 执行更新
	if err := s.accountRepo.Update(ctx, account); err != nil {
		return nil, fmt.Errorf("update account: %w", err)
	}

	// 绑定分组
	if req.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, account.ID, *req.GroupIDs); err != nil {
			return nil, fmt.Errorf("bind groups: %w", err)
		}
	}

	return account, nil
}

// updateAntigravityAccount updates an Antigravity account under a DB row lock
// while preserving credentials and OAuth-owned identity metadata keys (R1).
func (s *AccountService) updateAntigravityAccount(ctx context.Context, id int64, existing *Account, req UpdateAccountRequest) (*Account, error) {
	if !domain.AntigravityPlatformEnabled() {
		return nil, ErrPlatformRetired
	}
	if !IsAntigravityAccountManageable(existing.Platform, existing.Type, existing.Credentials) {
		return nil, ErrAntigravityAccountNotManageable
	}
	if req.Credentials != nil {
		return nil, ErrAntigravityCredentialsManagedByOAuth
	}
	if req.GroupIDs != nil {
		if err := validateAntigravityGroupIDs(ctx, s.groupRepo, *req.GroupIDs); err != nil {
			return nil, err
		}
	}

	updated, err := s.accountRepo.UpdateLocked(ctx, id, func(locked *Account) error {
		if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrAntigravityAccountNotManageable
		}
		if req.Name != nil {
			locked.Name = *req.Name
		}
		if req.Notes != nil {
			locked.Notes = normalizeAccountNotes(req.Notes)
		}
		if req.Extra != nil {
			nextExtra := maps.Clone(*req.Extra)
			locked.Extra = preserveAntigravityOAuthOwnedExtra(nextExtra, locked.Extra)
		}
		if req.ProxyID != nil {
			locked.ProxyID = req.ProxyID
			locked.Proxy = nil
		}
		if req.Concurrency != nil {
			locked.Concurrency = *req.Concurrency
		}
		if req.Priority != nil {
			locked.Priority = *req.Priority
		}
		if req.Status != nil {
			locked.Status = *req.Status
		}
		if req.ExpiresAt != nil {
			locked.ExpiresAt = req.ExpiresAt
		}
		if req.AutoPauseOnExpired != nil {
			locked.AutoPauseOnExpired = *req.AutoPauseOnExpired
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("update account: %w", err)
	}

	if req.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, id, *req.GroupIDs); err != nil {
			return nil, fmt.Errorf("bind groups: %w", err)
		}
		updated.GroupIDs = *req.GroupIDs
	}

	return updated, nil
}

// updateGrokAccount updates a Grok account under a DB row lock while preserving
// credentials and OAuth-owned identity/subscription metadata keys.
func (s *AccountService) updateGrokAccount(ctx context.Context, id int64, existing *Account, req UpdateAccountRequest) (*Account, error) {
	if !domain.GrokPlatformEnabled() {
		return nil, ErrPlatformUnsupported
	}
	if !IsGrokAccountManageable(existing.Platform, existing.Type, existing.Credentials) {
		return nil, ErrGrokAccountNotManageable
	}
	if req.Credentials != nil {
		return nil, ErrGrokCredentialsManagedByOAuth
	}
	if req.GroupIDs != nil {
		if err := validateGrokGroupIDs(ctx, s.groupRepo, *req.GroupIDs); err != nil {
			return nil, err
		}
	}

	updated, err := s.accountRepo.UpdateLocked(ctx, id, func(locked *Account) error {
		if !IsGrokAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
			return ErrGrokAccountNotManageable
		}
		if req.Name != nil {
			locked.Name = *req.Name
		}
		if req.Notes != nil {
			locked.Notes = normalizeAccountNotes(req.Notes)
		}
		if req.Extra != nil {
			nextExtra := maps.Clone(*req.Extra)
			locked.Extra = preserveGrokOAuthOwnedExtra(nextExtra, locked.Extra)
		}
		if req.ProxyID != nil {
			locked.ProxyID = req.ProxyID
			locked.Proxy = nil
		}
		if req.Concurrency != nil {
			locked.Concurrency = *req.Concurrency
		}
		if req.Priority != nil {
			locked.Priority = *req.Priority
		}
		if req.Status != nil {
			locked.Status = *req.Status
		}
		if req.ExpiresAt != nil {
			locked.ExpiresAt = req.ExpiresAt
		}
		if req.AutoPauseOnExpired != nil {
			locked.AutoPauseOnExpired = *req.AutoPauseOnExpired
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("update account: %w", err)
	}

	if req.GroupIDs != nil {
		if err := s.accountRepo.BindGroups(ctx, id, *req.GroupIDs); err != nil {
			return nil, fmt.Errorf("bind groups: %w", err)
		}
		updated.GroupIDs = *req.GroupIDs
	}

	return updated, nil
}

// Delete 删除账号
// 优化：使用 ExistsByID 替代 GetByID 进行存在性检查，
// 避免加载完整账号对象及其关联数据，提升删除操作的性能
func (s *AccountService) Delete(ctx context.Context, id int64) error {
	// 使用轻量级的存在性检查，而非加载完整账号对象
	exists, err := s.accountRepo.ExistsByID(ctx, id)
	if err != nil {
		return fmt.Errorf("check account: %w", err)
	}
	// 明确返回账号不存在错误，便于调用方区分错误类型
	if !exists {
		return ErrAccountNotFound
	}

	if err := s.accountRepo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete account: %w", err)
	}

	return nil
}

func (s *AccountService) validateGroupIDsExist(ctx context.Context, groupIDs []int64) error {
	if len(groupIDs) == 0 {
		return nil
	}
	if s.groupRepo == nil {
		return fmt.Errorf("group repository not configured")
	}
	// The account becomes an admin member of these groups: never of an ask tier.
	if err := rejectMarketAskAdminMembers(ctx, s.groupRepo, groupIDs); err != nil {
		return err
	}

	if batchChecker, ok := s.groupRepo.(groupExistenceBatchChecker); ok {
		existsByID, err := batchChecker.ExistsByIDs(ctx, groupIDs)
		if err != nil {
			return fmt.Errorf("check groups exists: %w", err)
		}
		for _, groupID := range groupIDs {
			if groupID <= 0 {
				return fmt.Errorf("get group: %w", ErrGroupNotFound)
			}
			if !existsByID[groupID] {
				return fmt.Errorf("get group: %w", ErrGroupNotFound)
			}
		}
		return nil
	}

	for _, groupID := range groupIDs {
		_, err := s.groupRepo.GetByID(ctx, groupID)
		if err != nil {
			return fmt.Errorf("get group: %w", err)
		}
	}
	return nil
}

// UpdateStatus 更新账号状态
func (s *AccountService) UpdateStatus(ctx context.Context, id int64, status string, errorMessage string) error {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get account: %w", err)
	}
	if account.Platform == PlatformAntigravity {
		if !domain.AntigravityPlatformEnabled() {
			return ErrPlatformRetired
		}
		if _, err := s.accountRepo.UpdateLocked(ctx, id, func(locked *Account) error {
			if !IsAntigravityAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
				return ErrAntigravityAccountNotManageable
			}
			locked.Status = status
			locked.ErrorMessage = errorMessage
			return nil
		}); err != nil {
			return fmt.Errorf("update account: %w", err)
		}
		return nil
	}
	if account.Platform == PlatformGrok {
		if !domain.GrokPlatformEnabled() {
			return ErrPlatformUnsupported
		}
		if _, err := s.accountRepo.UpdateLocked(ctx, id, func(locked *Account) error {
			if !IsGrokAccountManageable(locked.Platform, locked.Type, locked.Credentials) {
				return ErrGrokAccountNotManageable
			}
			locked.Status = status
			locked.ErrorMessage = errorMessage
			return nil
		}); err != nil {
			return fmt.Errorf("update account: %w", err)
		}
		return nil
	}

	account.Status = status
	account.ErrorMessage = errorMessage

	if err := s.accountRepo.Update(ctx, account); err != nil {
		return fmt.Errorf("update account: %w", err)
	}

	return nil
}

// UpdateLastUsed 更新最后使用时间
func (s *AccountService) UpdateLastUsed(ctx context.Context, id int64) error {
	if err := s.accountRepo.UpdateLastUsed(ctx, id); err != nil {
		return fmt.Errorf("update last used: %w", err)
	}
	return nil
}

// GetCredential 获取账号凭证（安全访问）
func (s *AccountService) GetCredential(ctx context.Context, id int64, key string) (string, error) {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return "", fmt.Errorf("get account: %w", err)
	}

	return account.GetCredential(key), nil
}

// TestCredentials 测试账号凭证是否有效（需要实现具体平台的测试逻辑）
func (s *AccountService) TestCredentials(ctx context.Context, id int64) error {
	account, err := s.accountRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get account: %w", err)
	}

	// 已下线平台返回 PLATFORM_RETIRED，未知平台返回 PLATFORM_UNSUPPORTED。
	if err := ValidateSupportedPlatform(account.Platform); err != nil {
		return err
	}
	// TODO: 测试 Anthropic / OpenAI API 凭证
	return nil
}
