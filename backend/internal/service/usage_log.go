package service

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
)

const (
	BillingTypeBalance      int8 = 0 // 钱包余额
	BillingTypeSubscription int8 = 1 // 订阅套餐
)

type RequestType int16

const (
	RequestTypeUnknown RequestType = 0
	RequestTypeSync    RequestType = 1
	RequestTypeStream  RequestType = 2
	RequestTypeWSV2    RequestType = 3
)

func (t RequestType) IsValid() bool {
	switch t {
	case RequestTypeUnknown, RequestTypeSync, RequestTypeStream, RequestTypeWSV2:
		return true
	default:
		return false
	}
}

func (t RequestType) Normalize() RequestType {
	if t.IsValid() {
		return t
	}
	return RequestTypeUnknown
}

func (t RequestType) String() string {
	switch t.Normalize() {
	case RequestTypeSync:
		return "sync"
	case RequestTypeStream:
		return "stream"
	case RequestTypeWSV2:
		return "ws_v2"
	default:
		return "unknown"
	}
}

func RequestTypeFromInt16(v int16) RequestType {
	return RequestType(v).Normalize()
}

func ParseUsageRequestType(value string) (RequestType, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "unknown":
		return RequestTypeUnknown, nil
	case "sync":
		return RequestTypeSync, nil
	case "stream":
		return RequestTypeStream, nil
	case "ws_v2":
		return RequestTypeWSV2, nil
	default:
		return RequestTypeUnknown, fmt.Errorf("invalid request_type, allowed values: unknown, sync, stream, ws_v2")
	}
}

func RequestTypeFromLegacy(stream bool, openAIWSMode bool) RequestType {
	if openAIWSMode {
		return RequestTypeWSV2
	}
	if stream {
		return RequestTypeStream
	}
	return RequestTypeSync
}

func ApplyLegacyRequestFields(requestType RequestType, fallbackStream bool, fallbackOpenAIWSMode bool) (stream bool, openAIWSMode bool) {
	switch requestType.Normalize() {
	case RequestTypeSync:
		return false, false
	case RequestTypeStream:
		return true, false
	case RequestTypeWSV2:
		return true, true
	default:
		return fallbackStream, fallbackOpenAIWSMode
	}
}

