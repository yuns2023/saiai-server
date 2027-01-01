package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/tidwall/gjson"
)

const ChatGPTTurnContextTTL = time.Hour

var ErrChatGPTTurnPending = errors.New("native Chat turn is still pending")

// Native statuses 1/2 and UNREAD (4) are quiescent. STREAMING (3),
// REALTIME (5/6/7) and unknown states cannot establish completion.
func ChatGPTAsyncPending(status int) bool {
	return status != 1 && status != 2 && status != 4
}

// ChatGPTTurnSnapshot contains accounting metadata only. Message content,
// conversation IDs, credentials and resume tokens must never be stored here.
type ChatGPTTurnSnapshot struct {
	Identity               ChatGPTTurnBillingIdentity
	AccountID              int64
	BasePriceUSD           float64
	ImagePricesUSD         map[string]float64
	RequestedModel         string
	ThinkingEffort         string
	StartedAt              time.Time
	Completed              bool
	TerminalSeen           bool
	AsyncPending           bool
	UserMessageHash        string
	BillingSnapshotVersion int
	SubscriptionID         int64
	Images                 ChatGPTImageEvidence
	ImageBilling           *ChatGPTImageBilling
	// RequestBodyBytes is the size of the original conversation POST body as
	// received, frozen before any rewrite. Async/resumed settlement reads it
	// from here; snapshots written before this field existed decode as nil.
	RequestBodyBytes *int64 `json:",omitempty"`
}

// ChatGPTTurnCache is implemented by the shared Redis Gateway cache. Operations
// are atomic across instances and retain the original expiry and price.
type ChatGPTTurnCache interface {
	BindChatGPTDeliveryOwner(context.Context, string, *ChatGPTDeliveryOwner) error
	GetChatGPTDeliveryOwner(context.Context, string) (*ChatGPTDeliveryOwner, error)
	GetChatGPTTurn(context.Context, string) (*ChatGPTTurnSnapshot, error)
	PutChatGPTTurnIfAbsent(context.Context, string, *ChatGPTTurnSnapshot, time.Duration) (*ChatGPTTurnSnapshot, error)
	BindChatGPTResume(context.Context, string, string) error
	GetChatGPTResume(context.Context, string) (*ChatGPTTurnSnapshot, error)
	CompleteChatGPTTurn(context.Context, string) error
	MarkChatGPTTurnTerminal(context.Context, string) error
	MergeChatGPTTurnImages(context.Context, string, ChatGPTImageEvidence) (*ChatGPTTurnSnapshot, error)
	SealChatGPTTurnBilling(context.Context, string) (*ChatGPTTurnSnapshot, error)
	SetChatGPTTurnAsyncStatus(context.Context, string, int) (*ChatGPTTurnSnapshot, error)
	BindChatGPTUpdates(context.Context, string, string, string) error
	ListChatGPTUpdateAccounts(context.Context, string) ([]int64, error)
}

type ChatGPTTurnScope struct{ UserID, APIKeyID, GroupID int64 }

func (s ChatGPTTurnScope) namespace() string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("chatgpt-turn-scope-v1:%d:%d:%d", s.UserID, s.APIKeyID, s.GroupID)))
	return hex.EncodeToString(digest[:])
}

func (s ChatGPTTurnScope) TurnKey(identity ChatGPTTurnBillingIdentity) string {
	digest := sha256.Sum256([]byte(identity.RequestID))
	return fmt.Sprintf("chatgpt:turn:{%s}:%x", s.namespace(), digest)
}

func (s ChatGPTTurnScope) ResumeKey(conversationID string) string {
	digest := sha256.Sum256([]byte(strings.TrimSpace(conversationID)))
	return fmt.Sprintf("chatgpt:resume:{%s}:%x", s.namespace(), digest)
}

func (s ChatGPTTurnScope) UpdatesKey() string {
	return fmt.Sprintf("chatgpt:updates:{%s}", s.namespace())
}

func (s ChatGPTTurnScope) TopicKey(topic string) string {
	digest := sha256.Sum256([]byte(topic))
	return fmt.Sprintf("chatgpt:topic:{%s}:%x", s.namespace(), digest)
}

func (s ChatGPTTurnScope) AssetKey(digest string) string {
	return fmt.Sprintf("chatgpt:asset:{%s}:%s", s.namespace(), digest)
}

func ChatGPTAssetLookupHashes(fileID string) []string {
	return []string{chatGPTImageDigest("sediment://" + fileID), chatGPTImageDigest("file-service://" + fileID), chatGPTImageDigest(fileID)}
}