type UsageLog struct {
	SmartSwitch           *domain.KeySmartSwitchTrace
	ModerationRef         *InputModerationUsageRef
	ModerationEvents      []UsageModerationEvent
	ModerationResult      *InputModerationResult
	ModerationUnavailable bool
	ID                    int64
	UserID                int64
	APIKeyID              int64
	AccountID             int64
	RequestID             string
	SessionID             *string
	Model                 string
	// UpstreamModel is the actual model sent to the upstream provider after mapping.
	// Nil means no mapping was applied (requested model was used as-is).
	UpstreamModel *string
	// StopReason is the sanitized Anthropic-native upstream stop_reason.
	// Nil means not reported, not applicable (non-Anthropic platforms) or invalid.
	StopReason *string
	// RequestBodyBytes is the inbound client request payload size as received
	// (HTTP body bytes before decompression/normalization; for Responses
	// WebSocket the turn's response.create message). Admin diagnostics only;
	// never used for billing. Nil means unknown; 0 means a genuinely empty body.
	RequestBodyBytes *int64
	// RequestDecodedBodyBytes is the decoded inbound body size (after
	// Content-Encoding gzip/zstd decoding, before any rewrite) of a Claude
	// Messages request; equal to RequestBodyBytes for a plain body. Admin
	// diagnostics only. Nil = not recorded (other routes, older rows).
	RequestDecodedBodyBytes *int64
	// DeviceHash is the lowercase hex SHA-256 of the trimmed inbound
	// metadata.user_id device_id (StatusDeviceHash), captured on the request
	// before the async enqueue. Public availability statistics only; never
	// returned by any API. Nil = no device id (SQL NULL).
	DeviceHash *string
	// AccountOwnerUserID is the hosted owner snapshot read from accounts by the
	// usage INSERT statement itself (see usage_log_repo). Read-only on this
	// struct: inserts ignore any value set here. Nil = platform account or a
	// row written before migration 128.
	AccountOwnerUserID *int64
	// MarketPricingMode is usage_logs.market_pricing_mode: "ask" / "fixed"
	// for a market (shared_sale) row, nil otherwise. On an ask row
	// RateMultiplier is the locked ask.
	MarketPricingMode *string
	// ClientAttestation is the SAIAI client proof status (clientproof.Status).
	// Nil means not collected: the final group's policy is off.
	ClientAttestation *int16
	// ClientEntrypoint is set when an observe group found the request's
	// Claude entrypoint non-compliant but still served it. Nil otherwise
	// (compliant, exempted, policy off, or not /v1/messages). Admin-only.
	ClientEntrypoint *ClientEntrypointFlag
	// ServiceTier records the OpenAI service tier used for billing, e.g. "priority" / "flex".
	ServiceTier *string
	// ReasoningEffort is the request's reasoning effort level.
	// Nil means not provided / not applicable.
	ReasoningEffort *string
	// ReasoningEffortEffective is a display/query enrichment. It equals
	// ReasoningEffort when present, or may be inherited from a nearby primary
	// stream request in the same session for auxiliary sync requests.
	ReasoningEffortEffective *string
	ReasoningEffortInherited bool
	// InboundEndpoint is the client-facing API endpoint path, e.g. /v1/chat/completions.
	InboundEndpoint *string
	// UpstreamEndpoint is the normalized upstream endpoint path, e.g. /v1/responses.
	UpstreamEndpoint *string

	GroupID        *int64
	SubscriptionID *int64

	InputTokens         int
	OutputTokens        int
	CacheCreationTokens int
	CacheReadTokens     int

	CacheCreation5mTokens int `gorm:"column:cache_creation_5m_tokens"`
	CacheCreation1hTokens int `gorm:"column:cache_creation_1h_tokens"`

	InputCost           float64
	OutputCost          float64
	CacheCreationCost   float64
	CacheCreation5mCost float64
	CacheCreation1hCost float64
	CacheReadCost       float64
	PricingSnapshot     *PricingSnapshot
	TotalCost           float64
	MeteredCost         *float64
	ActualCost          float64
	// ResaleRate is the frozen resale rate of a resale key when the request was
	// admitted (nil = not produced in resale mode); it marks a buyer-visible
	// row. BuyerCost is the pre-computed buyer-facing amount
	// round(TotalCost × group model rate × resale_rate, 8); nil = unavailable.
	ResaleRate          *float64
	BuyerCost           *float64
	RateMultiplier      float64
	ModelRateMultiplier *float64
	// AccountPaygDiscountMultiplier is retained for historical rows created
	// before PAYG discount ownership moved from upstream accounts to users.
	AccountPaygDiscountMultiplier *float64
	UserPaygDiscountMultiplier    *float64
	// AccountRateMultiplier 账号计费倍率快照（nil 表示历史数据，按 1.0 处理）
	AccountRateMultiplier *float64

	BillingType  int8
	RequestType  RequestType
	Stream       bool
	OpenAIWSMode bool
	DurationMs   *int
	FirstTokenMs *int
	UserAgent    *string
	IPAddress    *string

	// Cache TTL Override 标记（管理员强制替换了缓存 TTL 计费）
	CacheTTLOverridden bool

	// 图片生成字段
	ImageCount int
	ImageSize  *string
	MediaType  *string

	CreatedAt time.Time

	User         *User
	APIKey       *APIKey
	Account      *Account
	Group        *Group
	Subscription *UserSubscription

	// Admin-only diagnostic context populated by usage-list queries.
	SessionAccountCount int
	SessionAccounts     []UsageLogSessionAccount
	FailoverEvents      []UsageLogFailoverEvent
}

// IsNativeChatTurn identifies fixed-turn rows without adding schema columns.
func (l *UsageLog) IsNativeChatTurn() bool {
	if l == nil {
		return false
	}
	if l.Model == OpenAIChatGPTTurnBillingModel {
		return true
	}
	if l.InboundEndpoint == nil {
		return false
	}
	return *l.InboundEndpoint == "/chatgpt/backend-api/f/conversation" ||
		*l.InboundEndpoint == "/chatgpt/backend-api/f/conversation/resume"
}