func MergeChatGPTDeliveryImages(ctx context.Context, cache ChatGPTTurnCache, scope ChatGPTTurnScope, turn *ChatGPTTurnSnapshot, images ChatGPTImageEvidence) (*ChatGPTTurnSnapshot, error) {
	updated, err := cache.MergeChatGPTTurnImages(ctx, scope.TurnKey(turn.Identity), images)
	if err != nil {
		return nil, err
	}
	if err := BindChatGPTDeliveryAssets(ctx, cache, scope, updated, updated.Images); err != nil {
		return nil, err
	}
	return updated, nil
}

// A conversation update may replay an older branch. It establishes download
// ownership; only a verified current-branch snapshot adds its images to a bill.
func BindChatGPTDeliveryAssets(ctx context.Context, cache ChatGPTTurnCache, scope ChatGPTTurnScope, turn *ChatGPTTurnSnapshot, images ChatGPTImageEvidence) error {
	if err := BindChatGPTOwnedDeliveryAssets(ctx, cache, scope, turn.AccountID, images); err != nil {
		return err
	}
	for _, digest := range images.AssetHashes {
		if err := cache.BindChatGPTResume(ctx, scope.AssetKey(digest), scope.TurnKey(turn.Identity)); err != nil {
			return err
		}
	}
	return nil
}

func ValidChatGPTUpdateTopic(topic string) bool {
	return len(topic) <= 512 && (strings.HasPrefix(topic, "conversation-") || strings.HasPrefix(topic, "conv-turn-low-ttl-")) && ValidChatGPTMetadataValue(topic, 512)
}

// Desktop subscribes to both catalogs on the same transport. Neither catalog
// grants account-wide visibility: each delivered event still needs an owner.
func ChatGPTConversationUpdateTopic(topic string) bool {
	return topic == "conversations" || topic == "alder-conversations"
}

func ChatGPTUserMessageHash(body []byte) string {
	messages := gjson.GetBytes(body, "messages").Array()
	if len(messages) == 0 {
		return ""
	}
	return ChatGPTMessageIDHash(messages[len(messages)-1].Get("id").String())
}

func ChatGPTMessageIDHash(id string) string {
	if id == "" || len(id) > 512 {
		return ""
	}
	digest := sha256.Sum256([]byte("chatgpt-message-id-v1\x00" + id))
	return hex.EncodeToString(digest[:])
}

func ChatGPTRequestMetadata(body []byte) (model, effort string) {
	return strings.TrimSpace(gjson.GetBytes(body, "model").String()),
		strings.TrimSpace(gjson.GetBytes(body, "thinking_effort").String())
}

func ValidChatGPTMetadataValue(value string, limit int) bool {
	if len(value) > limit {
		return false
	}
	for _, c := range value {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || strings.ContainsRune("-_.:/", c) {
			continue
		}
		return false
	}
	return true
}

// ResolveChatGPTResumeConversation validates only delivery-control semantics.
// Unknown extension fields are preserved; new generation inputs are rejected.
func ResolveChatGPTResumeConversation(body []byte) (string, error) {
	for _, key := range []string{"messages", "input", "prompt", "tools", "model", "instructions"} {
		if gjson.GetBytes(body, key).Exists() {
			return "", errors.New("resume contains generation inputs")
		}
	}
	id := gjson.GetBytes(body, "conversation_id")
	if id.Type != gjson.String || strings.TrimSpace(id.String()) == "" || len(id.String()) > 512 {
		return "", errors.New("resume requires a conversation identity")
	}
	return strings.TrimSpace(id.String()), nil
}

func (s *OpenAIGatewayService) ChatGPTTurnCache() (ChatGPTTurnCache, error) {
	if s == nil {
		return nil, errors.New("native Chat turn cache unavailable")
	}
	if cache, ok := s.cache.(ChatGPTTurnCache); ok {
		return cache, nil
	}
	// Live gateways require shared storage. Redis errors never fall back locally.
	if s.cfg == nil || (s.cfg.RunMode != config.RunModeSimple && strings.TrimSpace(s.cfg.Gateway.OpenAIChatUpstreamBaseURL) == "") {
		return nil, errors.New("shared native Chat turn cache unavailable")
	}
	s.chatGPTTurnCacheOnce.Do(func() { s.chatGPTTurnMemoryCache = NewChatGPTMemoryTurnCache() })
	return s.chatGPTTurnMemoryCache, nil
}