// NativeChatChargeCosts exposes historical, effective charge components. The
// existing input/output cost columns store the Chat fee/image surcharge for
// native turns; they are never estimates of unreported provider token usage.
func (l *UsageLog) NativeChatChargeCosts() (turnCost, imageCost *float64) {
	if !l.IsNativeChatTurn() {
		return nil, nil
	}
	turn, image := l.ActualCost, 0.0
	if l.TotalCost > 0 && l.OutputCost > 0 {
		image = l.OutputCost * (l.ActualCost / l.TotalCost)
		turn = l.ActualCost - image
	}
	return &turn, &image
}

type UsageLogSessionAccount struct {
	ID   int64
	Name string
}

type UsageLogFailoverEvent struct {
	SourceAccountID   int64
	SourceAccountName string
	StatusCode        int
	ErrorType         string
	ErrorSource       string
	Message           string
	Detail            string
	CreatedAt         time.Time
}

func NormalizeUsageSessionID(raw string) *string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil
	}
	if len(value) > 255 {
		value = value[:255]
	}
	return &value
}

func ResolveClaudeUsageSessionID(metadataUserID string, headerSessionID string) *string {
	if parsed := ParseMetadataUserID(strings.TrimSpace(metadataUserID)); parsed != nil {
		if sessionID := NormalizeUsageSessionID(parsed.SessionID); sessionID != nil {
			return sessionID
		}
	}
	return NormalizeUsageSessionID(headerSessionID)
}

func ResolveOpenAIUsageSessionID(headerSessionID string, headerConversationID string, promptCacheKey string) *string {
	if sessionID := NormalizeUsageSessionID(headerSessionID); sessionID != nil {
		return sessionID
	}
	if conversationID := NormalizeUsageSessionID(headerConversationID); conversationID != nil {
		return conversationID
	}
	return NormalizeUsageSessionID(promptCacheKey)
}

func (u *UsageLog) TotalTokens() int {
	return u.InputTokens + u.OutputTokens + u.CacheCreationTokens + u.CacheReadTokens
}

func (u *UsageLog) EffectiveRequestType() RequestType {
	if u == nil {
		return RequestTypeUnknown
	}
	if normalized := u.RequestType.Normalize(); normalized != RequestTypeUnknown {
		return normalized
	}
	return RequestTypeFromLegacy(u.Stream, u.OpenAIWSMode)
}

func (u *UsageLog) SyncRequestTypeAndLegacyFields() {
	if u == nil {
		return
	}
	requestType := u.EffectiveRequestType()
	u.RequestType = requestType
	u.Stream, u.OpenAIWSMode = ApplyLegacyRequestFields(requestType, u.Stream, u.OpenAIWSMode)
}

// InputModerationUsageRef correlates a local request/WS turn to the final billing ID.
// It is captured before request context is detached; it never contains prompt text.
type InputModerationUsageRef struct {
	RequestID, Source string
	TurnNumber        int
}

func CaptureInputModerationUsageRef(ctx context.Context, key *APIKey, source string, turn int) *InputModerationUsageRef {
	// The prefilter writes events on its own (also with moderation off); the
	// reference lets the usage row show them.
	if ctx == nil || key == nil || key.Group == nil || (!key.Group.InputModerationEnabled && !PrefilterEnabledForGroup(key.Group)) {
		return nil
	}
	id, _ := ctx.Value(ctxkey.RequestID).(string)
	if strings.TrimSpace(id) == "" {
		return nil
	}
	return &InputModerationUsageRef{RequestID: truncateModerationText(strings.TrimSpace(id), 128), Source: source, TurnNumber: turn}
}

type UsageModerationEvent struct {
	Categories      []string           `json:"categories"`
	Scores          map[string]float64 `json:"scores"`
	MinConfidence   *int               `json:"min_confidence"`
	Action          string             `json:"action"`
	CountedAsStrike bool               `json:"counted_as_strike"`
	ModelVersion    string             `json:"model_version"`
	// Set only by the risk alert list: viewable evidence rows of this event.
	EventID        int64  `json:"event_id,omitempty"`
	EvidenceCount  int    `json:"evidence_count,omitempty"`
	EvidenceStatus string `json:"evidence_status,omitempty"`
}

// RequestBodyBytesOf freezes the inbound payload size of a body that was just
// read from the client. Callers must invoke it before any decompression,
// normalization or rewrite and pass the scalar along instead of re-measuring.
func RequestBodyBytesOf(body []byte) *int64 {
	size := int64(len(body))
	return &size
}

func cloneInt64Ptr(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}