// SelectChatGPTBoundAccount never fails over a resume to another provider
// account. The owner must still be schedulable in the authenticated group.
func (s *OpenAIGatewayService) SelectChatGPTBoundAccount(ctx context.Context, groupID *int64, ownerID int64) (*AccountSelectionResult, error) {
	account, err := s.GetChatGPTBoundAccount(ctx, groupID, ownerID)
	if err != nil {
		return nil, err
	}
	max := account.Concurrency
	if max < 1 {
		max = 1
	}
	selection := &AccountSelectionResult{Account: account, WaitPlan: &AccountWaitPlan{AccountID: account.ID, MaxConcurrency: max, Timeout: 30 * time.Second, MaxWaiting: 3}}
	if s.concurrencyService != nil {
		acquired, err := s.concurrencyService.AcquireAccountSlot(ctx, account.ID, max)
		if err != nil {
			return nil, err
		}
		if acquired.Acquired {
			selection.Acquired, selection.ReleaseFunc = true, acquired.ReleaseFunc
		}
	}
	return selection, nil
}

// Read-only delivery checks account eligibility without holding a model slot.
// When the owner cannot serve the group, the error is a
// *ChatGPTBoundAccountUnavailableError so callers can tell a temporary
// cooldown (keep the binding, retry later) from a stale binding.
func (s *OpenAIGatewayService) GetChatGPTBoundAccount(ctx context.Context, groupID *int64, ownerID int64) (*Account, error) {
	if s == nil || s.accountRepo == nil || groupID == nil || ownerID <= 0 {
		return nil, ErrNoAvailableAccounts
	}
	// Deny wins over every other classification and must be Permanent: an
	// unclassified error would keep the owner as a usable affinity and leave
	// the device stuck on an account it may never use.
	if AccountDeniedForRequest(ctx, ownerID) {
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonDenied}
	}
	accounts, err := s.accountRepo.ListSchedulableByGroupIDAndPlatform(ctx, *groupID, PlatformOpenAI)
	if err != nil {
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountStore, Reason: ChatGPTBoundReasonStoreError, Err: err}
	}
	listed := false
	for _, candidate := range accounts {
		if candidate.ID == ownerID {
			listed = true
			break
		}
	}
	account, err := s.accountRepo.GetByID(ctx, ownerID)
	if err != nil {
		if errors.Is(err, ErrAccountNotFound) {
			return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonNotFound}
		}
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountStore, Reason: ChatGPTBoundReasonStoreError, Err: err}
	}
	if account == nil || account.ID != ownerID {
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonNotFound}
	}
	if !accountAllowsUser(ctx, account) {
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonDenied}
	}
	now := time.Now()
	if unavailable := ClassifyChatGPTBoundAccount(account, *groupID, now); unavailable != nil {
		unavailable.AccountID = ownerID
		return nil, unavailable
	}
	if !account.AllowsClientOS(GetClientOSFamily(ctx)) {
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonDenied}
	}
	if err := s.verifyChatGPTBoundAccountMarketAccess(ctx, groupID, account); err != nil {
		if errors.Is(err, errMarketAdmissionStore) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountStore, Reason: ChatGPTBoundReasonStoreError, Err: err}
		}
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountPermanent, Reason: ChatGPTBoundReasonDenied, Err: err}
	}
	if !listed || !account.IsSchedulable() {
		// The row looks eligible but the group query excluded it: a cooldown
		// ended between the reads or the clocks disagree. Retry shortly.
		return nil, &ChatGPTBoundAccountUnavailableError{AccountID: ownerID, Kind: ChatGPTBoundAccountTemporary, Reason: ChatGPTBoundReasonScheduleRace, RetryAt: now.Add(chatGPTBoundScheduleRaceRetry)}
	}
	return account, nil
}

// verifyChatGPTBoundAccountMarketAccess ensures a bound native ChatGPT
// conversation never uses a market-listed account (hosted self-use exclusivity)
// and never bypasses market admission on a market tier.
func (s *OpenAIGatewayService) verifyChatGPTBoundAccountMarketAccess(ctx context.Context, groupID *int64, account *Account) error {
	if s == nil || account == nil {
		return nil
	}
	group := s.openAIMarketGroupFor(ctx, groupID)
	if group != nil && group.MarketTier {
		// Native ChatGPT Chat uses fixed-turn accounting rather than market
		// buyer admission/settlement; refuse listed or market-tier bypasses.
		return ErrMarketAdmissionRejected
	}
	if s.market == nil {
		return nil
	}
	if s.market.marketAccountListed(account) {
		if multiPlatformOwnerCandidate(ctx, account, group) != nil {
			markMarketSharedEvidence(ctx)
		}
		return ErrMarketListingInvalidated
	}
	if group != nil && group.UsesHostedUsage() && group.IsExclusive && !group.MarketTier && account.OwnerUserID != nil {
		if err := s.market.VerifyHostedOwnerNotListed(ctx, account, group, s.isRunModeSimple()); err != nil {
			return err
		}
	}
	return nil
}

// VerifyChatGPTBoundMarketSafety runs the authoritative pre-send hosted-owner
// and market-listing check right before ForwardChatGPTConversation sends
// upstream (defense in depth alongside GetChatGPTBoundAccount).
func (s *OpenAIGatewayService) VerifyChatGPTBoundMarketSafety(ctx context.Context, apiKey *APIKey, account *Account) error {
	if s == nil || account == nil {
		return nil
	}
	var groupID *int64
	if apiKey != nil {
		groupID = apiKey.GroupID
	}
	return s.verifyChatGPTBoundAccountMarketAccess(ctx, groupID, account)
}

type chatGPTMemoryEntry struct {
	snapshot ChatGPTTurnSnapshot
	expires  time.Time
}
type chatGPTMemoryAlias struct {
	turnKey string
	expires time.Time
}

func cloneChatGPTTurnSnapshot(input ChatGPTTurnSnapshot) *ChatGPTTurnSnapshot {
	copy := input
	copy.Images.AssetHashes = append([]string(nil), input.Images.AssetHashes...)
	copy.Images.AssetSizes = append([]string(nil), input.Images.AssetSizes...)
	copy.ImagePricesUSD = CloneChatGPTImagePrices(input.ImagePricesUSD)
	if input.ImageBilling != nil {
		billing := *input.ImageBilling
		copy.ImageBilling = &billing
	}
	copy.RequestBodyBytes = cloneInt64Ptr(input.RequestBodyBytes)
	return &copy
}

type chatGPTMemoryTurnCache struct {
	mu             sync.Mutex
	turns          map[string]chatGPTMemoryEntry
	aliases        map[string]chatGPTMemoryAlias
	updateAccounts map[string]map[int64]time.Time
	uploads        map[string]chatGPTMemoryUpload
	deliveryOwners map[string]chatGPTMemoryDeliveryOwner
}

func NewChatGPTMemoryTurnCache() ChatGPTTurnCache {
	return &chatGPTMemoryTurnCache{turns: make(map[string]chatGPTMemoryEntry), aliases: make(map[string]chatGPTMemoryAlias), updateAccounts: make(map[string]map[int64]time.Time), uploads: make(map[string]chatGPTMemoryUpload), deliveryOwners: make(map[string]chatGPTMemoryDeliveryOwner)}
}
func (s *chatGPTMemoryTurnCache) cleanup() {
	now := time.Now()
	for key, entry := range s.deliveryOwners {
		if !now.Before(entry.expires) {
			delete(s.deliveryOwners, key)
		}
	}
	for key, upload := range s.uploads {
		if !now.Before(upload.expires) {
			delete(s.uploads, key)
		}
	}
	for key, entry := range s.turns {
		if !now.Before(entry.expires) {
			delete(s.turns, key)
		}
	}
	for key, alias := range s.aliases {
		if !now.Before(alias.expires) {
			delete(s.aliases, key)
		}
	}
	for key, accounts := range s.updateAccounts {
		for account, expiry := range accounts {
			if !now.Before(expiry) {
				delete(accounts, account)
			}
		}
		if len(accounts) == 0 {
			delete(s.updateAccounts, key)
		}
	}
}
func (s *chatGPTMemoryTurnCache) GetChatGPTTurn(_ context.Context, key string) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	if entry, ok := s.turns[key]; ok {
		return cloneChatGPTTurnSnapshot(entry.snapshot), nil
	}
	return nil, nil
}
func (s *chatGPTMemoryTurnCache) PutChatGPTTurnIfAbsent(_ context.Context, key string, input *ChatGPTTurnSnapshot, ttl time.Duration) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	if entry, ok := s.turns[key]; ok {
		return cloneChatGPTTurnSnapshot(entry.snapshot), nil
	}
	if len(s.turns) >= 4096 {
		return nil, errors.New("native Chat replay cache is full")
	}
	snapshot := cloneChatGPTTurnSnapshot(*input)
	s.turns[key] = chatGPTMemoryEntry{*snapshot, time.Now().Add(ttl)}
	return cloneChatGPTTurnSnapshot(*snapshot), nil
}

func (s *chatGPTMemoryTurnCache) MergeChatGPTTurnImages(_ context.Context, key string, images ChatGPTImageEvidence) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[key]
	if !ok {
		return nil, errors.New("native Chat turn context expired")
	}
	entry.snapshot.Images = MergeChatGPTImageEvidence(entry.snapshot.Images, images)
	s.turns[key] = entry
	return cloneChatGPTTurnSnapshot(entry.snapshot), nil
}

func (s *chatGPTMemoryTurnCache) SealChatGPTTurnBilling(_ context.Context, key string) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[key]
	if !ok {
		return nil, errors.New("native Chat turn context expired")
	}
	if entry.snapshot.AsyncPending && entry.snapshot.ImageBilling == nil {
		return nil, ErrChatGPTTurnPending
	}
	if entry.snapshot.ImageBilling == nil {
		billing, err := CalculateChatGPTImageBilling(entry.snapshot.Images, entry.snapshot.ImagePricesUSD)
		if err != nil {
			return nil, err
		}
		entry.snapshot.ImageBilling = billing
	}
	entry.snapshot.TerminalSeen = true
	s.turns[key] = entry
	return cloneChatGPTTurnSnapshot(entry.snapshot), nil
}

func (s *chatGPTMemoryTurnCache) SetChatGPTTurnAsyncStatus(_ context.Context, key string, status int) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[key]
	if !ok {
		return nil, errors.New("native Chat turn context expired")
	}
	if entry.snapshot.ImageBilling == nil {
		entry.snapshot.AsyncPending = ChatGPTAsyncPending(status)
		s.turns[key] = entry
	}
	return cloneChatGPTTurnSnapshot(entry.snapshot), nil
}
func (s *chatGPTMemoryTurnCache) BindChatGPTResume(_ context.Context, aliasKey, turnKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	return s.bindResume(aliasKey, turnKey)
}

func (s *chatGPTMemoryTurnCache) bindResume(aliasKey, turnKey string) error {
	entry, ok := s.turns[turnKey]
	if !ok {
		return errors.New("native Chat turn context expired")
	}
	if old, ok := s.aliases[aliasKey]; ok && old.turnKey != turnKey {
		if prior, ok := s.turns[old.turnKey]; ok && !prior.snapshot.Completed && !prior.snapshot.TerminalSeen {
			return errors.New("another Chat turn is pending")
		}
	}
	if _, ok := s.aliases[aliasKey]; !ok && len(s.aliases) >= 4096 {
		return errors.New("native Chat replay aliases are full")
	}
	s.aliases[aliasKey] = chatGPTMemoryAlias{turnKey, entry.expires}
	return nil
}

func (s *chatGPTMemoryTurnCache) BindChatGPTUpdates(_ context.Context, aliasKey, turnKey, indexKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[turnKey]
	if !ok {
		return errors.New("native Chat turn context expired")
	}
	accounts := s.updateAccounts[indexKey]
	if len(accounts) >= 16 {
		if _, exists := accounts[entry.snapshot.AccountID]; !exists {
			return errors.New("native Chat update account limit exceeded")
		}
	}
	if accounts == nil && len(s.updateAccounts) >= 4096 {
		return errors.New("native Chat update scopes are full")
	}
	if err := s.bindResume(aliasKey, turnKey); err != nil {
		return err
	}
	if accounts == nil {
		accounts = make(map[int64]time.Time)
		s.updateAccounts[indexKey] = accounts
	}
	if entry.expires.After(accounts[entry.snapshot.AccountID]) {
		accounts[entry.snapshot.AccountID] = entry.expires
	}
	return nil
}

func (s *chatGPTMemoryTurnCache) ListChatGPTUpdateAccounts(_ context.Context, indexKey string) ([]int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	accounts := make([]int64, 0, len(s.updateAccounts[indexKey]))
	for account := range s.updateAccounts[indexKey] {
		accounts = append(accounts, account)
	}
	return accounts, nil
}
func (s *chatGPTMemoryTurnCache) GetChatGPTResume(_ context.Context, key string) (*ChatGPTTurnSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	alias, ok := s.aliases[key]
	if !ok {
		return nil, nil
	}
	entry, ok := s.turns[alias.turnKey]
	if !ok {
		return nil, nil
	}
	return cloneChatGPTTurnSnapshot(entry.snapshot), nil
}
func (s *chatGPTMemoryTurnCache) CompleteChatGPTTurn(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[key]
	if !ok {
		return errors.New("native Chat turn context expired")
	}
	entry.snapshot.Completed = true
	s.turns[key] = entry
	return nil
}

func (s *chatGPTMemoryTurnCache) MarkChatGPTTurnTerminal(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanup()
	entry, ok := s.turns[key]
	if !ok {
		return errors.New("native Chat turn context expired")
	}
	entry.snapshot.TerminalSeen = true
	s.turns[key] = entry
	return nil
}
