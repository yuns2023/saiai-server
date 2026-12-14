package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	pkgopenai "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// semverPattern 预编译 semver 格式校验正则
var semverPattern = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// menuItemIDPattern validates custom menu item IDs: alphanumeric, hyphens, underscores only.
var menuItemIDPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)

func toAPIEndpointDTOs(endpoints []service.APIEndpoint) []dto.APIEndpoint {
	result := make([]dto.APIEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		result = append(result, dto.APIEndpoint{ID: endpoint.ID, Name: endpoint.Name, URL: endpoint.URL, Enabled: endpoint.Enabled})
	}
	return result
}

func normalizeAPIEndpoints(endpoints []dto.APIEndpoint) ([]service.APIEndpoint, error) {
	if len(endpoints) > 8 {
		return nil, fmt.Errorf("too many API endpoints (max 8)")
	}
	result := make([]service.APIEndpoint, 0, len(endpoints))
	seenIDs := make(map[string]struct{}, len(endpoints))
	seenURLs := make(map[string]struct{}, len(endpoints))
	for _, endpoint := range endpoints {
		id := strings.TrimSpace(endpoint.ID)
		name := strings.TrimSpace(endpoint.Name)
		rawURL := strings.TrimSpace(endpoint.URL)
		if id == "" || len(id) > 64 || !menuItemIDPattern.MatchString(id) {
			return nil, fmt.Errorf("API endpoint id must contain only letters, numbers, hyphens, or underscores (max 64 characters)")
		}
		if name == "" || utf8.RuneCountInString(name) > 80 {
			return nil, fmt.Errorf("API endpoint name is required and must be at most 80 characters")
		}
		parsed, err := url.Parse(rawURL)
		if err != nil || parsed.Scheme != "https" || parsed.Host == "" || parsed.User != nil || parsed.RawQuery != "" || parsed.Fragment != "" {
			return nil, fmt.Errorf("API endpoint URL must be an absolute HTTPS URL without credentials, query, or fragment")
		}
		if parsed.Port() != "" && parsed.Port() != "443" {
			return nil, fmt.Errorf("API endpoint URL must use port 443")
		}
		normalizedURL := strings.TrimRight(rawURL, "/")
		if _, ok := seenIDs[id]; ok {
			return nil, fmt.Errorf("duplicate API endpoint id: %s", id)
		}
		if _, ok := seenURLs[normalizedURL]; ok {
			return nil, fmt.Errorf("duplicate API endpoint URL")
		}
		seenIDs[id] = struct{}{}
		seenURLs[normalizedURL] = struct{}{}
		result = append(result, service.APIEndpoint{ID: id, Name: name, URL: normalizedURL, Enabled: endpoint.Enabled})
	}
	return result, nil
}

// generateMenuItemID generates a short random hex ID for a custom menu item.
func generateMenuItemID() (string, error) {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate menu item ID: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// SettingHandler 系统设置处理器
type SettingHandler struct {
	jevSettings         *service.JevSettingsService
	reservedEmails      service.ReservedEmailUserCounter
	pricingUsageReader  service.ModelPricingUsageReader
	pricingRecentMu     sync.Mutex
	pricingRecentAt     time.Time
	pricingRecentModels []string
	settingService      *service.SettingService
	emailService        *service.EmailService
	turnstileService    *service.TurnstileService
	opsService          *service.OpsService
	pricingService      *service.PricingService
	billingService      *service.BillingService
	pricingDrift        *service.PricingDriftService
	pricingConfigMu     sync.Mutex
}

// SetPricingService wires the runtime pricing alias cache.
// SetReservedEmailCounter wires the user counter used before enabling Google / GitHub sign-in.
func (h *SettingHandler) SetReservedEmailCounter(counter service.ReservedEmailUserCounter) {
	h.reservedEmails = counter
}

func (h *SettingHandler) SetPricingService(pricingService *service.PricingService) {
	h.pricingService = pricingService
}

// NewSettingHandler 创建系统设置处理器
func NewSettingHandler(settingService *service.SettingService, emailService *service.EmailService, turnstileService *service.TurnstileService, opsService *service.OpsService) *SettingHandler {
	return &SettingHandler{
		settingService:   settingService,
		emailService:     emailService,
		turnstileService: turnstileService,
		opsService:       opsService,
	}
}

// GetSettings 获取所有系统设置
// GET /api/v1/admin/settings
func (h *SettingHandler) GetSettings(c *gin.Context) {
	settings, err := h.settingService.GetAllSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// Check if ops monitoring is enabled (respects config.ops.enabled)
	opsEnabled := h.opsService != nil && h.opsService.IsMonitoringEnabled(c.Request.Context())
	defaultSubscriptions := make([]dto.DefaultSubscriptionSetting, 0, len(settings.DefaultSubscriptions))
	for _, sub := range settings.DefaultSubscriptions {
		defaultSubscriptions = append(defaultSubscriptions, dto.DefaultSubscriptionSetting{
			GroupID:      sub.GroupID,
			ValidityDays: sub.ValidityDays,
		})
	}

	response.Success(c, dto.SystemSettings{
		RegistrationEnabled:                  settings.RegistrationEnabled,
		EmailVerifyEnabled:                   settings.EmailVerifyEnabled,
		RegistrationEmailSuffixWhitelist:     settings.RegistrationEmailSuffixWhitelist,
		PromoCodeEnabled:                     settings.PromoCodeEnabled,
		PasswordResetEnabled:                 settings.PasswordResetEnabled,
		FrontendURL:                          settings.FrontendURL,
		InvitationCodeEnabled:                settings.InvitationCodeEnabled,
		InvitationCodeHint:                   settings.InvitationCodeHint,
		UserInviteEnabled:                    settings.UserInviteEnabled,
		UserInviteMaxUnused:                  settings.UserInviteMaxUnused,
		UserInviteMaxTotal:                   settings.UserInviteMaxTotal,
		UserInviteMaxPerWeek:                 settings.UserInviteMaxPerWeek,
		RedeemPurchaseSettings:               dto.RedeemPurchaseSettingsFromService(settings),
		HostedSelfOnboardSettings:            dto.HostedSelfOnboardSettingsFromService(settings),
		MarketSettings:                       dto.MarketSettingsFromService(settings),
		InviteRewardSettings:                 dto.InviteRewardSettingsFromService(settings),
		TotpEnabled:                          settings.TotpEnabled,
		TotpEncryptionKeyConfigured:          h.settingService.IsTotpEncryptionKeyConfigured(),
		SMTPHost:                             settings.SMTPHost,
		SMTPPort:                             settings.SMTPPort,
		SMTPUsername:                         settings.SMTPUsername,
		SMTPPasswordConfigured:               settings.SMTPPasswordConfigured,
		SMTPFrom:                             settings.SMTPFrom,
		SMTPFromName:                         settings.SMTPFromName,
		SMTPUseTLS:                           settings.SMTPUseTLS,
		TurnstileEnabled:                     settings.TurnstileEnabled,
		TurnstileSiteKey:                     settings.TurnstileSiteKey,
		TurnstileSecretKeyConfigured:         settings.TurnstileSecretKeyConfigured,
		LinuxDoConnectEnabled:                settings.LinuxDoConnectEnabled,
		LinuxDoConnectClientID:               settings.LinuxDoConnectClientID,
		LinuxDoConnectClientSecretConfigured: settings.LinuxDoConnectClientSecretConfigured,
		LinuxDoConnectRedirectURL:            settings.LinuxDoConnectRedirectURL,
		GoogleOAuthEnabled:                   settings.GoogleOAuthEnabled,
		GoogleOAuthClientID:                  settings.GoogleOAuthClientID,
		GoogleOAuthClientSecretConfigured:    settings.GoogleOAuthClientSecretConfigured,
		GoogleOAuthRedirectURL:               h.socialOAuthRedirectURL(settings, service.SocialOAuthProviderGoogle),
		GitHubOAuthEnabled:                   settings.GitHubOAuthEnabled,
		GitHubOAuthClientID:                  settings.GitHubOAuthClientID,
		GitHubOAuthClientSecretConfigured:    settings.GitHubOAuthClientSecretConfigured,
		GitHubOAuthRedirectURL:               h.socialOAuthRedirectURL(settings, service.SocialOAuthProviderGitHub),
		SiteName:                             settings.SiteName,
		SiteLogo:                             settings.SiteLogo,
		SiteSubtitle:                         settings.SiteSubtitle,
		APIBaseURL:                           settings.APIBaseURL,
		APIEndpoints:                         toAPIEndpointDTOs(settings.APIEndpoints),
		ContactInfo:                          settings.ContactInfo,
		DocURL:                               settings.DocURL,
		HomeContent:                          settings.HomeContent,
		HideCcsImportButton:                  settings.HideCcsImportButton,
		PurchaseSubscriptionEnabled:          settings.PurchaseSubscriptionEnabled,
		PurchaseSubscriptionURL:              settings.PurchaseSubscriptionURL,
		SoraClientEnabled:                    settings.SoraClientEnabled,
		CustomMenuItems:                      dto.ParseCustomMenuItems(settings.CustomMenuItems),
		DefaultConcurrency:                   settings.DefaultConcurrency,
		DefaultBalance:                       settings.DefaultBalance,
		DefaultSubscriptions:                 defaultSubscriptions,
		PricingModelAliases:                  settings.PricingModelAliases,
		EnableModelFallback:                  settings.EnableModelFallback,
		FallbackModelAnthropic:               settings.FallbackModelAnthropic,
		FallbackModelOpenAI:                  settings.FallbackModelOpenAI,
		FallbackModelGemini:                  settings.FallbackModelGemini,
		FallbackModelAntigravity:             settings.FallbackModelAntigravity,
		EnableIdentityPatch:                  settings.EnableIdentityPatch,
		IdentityPatchPrompt:                  settings.IdentityPatchPrompt,
		OpsMonitoringEnabled:                 opsEnabled && settings.OpsMonitoringEnabled,
		OpsRealtimeMonitoringEnabled:         settings.OpsRealtimeMonitoringEnabled,
		OpsQueryModeDefault:                  settings.OpsQueryModeDefault,
		OpsMetricsIntervalSeconds:            settings.OpsMetricsIntervalSeconds,
		MinClaudeCodeVersion:                 settings.MinClaudeCodeVersion,
		MaxClaudeCodeVersion:                 settings.MaxClaudeCodeVersion,
		CodexVersionGateEnabled:              settings.CodexVersionGateEnabled,
		CodexMinVersion:                      settings.CodexMinVersion,
		CodexMaxVersion:                      settings.CodexMaxVersion,
		AllowUngroupedKeyScheduling:          settings.AllowUngroupedKeyScheduling,
		BackendModeEnabled:                   settings.BackendModeEnabled,
		MaintenanceModeEnabled:               settings.MaintenanceModeEnabled,
		MaintenanceMessage:                   settings.MaintenanceMessage,
		ClientBrandName:                      settings.ClientBrandName,
		ClientSetupCommand:                   settings.ClientSetupCommand,
		AITPInstallCodeEnabled:               settings.AITPInstallCodeEnabled,
		StatusPageEnabled:                    settings.StatusPageEnabled,
		StatusAvailabilityEnabled:            settings.StatusAvailabilityEnabled,
		CommunityURL:                         settings.CommunityURL,
		KeyResaleEnabled:                     settings.KeyResaleEnabled,
		AnalyticsGAMeasurementID:             settings.AnalyticsGAMeasurementID,
		AnalyticsCFBeaconToken:               settings.AnalyticsCFBeaconToken,
	})
}

// MaxInvitationCodeHintRunes caps the public "how to get an invitation code" text.
const MaxInvitationCodeHintRunes = 500

// UpdateSettingsRequest 更新设置请求
type UpdateSettingsRequest struct {
	// 注册设置
	RegistrationEnabled              bool     `json:"registration_enabled"`
	EmailVerifyEnabled               bool     `json:"email_verify_enabled"`
	RegistrationEmailSuffixWhitelist []string `json:"registration_email_suffix_whitelist"`
	PromoCodeEnabled                 bool     `json:"promo_code_enabled"`
	PasswordResetEnabled             bool     `json:"password_reset_enabled"`
	FrontendURL                      string   `json:"frontend_url"`
	InvitationCodeEnabled            bool     `json:"invitation_code_enabled"`
	// nil = keep the stored value, so admin clients that predate the field do not wipe it.
	InvitationCodeHint *string `json:"invitation_code_hint"`
	// User-generated invitation codes; nil = keep the stored value.
	UserInviteEnabled    *bool `json:"user_invite_enabled"`
	UserInviteMaxUnused  *int  `json:"user_invite_max_unused"`
	UserInviteMaxTotal   *int  `json:"user_invite_max_total"`
	UserInviteMaxPerWeek *int  `json:"user_invite_max_per_week"`
	TotpEnabled          bool  `json:"totp_enabled"` // TOTP 双因素认证

	// User-bought balance redeem codes; nil = keep the stored value.
	RedeemPurchaseEnabled         *bool    `json:"redeem_purchase_enabled"`
	RedeemPurchaseMinAmount       *float64 `json:"redeem_purchase_min_amount"`
	RedeemPurchaseMaxAmount       *float64 `json:"redeem_purchase_max_amount"`
	RedeemPurchaseWindowMaxAmount *float64 `json:"redeem_purchase_window_max_amount"`
	RedeemPurchaseWindowMaxCount  *int     `json:"redeem_purchase_window_max_count"`

	// Hosted self-onboarding (P2c); nil = keep the stored value.
	HostedSelfOnboardEnabled                   *bool    `json:"hosted_self_onboard_enabled"`
	HostedSelfOnboardExchangeProxyID           *int64   `json:"hosted_self_onboard_exchange_proxy_id"`
	HostedSelfFeeRate                          *float64 `json:"hosted_self_fee_rate"`
	HostedSelfOnboardDefaultConcurrency        *int     `json:"hosted_self_onboard_default_concurrency"`
	HostedSelfOnboardDefaultPriority           *int     `json:"hosted_self_onboard_default_priority"`
	HostedSelfOnboardDefaultDeviceLimit        *int     `json:"hosted_self_onboard_default_device_limit"`
	HostedSelfOnboardDefaultAdmissionsPerCycle *int     `json:"hosted_self_onboard_default_admissions_per_cycle"`
	HostedSelfOnboardDefaultIntervalHours      *int     `json:"hosted_self_onboard_default_interval_hours"`
	HostedSelfOnboardAutoApproveEnabled        *bool    `json:"hosted_self_onboard_auto_approve_enabled"`

	// Sharing market (P3a); nil = keep the stored value.
	marketSettingsRequest

	// Invite rewards; nil = keep the stored value.
	inviteRewardSettingsRequest

	// 邮件服务设置
	SMTPHost     string `json:"smtp_host"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPUsername string `json:"smtp_username"`
	SMTPPassword string `json:"smtp_password"`
	SMTPFrom     string `json:"smtp_from_email"`
	SMTPFromName string `json:"smtp_from_name"`
	SMTPUseTLS   bool   `json:"smtp_use_tls"`

	// Cloudflare Turnstile 设置
	TurnstileEnabled   bool   `json:"turnstile_enabled"`
	TurnstileSiteKey   string `json:"turnstile_site_key"`
	TurnstileSecretKey string `json:"turnstile_secret_key"`

	// LinuxDo Connect OAuth 登录
	LinuxDoConnectEnabled      bool   `json:"linuxdo_connect_enabled"`
	LinuxDoConnectClientID     string `json:"linuxdo_connect_client_id"`
	LinuxDoConnectClientSecret string `json:"linuxdo_connect_client_secret"`
	LinuxDoConnectRedirectURL  string `json:"linuxdo_connect_redirect_url"`

	// Google / GitHub 登录。指针字段：旧客户端不传时保留现值；密钥留空 = 保留现值。
	GoogleOAuthEnabled      *bool   `json:"google_oauth_enabled"`
	GoogleOAuthClientID     *string `json:"google_oauth_client_id"`
	GoogleOAuthClientSecret string  `json:"google_oauth_client_secret"`
	GitHubOAuthEnabled      *bool   `json:"github_oauth_enabled"`
	GitHubOAuthClientID     *string `json:"github_oauth_client_id"`
	GitHubOAuthClientSecret string  `json:"github_oauth_client_secret"`

	// OEM设置
	SiteName                    string                `json:"site_name"`
	SiteLogo                    string                `json:"site_logo"`
	SiteSubtitle                string                `json:"site_subtitle"`
	APIBaseURL                  string                `json:"api_base_url"`
	APIEndpoints                []dto.APIEndpoint     `json:"api_endpoints"`
	ContactInfo                 string                `json:"contact_info"`
	DocURL                      string                `json:"doc_url"`
	HomeContent                 string                `json:"home_content"`
	HideCcsImportButton         bool                  `json:"hide_ccs_import_button"`
	PurchaseSubscriptionEnabled *bool                 `json:"purchase_subscription_enabled"`
	PurchaseSubscriptionURL     *string               `json:"purchase_subscription_url"`
	SoraClientEnabled           bool                  `json:"sora_client_enabled"`
	CustomMenuItems             *[]dto.CustomMenuItem `json:"custom_menu_items"`

	// 默认配置
	DefaultConcurrency   int                              `json:"default_concurrency"`
	DefaultBalance       float64                          `json:"default_balance"`
	DefaultSubscriptions []dto.DefaultSubscriptionSetting `json:"default_subscriptions"`
	PricingModelAliases  map[string]string                `json:"pricing_model_aliases"`

	// Model fallback configuration
	EnableModelFallback      bool   `json:"enable_model_fallback"`
	FallbackModelAnthropic   string `json:"fallback_model_anthropic"`
	FallbackModelOpenAI      string `json:"fallback_model_openai"`
	FallbackModelGemini      string `json:"fallback_model_gemini"`
	FallbackModelAntigravity string `json:"fallback_model_antigravity"`

	// Identity patch configuration (Claude -> Gemini)
	EnableIdentityPatch bool   `json:"enable_identity_patch"`
	IdentityPatchPrompt string `json:"identity_patch_prompt"`

	// Ops monitoring (vNext)
	OpsMonitoringEnabled         *bool   `json:"ops_monitoring_enabled"`
	OpsRealtimeMonitoringEnabled *bool   `json:"ops_realtime_monitoring_enabled"`
	OpsQueryModeDefault          *string `json:"ops_query_mode_default"`
	OpsMetricsIntervalSeconds    *int    `json:"ops_metrics_interval_seconds"`

	MinClaudeCodeVersion string `json:"min_claude_code_version"`
	MaxClaudeCodeVersion string `json:"max_claude_code_version"`

	// Codex version gate; omitted fields keep their current values.
	CodexVersionGateEnabled *bool   `json:"codex_version_gate_enabled"`
	CodexMinVersion         *string `json:"codex_min_version"`
	CodexMaxVersion         *string `json:"codex_max_version"`

	// 分组隔离
	AllowUngroupedKeyScheduling bool `json:"allow_ungrouped_key_scheduling"`

	// Backend Mode
	BackendModeEnabled bool `json:"backend_mode_enabled"`

	MaintenanceModeEnabled *bool   `json:"maintenance_mode_enabled"`
	MaintenanceMessage     *string `json:"maintenance_message"`

	// Client brand; nil = keep the stored value (older admin clients and
	// scripts omit them), "" = clear (original SAIAI texts).
	ClientBrandName    *string `json:"client_brand_name"`
	ClientSetupCommand *string `json:"client_setup_command"`

	// One-time AITP install codes on the Key page; nil = keep the stored value.
	AITPInstallCodeEnabled *bool `json:"aitp_install_code_enabled"`
	// Public status page switch; nil = keep the stored value.
	StatusPageEnabled *bool `json:"status_page_enabled"`
	// Availability section of the status page; nil = keep the stored value.
	StatusAvailabilityEnabled *bool `json:"status_availability_enabled"`
	// Community link (Telegram group, https only, "" clears); nil = keep the stored value.
	CommunityURL *string `json:"community_url"`
	// Per-key resale price switch; nil = keep the stored value.
	KeyResaleEnabled *bool `json:"key_resale_enabled"`
	// Visitor analytics on the AOG user UI ("" clears = off); nil = keep the
	// stored value (older clients and scripts PUT the object without them).
	AnalyticsGAMeasurementID *string `json:"analytics_ga_measurement_id"`
	AnalyticsCFBeaconToken   *string `json:"analytics_cf_beacon_token"`
}

// UpdateSettings 更新系统设置
// PUT /api/v1/admin/settings
func (h *SettingHandler) UpdateSettings(c *gin.Context) {
	h.pricingConfigMu.Lock()
	defer h.pricingConfigMu.Unlock()
	var req UpdateSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	previousSettings, err := h.settingService.GetAllSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	// 验证参数
	if req.DefaultConcurrency < 1 {
		req.DefaultConcurrency = 1
	}
	if req.DefaultBalance < 0 {
		req.DefaultBalance = 0
	}
	if req.SMTPPort <= 0 {
		req.SMTPPort = 587
	}
	req.DefaultSubscriptions = normalizeDefaultSubscriptions(req.DefaultSubscriptions)

	// Turnstile 参数验证
	if req.TurnstileEnabled {
		// 检查必填字段
		if req.TurnstileSiteKey == "" {
			response.BadRequest(c, "Turnstile Site Key is required when enabled")
			return
		}
		// 如果未提供 secret key，使用已保存的值（留空保留当前值）
		if req.TurnstileSecretKey == "" {
			if previousSettings.TurnstileSecretKey == "" {
				response.BadRequest(c, "Turnstile Secret Key is required when enabled")
				return
			}
			req.TurnstileSecretKey = previousSettings.TurnstileSecretKey
		}

		// 当 site_key 或 secret_key 任一变化时验证（避免配置错误导致无法登录）
		siteKeyChanged := previousSettings.TurnstileSiteKey != req.TurnstileSiteKey
		secretKeyChanged := previousSettings.TurnstileSecretKey != req.TurnstileSecretKey
		if siteKeyChanged || secretKeyChanged {
			if err := h.turnstileService.ValidateSecretKey(c.Request.Context(), req.TurnstileSecretKey); err != nil {
				response.ErrorFrom(c, err)
				return
			}
		}
	}

	// TOTP 双因素认证参数验证
	// 只有手动配置了加密密钥才允许启用 TOTP 功能
	if req.TotpEnabled && !previousSettings.TotpEnabled {
		// 尝试启用 TOTP，检查加密密钥是否已手动配置
		if !h.settingService.IsTotpEncryptionKeyConfigured() {
			response.BadRequest(c, "Cannot enable TOTP: TOTP_ENCRYPTION_KEY environment variable must be configured first. Generate a key with 'openssl rand -hex 32' and set it in your environment.")
			return
		}
	}

	// LinuxDo Connect 参数验证
	if req.LinuxDoConnectEnabled {
		req.LinuxDoConnectClientID = strings.TrimSpace(req.LinuxDoConnectClientID)
		req.LinuxDoConnectClientSecret = strings.TrimSpace(req.LinuxDoConnectClientSecret)
		req.LinuxDoConnectRedirectURL = strings.TrimSpace(req.LinuxDoConnectRedirectURL)

		if req.LinuxDoConnectClientID == "" {
			response.BadRequest(c, "LinuxDo Client ID is required when enabled")
			return
		}
		if req.LinuxDoConnectRedirectURL == "" {
			response.BadRequest(c, "LinuxDo Redirect URL is required when enabled")
			return
		}
		if err := config.ValidateAbsoluteHTTPURL(req.LinuxDoConnectRedirectURL); err != nil {
			response.BadRequest(c, "LinuxDo Redirect URL must be an absolute http(s) URL")
			return
		}

		// 如果未提供 client_secret，则保留现有值（如有）。
		if req.LinuxDoConnectClientSecret == "" {
			if previousSettings.LinuxDoConnectClientSecret == "" {
				response.BadRequest(c, "LinuxDo Client Secret is required when enabled")
				return
			}
			req.LinuxDoConnectClientSecret = previousSettings.LinuxDoConnectClientSecret
		}
	}

	// “购买订阅”页面配置验证
	purchaseEnabled := previousSettings.PurchaseSubscriptionEnabled
	if req.PurchaseSubscriptionEnabled != nil {
		purchaseEnabled = *req.PurchaseSubscriptionEnabled
	}
	purchaseURL := previousSettings.PurchaseSubscriptionURL
	if req.PurchaseSubscriptionURL != nil {
		purchaseURL = strings.TrimSpace(*req.PurchaseSubscriptionURL)
	}

	// - 启用时要求 URL 合法且非空
	// - 禁用时允许为空；若提供了 URL 也做基本校验，避免误配置
	if purchaseEnabled {
		if purchaseURL == "" {
			response.BadRequest(c, "Purchase Subscription URL is required when enabled")
			return
		}
		if err := config.ValidateAbsoluteHTTPURL(purchaseURL); err != nil {
			response.BadRequest(c, "Purchase Subscription URL must be an absolute http(s) URL")
			return
		}
	} else if purchaseURL != "" {
		if err := config.ValidateAbsoluteHTTPURL(purchaseURL); err != nil {
			response.BadRequest(c, "Purchase Subscription URL must be an absolute http(s) URL")
			return
		}
	}

	// Frontend URL 验证
	req.FrontendURL = strings.TrimSpace(req.FrontendURL)
	if req.FrontendURL != "" {
		if err := config.ValidateAbsoluteHTTPURL(req.FrontendURL); err != nil {
			response.BadRequest(c, "Frontend URL must be an absolute http(s) URL")
			return
		}
	}

	// Google / GitHub 登录参数验证
	googleOAuth, msg := resolveSocialOAuthUpdate("Google",
		req.GoogleOAuthEnabled, req.GoogleOAuthClientID, req.GoogleOAuthClientSecret,
		previousSettings.GoogleOAuthEnabled, previousSettings.GoogleOAuthClientID, previousSettings.GoogleOAuthClientSecret,
		h.settingService.EffectiveFrontendURL(req.FrontendURL), service.SocialOAuthProviderGoogle)
	if msg != "" {
		response.BadRequest(c, msg)
		return
	}
	githubOAuth, msg := resolveSocialOAuthUpdate("GitHub",
		req.GitHubOAuthEnabled, req.GitHubOAuthClientID, req.GitHubOAuthClientSecret,
		previousSettings.GitHubOAuthEnabled, previousSettings.GitHubOAuthClientID, previousSettings.GitHubOAuthClientSecret,
		h.settingService.EffectiveFrontendURL(req.FrontendURL), service.SocialOAuthProviderGitHub)
	if msg != "" {
		response.BadRequest(c, msg)
		return
	}
	if googleOAuth.enabled && !previousSettings.GoogleOAuthEnabled && !previousSettings.GoogleOAuthEverEnabled {
		if msg := h.syntheticEmailCollision(c.Request.Context(), "Google", service.SocialOAuthProviderGoogle); msg != "" {
			response.BadRequest(c, msg)
			return
		}
	}
	if githubOAuth.enabled && !previousSettings.GitHubOAuthEnabled && !previousSettings.GitHubOAuthEverEnabled {
		if msg := h.syntheticEmailCollision(c.Request.Context(), "GitHub", service.SocialOAuthProviderGitHub); msg != "" {
			response.BadRequest(c, msg)
			return
		}
	}

	// 自定义菜单项验证
	const (
		maxCustomMenuItems    = 20
		maxMenuItemLabelLen   = 50
		maxMenuItemURLLen     = 2048
		maxMenuItemIconSVGLen = 10 * 1024 // 10KB
		maxMenuItemIDLen      = 32
	)

	customMenuJSON := previousSettings.CustomMenuItems
	if req.CustomMenuItems != nil {
		items := *req.CustomMenuItems
		if len(items) > maxCustomMenuItems {
			response.BadRequest(c, "Too many custom menu items (max 20)")
			return
		}
		for i, item := range items {
			if strings.TrimSpace(item.Label) == "" {
				response.BadRequest(c, "Custom menu item label is required")
				return
			}
			if len(item.Label) > maxMenuItemLabelLen {
				response.BadRequest(c, "Custom menu item label is too long (max 50 characters)")
				return
			}
			if strings.TrimSpace(item.URL) == "" {
				response.BadRequest(c, "Custom menu item URL is required")
				return
			}
			if len(item.URL) > maxMenuItemURLLen {
				response.BadRequest(c, "Custom menu item URL is too long (max 2048 characters)")
				return
			}
			if err := config.ValidateAbsoluteHTTPURL(strings.TrimSpace(item.URL)); err != nil {
				response.BadRequest(c, "Custom menu item URL must be an absolute http(s) URL")
				return
			}
			if item.Visibility != "user" && item.Visibility != "admin" {
				response.BadRequest(c, "Custom menu item visibility must be 'user' or 'admin'")
				return
			}
			if len(item.IconSVG) > maxMenuItemIconSVGLen {
				response.BadRequest(c, "Custom menu item icon SVG is too large (max 10KB)")
				return
			}
			// Auto-generate ID if missing
			if strings.TrimSpace(item.ID) == "" {
				id, err := generateMenuItemID()
				if err != nil {
					response.Error(c, http.StatusInternalServerError, "Failed to generate menu item ID")
					return
				}
				items[i].ID = id
			} else if len(item.ID) > maxMenuItemIDLen {
				response.BadRequest(c, "Custom menu item ID is too long (max 32 characters)")
				return
			} else if !menuItemIDPattern.MatchString(item.ID) {
				response.BadRequest(c, "Custom menu item ID contains invalid characters (only a-z, A-Z, 0-9, - and _ are allowed)")
				return
			}
		}
		// ID uniqueness check
		seen := make(map[string]struct{}, len(items))
		for _, item := range items {
			if _, exists := seen[item.ID]; exists {
				response.BadRequest(c, "Duplicate custom menu item ID: "+item.ID)
				return
			}
			seen[item.ID] = struct{}{}
		}
		menuBytes, err := json.Marshal(items)
		if err != nil {
			response.BadRequest(c, "Failed to serialize custom menu items")
			return
		}
		customMenuJSON = string(menuBytes)
	}

	apiEndpoints := previousSettings.APIEndpoints
	if req.APIEndpoints != nil {
		apiEndpoints, err = normalizeAPIEndpoints(req.APIEndpoints)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
	}

	// Ops metrics collector interval validation (seconds).
	if req.OpsMetricsIntervalSeconds != nil {
		v := *req.OpsMetricsIntervalSeconds
		if v < 60 {
			v = 60
		}
		if v > 3600 {
			v = 3600
		}
		req.OpsMetricsIntervalSeconds = &v
	}
	defaultSubscriptions := make([]service.DefaultSubscriptionSetting, 0, len(req.DefaultSubscriptions))
	for _, sub := range req.DefaultSubscriptions {
		defaultSubscriptions = append(defaultSubscriptions, service.DefaultSubscriptionSetting{
			GroupID:      sub.GroupID,
			ValidityDays: sub.ValidityDays,
		})
	}

	// 验证最低版本号格式（空字符串=禁用，或合法 semver）
	if req.MinClaudeCodeVersion != "" {
		if !semverPattern.MatchString(req.MinClaudeCodeVersion) {
			response.Error(c, http.StatusBadRequest, "min_claude_code_version must be empty or a valid semver (e.g. 2.1.63)")
			return
		}
	}

	// 验证最高版本号格式（空字符串=禁用，或合法 semver）
	if req.MaxClaudeCodeVersion != "" {
		if !semverPattern.MatchString(req.MaxClaudeCodeVersion) {
			response.Error(c, http.StatusBadRequest, "max_claude_code_version must be empty or a valid semver (e.g. 3.0.0)")
			return
		}
	}

	// 交叉验证：如果同时设置了最低和最高版本号，最高版本号必须 >= 最低版本号
	if req.MinClaudeCodeVersion != "" && req.MaxClaudeCodeVersion != "" {
		if service.CompareVersions(req.MaxClaudeCodeVersion, req.MinClaudeCodeVersion) < 0 {
			response.Error(c, http.StatusBadRequest, "max_claude_code_version must be greater than or equal to min_claude_code_version")
			return
		}
	}
	codexGateEnabled := previousSettings.CodexVersionGateEnabled
	if req.CodexVersionGateEnabled != nil {
		codexGateEnabled = *req.CodexVersionGateEnabled
	}
	codexMinVersion := previousSettings.CodexMinVersion
	if req.CodexMinVersion != nil {
		codexMinVersion = strings.TrimSpace(*req.CodexMinVersion)
	}
	codexMaxVersion := previousSettings.CodexMaxVersion
	if req.CodexMaxVersion != nil {
		codexMaxVersion = strings.TrimSpace(*req.CodexMaxVersion)
	}
	if msg := validateCodexVersionGateSettings(codexMinVersion, codexMaxVersion); msg != "" {
		response.Error(c, http.StatusBadRequest, msg)
		return
	}
	if req.MaintenanceMessage != nil && utf8.RuneCountInString(strings.TrimSpace(*req.MaintenanceMessage)) > 1000 {
		response.Error(c, http.StatusBadRequest, "maintenance_message must be at most 1000 characters")
		return
	}

	if req.InvitationCodeHint != nil && utf8.RuneCountInString(strings.TrimSpace(*req.InvitationCodeHint)) > MaxInvitationCodeHintRunes {
		response.Error(c, http.StatusBadRequest, "invitation_code_hint must be at most 500 characters")
		return
	}
	invitationCodeHint := previousSettings.InvitationCodeHint
	if req.InvitationCodeHint != nil {
		invitationCodeHint = strings.TrimSpace(*req.InvitationCodeHint)
	}

	userInviteEnabled := previousSettings.UserInviteEnabled
	if req.UserInviteEnabled != nil {
		userInviteEnabled = *req.UserInviteEnabled
	}
	userInviteMaxUnused := previousSettings.UserInviteMaxUnused
	if req.UserInviteMaxUnused != nil {
		if *req.UserInviteMaxUnused < 1 || *req.UserInviteMaxUnused > service.MaxUserInviteMaxUnused {
			response.Error(c, http.StatusBadRequest, fmt.Sprintf("user_invite_max_unused must be between 1 and %d", service.MaxUserInviteMaxUnused))
			return
		}
		userInviteMaxUnused = *req.UserInviteMaxUnused
	}
	userInviteMaxTotal := previousSettings.UserInviteMaxTotal
	if req.UserInviteMaxTotal != nil {
		if *req.UserInviteMaxTotal < 0 || *req.UserInviteMaxTotal > service.MaxUserInviteMaxTotal {
			response.Error(c, http.StatusBadRequest, fmt.Sprintf("user_invite_max_total must be between 0 and %d", service.MaxUserInviteMaxTotal))
			return
		}
		userInviteMaxTotal = *req.UserInviteMaxTotal
	}
	userInviteMaxPerWeek := previousSettings.UserInviteMaxPerWeek
	if req.UserInviteMaxPerWeek != nil {
		if *req.UserInviteMaxPerWeek < 0 || *req.UserInviteMaxPerWeek > service.MaxUserInviteMaxPerWeek {
			response.Error(c, http.StatusBadRequest, fmt.Sprintf("user_invite_max_per_week must be between 0 and %d", service.MaxUserInviteMaxPerWeek))
			return
		}
		userInviteMaxPerWeek = *req.UserInviteMaxPerWeek
	}
	hostedSelfOnboard, msg := resolveHostedSelfOnboardSettings(&req, previousSettings)
	if msg != "" {
		response.Error(c, http.StatusBadRequest, msg)
		return
	}
	market, msg := resolveMarketSettings(&req.marketSettingsRequest, previousSettings)
	if msg != "" {
		response.Error(c, http.StatusBadRequest, msg)
		return
	}
	redeemPurchase, msg := resolveRedeemPurchaseSettings(&req, previousSettings)
	if msg != "" {
		response.Error(c, http.StatusBadRequest, msg)
		return
	}
	inviteReward, msg := resolveInviteRewardSettings(&req.inviteRewardSettingsRequest, previousSettings)
	if msg != "" {
		response.Error(c, http.StatusBadRequest, msg)
		return
	}

	maintenanceEnabled := previousSettings.MaintenanceModeEnabled
	if req.MaintenanceModeEnabled != nil {
		maintenanceEnabled = *req.MaintenanceModeEnabled
	}
	maintenanceMessage := previousSettings.MaintenanceMessage
	if req.MaintenanceMessage != nil {
		maintenanceMessage = *req.MaintenanceMessage
	}

	clientBrandName := previousSettings.ClientBrandName
	if req.ClientBrandName != nil {
		normalized, err := service.NormalizeClientBrandName(*req.ClientBrandName)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		clientBrandName = normalized
	}
	clientSetupCommand := previousSettings.ClientSetupCommand
	if req.ClientSetupCommand != nil {
		normalized, err := service.NormalizeClientSetupCommand(*req.ClientSetupCommand)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		clientSetupCommand = normalized
	}

	aitpInstallCodeEnabled := previousSettings.AITPInstallCodeEnabled
	statusPageEnabled := previousSettings.StatusPageEnabled
	keyResaleEnabled := previousSettings.KeyResaleEnabled
	if req.AITPInstallCodeEnabled != nil {
		aitpInstallCodeEnabled = *req.AITPInstallCodeEnabled
	}
	if req.StatusPageEnabled != nil {
		statusPageEnabled = *req.StatusPageEnabled
	}
	statusAvailabilityEnabled := previousSettings.StatusAvailabilityEnabled
	if req.StatusAvailabilityEnabled != nil {
		statusAvailabilityEnabled = *req.StatusAvailabilityEnabled
	}
	if req.KeyResaleEnabled != nil {
		keyResaleEnabled = *req.KeyResaleEnabled
	}
	communityURL := previousSettings.CommunityURL
	if req.CommunityURL != nil {
		normalized, err := service.NormalizeCommunityURL(*req.CommunityURL)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		communityURL = normalized
	}
	analyticsGAMeasurementID := previousSettings.AnalyticsGAMeasurementID
	if req.AnalyticsGAMeasurementID != nil {
		normalized, err := service.NormalizeAnalyticsGAMeasurementID(*req.AnalyticsGAMeasurementID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		analyticsGAMeasurementID = normalized
	}
	analyticsCFBeaconToken := previousSettings.AnalyticsCFBeaconToken
	if req.AnalyticsCFBeaconToken != nil {
		normalized, err := service.NormalizeAnalyticsCFBeaconToken(*req.AnalyticsCFBeaconToken)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		analyticsCFBeaconToken = normalized
	}

	settings := &service.SystemSettings{
		RegistrationEnabled:              req.RegistrationEnabled,
		EmailVerifyEnabled:               req.EmailVerifyEnabled,
		RegistrationEmailSuffixWhitelist: req.RegistrationEmailSuffixWhitelist,
		PromoCodeEnabled:                 req.PromoCodeEnabled,
		PasswordResetEnabled:             req.PasswordResetEnabled,
		FrontendURL:                      req.FrontendURL,
		InvitationCodeEnabled:            req.InvitationCodeEnabled,
		InvitationCodeHint:               invitationCodeHint,
		UserInviteEnabled:                userInviteEnabled,
		UserInviteMaxUnused:              userInviteMaxUnused,
		UserInviteMaxTotal:               userInviteMaxTotal,
		UserInviteMaxPerWeek:             userInviteMaxPerWeek,
		TotpEnabled:                      req.TotpEnabled,
		SMTPHost:                         req.SMTPHost,
		SMTPPort:                         req.SMTPPort,
		SMTPUsername:                     req.SMTPUsername,
		SMTPPassword:                     req.SMTPPassword,
		SMTPFrom:                         req.SMTPFrom,
		SMTPFromName:                     req.SMTPFromName,
		SMTPUseTLS:                       req.SMTPUseTLS,
		TurnstileEnabled:                 req.TurnstileEnabled,
		TurnstileSiteKey:                 req.TurnstileSiteKey,
		TurnstileSecretKey:               req.TurnstileSecretKey,
		LinuxDoConnectEnabled:            req.LinuxDoConnectEnabled,
		LinuxDoConnectClientID:           req.LinuxDoConnectClientID,
		LinuxDoConnectClientSecret:       req.LinuxDoConnectClientSecret,
		LinuxDoConnectRedirectURL:        req.LinuxDoConnectRedirectURL,
		GoogleOAuthEnabled:               googleOAuth.enabled,
		GoogleOAuthClientID:              googleOAuth.clientID,
		GoogleOAuthClientSecret:          googleOAuth.clientSecret,
		GitHubOAuthEnabled:               githubOAuth.enabled,
		GitHubOAuthClientID:              githubOAuth.clientID,
		GitHubOAuthClientSecret:          githubOAuth.clientSecret,
		SiteName:                         req.SiteName,
		SiteLogo:                         req.SiteLogo,
		SiteSubtitle:                     req.SiteSubtitle,
		APIBaseURL:                       req.APIBaseURL,
		APIEndpoints:                     apiEndpoints,
		ContactInfo:                      req.ContactInfo,
		DocURL:                           req.DocURL,
		HomeContent:                      req.HomeContent,
		HideCcsImportButton:              req.HideCcsImportButton,
		PurchaseSubscriptionEnabled:      purchaseEnabled,
		PurchaseSubscriptionURL:          purchaseURL,
		SoraClientEnabled:                req.SoraClientEnabled,
		CustomMenuItems:                  customMenuJSON,
		DefaultConcurrency:               req.DefaultConcurrency,
		DefaultBalance:                   req.DefaultBalance,
		DefaultSubscriptions:             defaultSubscriptions,
		PricingModelAliases: func() map[string]string {
			if req.PricingModelAliases != nil {
				return req.PricingModelAliases
			}
			return previousSettings.PricingModelAliases
		}(),
		EnableModelFallback:            req.EnableModelFallback,
		FallbackModelAnthropic:         req.FallbackModelAnthropic,
		FallbackModelOpenAI:            req.FallbackModelOpenAI,
		FallbackModelGemini:            req.FallbackModelGemini,
		FallbackModelAntigravity:       req.FallbackModelAntigravity,
		EnableIdentityPatch:            req.EnableIdentityPatch,
		IdentityPatchPrompt:            req.IdentityPatchPrompt,
		MinClaudeCodeVersion:           req.MinClaudeCodeVersion,
		MaxClaudeCodeVersion:           req.MaxClaudeCodeVersion,
		CodexVersionGateEnabled:        codexGateEnabled,
		CodexMinVersion:                codexMinVersion,
		CodexMaxVersion:                codexMaxVersion,
		AllowUngroupedKeyScheduling:    req.AllowUngroupedKeyScheduling,
		BackendModeEnabled:             req.BackendModeEnabled,
		MaintenanceModeEnabled:         maintenanceEnabled,
		MaintenanceMessage:             maintenanceMessage,
		ClientBrandName:                clientBrandName,
		ClientSetupCommand:             clientSetupCommand,
		AITPInstallCodeEnabled:         aitpInstallCodeEnabled,
		StatusPageEnabled:              statusPageEnabled,
		StatusPageEnabledWrite:         req.StatusPageEnabled != nil,
		StatusAvailabilityEnabled:      statusAvailabilityEnabled,
		StatusAvailabilityEnabledWrite: req.StatusAvailabilityEnabled != nil,
		CommunityURL:                   communityURL,
		CommunityURLWrite:              req.CommunityURL != nil,
		AnalyticsGAMeasurementID:       analyticsGAMeasurementID,
		AnalyticsGAMeasurementIDWrite:  req.AnalyticsGAMeasurementID != nil,
		AnalyticsCFBeaconToken:         analyticsCFBeaconToken,
		AnalyticsCFBeaconTokenWrite:    req.AnalyticsCFBeaconToken != nil,
		KeyResaleEnabled:               keyResaleEnabled,
		KeyResaleEnabledWrite:          req.KeyResaleEnabled != nil,
		OpsMonitoringEnabled: func() bool {
			if req.OpsMonitoringEnabled != nil {
				return *req.OpsMonitoringEnabled
			}
			return previousSettings.OpsMonitoringEnabled
		}(),
		OpsRealtimeMonitoringEnabled: func() bool {
			if req.OpsRealtimeMonitoringEnabled != nil {
				return *req.OpsRealtimeMonitoringEnabled
			}
			return previousSettings.OpsRealtimeMonitoringEnabled
		}(),
		OpsQueryModeDefault: func() string {
			if req.OpsQueryModeDefault != nil {
				return *req.OpsQueryModeDefault
			}
			return previousSettings.OpsQueryModeDefault
		}(),
		OpsMetricsIntervalSeconds: func() int {
			if req.OpsMetricsIntervalSeconds != nil {
				return *req.OpsMetricsIntervalSeconds
			}
			return previousSettings.OpsMetricsIntervalSeconds
		}(),
	}

	redeemPurchase.apply(settings)
	settings.InviteReward = inviteReward
	// Only a request that carries an invite_reward_* field writes them, so a
	// save of other settings from a stale page cannot flip the switch back.
	settings.InviteRewardWrite = req.inviteRewardPresent()
	settings.HostedSelfOnboard = hostedSelfOnboard
	settings.HostedSelfOnboardAutoApproveWrite = req.HostedSelfOnboardAutoApproveEnabled != nil
	// Only a request that carries market fields writes the market block, so
	// an unrelated settings save (stale read) cannot flip the switch back.
	if req.present() {
		settings.Market = &market
		settings.MarketFields = req.providedKeys()
	}

	if h.pricingService != nil && req.PricingModelAliases != nil {
		for requestModel, pricingModel := range settings.PricingModelAliases {
			if strings.TrimSpace(requestModel) == "" || strings.TrimSpace(pricingModel) == "" {
				response.BadRequest(c, "Pricing model aliases cannot contain empty model names")
				return
			}
			if h.pricingService.GetModelPricing(pricingModel) == nil {
				response.BadRequest(c, fmt.Sprintf("Pricing model not found: %s", pricingModel))
				return
			}
		}
	}
	if err := h.settingService.UpdateSettings(c.Request.Context(), settings); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if h.pricingService != nil && req.PricingModelAliases != nil {
		h.pricingService.SetModelAliases(settings.PricingModelAliases)
	}

	h.auditSettingsUpdate(c, previousSettings, settings, req)

	// 重新获取设置返回
	updatedSettings, err := h.settingService.GetAllSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	updatedDefaultSubscriptions := make([]dto.DefaultSubscriptionSetting, 0, len(updatedSettings.DefaultSubscriptions))
	for _, sub := range updatedSettings.DefaultSubscriptions {
		updatedDefaultSubscriptions = append(updatedDefaultSubscriptions, dto.DefaultSubscriptionSetting{
			GroupID:      sub.GroupID,
			ValidityDays: sub.ValidityDays,
		})
	}

	response.Success(c, dto.SystemSettings{
		RegistrationEnabled:                  updatedSettings.RegistrationEnabled,
		EmailVerifyEnabled:                   updatedSettings.EmailVerifyEnabled,
		RegistrationEmailSuffixWhitelist:     updatedSettings.RegistrationEmailSuffixWhitelist,
		PromoCodeEnabled:                     updatedSettings.PromoCodeEnabled,
		PasswordResetEnabled:                 updatedSettings.PasswordResetEnabled,
		FrontendURL:                          updatedSettings.FrontendURL,
		InvitationCodeEnabled:                updatedSettings.InvitationCodeEnabled,
		InvitationCodeHint:                   updatedSettings.InvitationCodeHint,
		UserInviteEnabled:                    updatedSettings.UserInviteEnabled,
		UserInviteMaxUnused:                  updatedSettings.UserInviteMaxUnused,
		UserInviteMaxTotal:                   updatedSettings.UserInviteMaxTotal,
		UserInviteMaxPerWeek:                 updatedSettings.UserInviteMaxPerWeek,
		RedeemPurchaseSettings:               dto.RedeemPurchaseSettingsFromService(updatedSettings),
		HostedSelfOnboardSettings:            dto.HostedSelfOnboardSettingsFromService(updatedSettings),
		MarketSettings:                       dto.MarketSettingsFromService(updatedSettings),
		InviteRewardSettings:                 dto.InviteRewardSettingsFromService(updatedSettings),
		TotpEnabled:                          updatedSettings.TotpEnabled,
		TotpEncryptionKeyConfigured:          h.settingService.IsTotpEncryptionKeyConfigured(),
		SMTPHost:                             updatedSettings.SMTPHost,
		SMTPPort:                             updatedSettings.SMTPPort,
		SMTPUsername:                         updatedSettings.SMTPUsername,
		SMTPPasswordConfigured:               updatedSettings.SMTPPasswordConfigured,
		SMTPFrom:                             updatedSettings.SMTPFrom,
		SMTPFromName:                         updatedSettings.SMTPFromName,
		SMTPUseTLS:                           updatedSettings.SMTPUseTLS,
		TurnstileEnabled:                     updatedSettings.TurnstileEnabled,
		TurnstileSiteKey:                     updatedSettings.TurnstileSiteKey,
		TurnstileSecretKeyConfigured:         updatedSettings.TurnstileSecretKeyConfigured,
		LinuxDoConnectEnabled:                updatedSettings.LinuxDoConnectEnabled,
		LinuxDoConnectClientID:               updatedSettings.LinuxDoConnectClientID,
		LinuxDoConnectClientSecretConfigured: updatedSettings.LinuxDoConnectClientSecretConfigured,
		LinuxDoConnectRedirectURL:            updatedSettings.LinuxDoConnectRedirectURL,
		GoogleOAuthEnabled:                   updatedSettings.GoogleOAuthEnabled,
		GoogleOAuthClientID:                  updatedSettings.GoogleOAuthClientID,
		GoogleOAuthClientSecretConfigured:    updatedSettings.GoogleOAuthClientSecretConfigured,
		GoogleOAuthRedirectURL:               h.socialOAuthRedirectURL(updatedSettings, service.SocialOAuthProviderGoogle),
		GitHubOAuthEnabled:                   updatedSettings.GitHubOAuthEnabled,
		GitHubOAuthClientID:                  updatedSettings.GitHubOAuthClientID,
		GitHubOAuthClientSecretConfigured:    updatedSettings.GitHubOAuthClientSecretConfigured,
		GitHubOAuthRedirectURL:               h.socialOAuthRedirectURL(updatedSettings, service.SocialOAuthProviderGitHub),
		SiteName:                             updatedSettings.SiteName,
		SiteLogo:                             updatedSettings.SiteLogo,
		SiteSubtitle:                         updatedSettings.SiteSubtitle,
		APIBaseURL:                           updatedSettings.APIBaseURL,
		APIEndpoints:                         toAPIEndpointDTOs(updatedSettings.APIEndpoints),
		ContactInfo:                          updatedSettings.ContactInfo,
		DocURL:                               updatedSettings.DocURL,
		HomeContent:                          updatedSettings.HomeContent,
		HideCcsImportButton:                  updatedSettings.HideCcsImportButton,
		PurchaseSubscriptionEnabled:          updatedSettings.PurchaseSubscriptionEnabled,
		PurchaseSubscriptionURL:              updatedSettings.PurchaseSubscriptionURL,
		SoraClientEnabled:                    updatedSettings.SoraClientEnabled,
		CustomMenuItems:                      dto.ParseCustomMenuItems(updatedSettings.CustomMenuItems),
		DefaultConcurrency:                   updatedSettings.DefaultConcurrency,
		DefaultBalance:                       updatedSettings.DefaultBalance,
		DefaultSubscriptions:                 updatedDefaultSubscriptions,
		PricingModelAliases:                  updatedSettings.PricingModelAliases,
		EnableModelFallback:                  updatedSettings.EnableModelFallback,
		FallbackModelAnthropic:               updatedSettings.FallbackModelAnthropic,
		FallbackModelOpenAI:                  updatedSettings.FallbackModelOpenAI,
		FallbackModelGemini:                  updatedSettings.FallbackModelGemini,
		FallbackModelAntigravity:             updatedSettings.FallbackModelAntigravity,
		EnableIdentityPatch:                  updatedSettings.EnableIdentityPatch,
		IdentityPatchPrompt:                  updatedSettings.IdentityPatchPrompt,
		OpsMonitoringEnabled:                 updatedSettings.OpsMonitoringEnabled,
		OpsRealtimeMonitoringEnabled:         updatedSettings.OpsRealtimeMonitoringEnabled,
		OpsQueryModeDefault:                  updatedSettings.OpsQueryModeDefault,
		OpsMetricsIntervalSeconds:            updatedSettings.OpsMetricsIntervalSeconds,
		MinClaudeCodeVersion:                 updatedSettings.MinClaudeCodeVersion,
		MaxClaudeCodeVersion:                 updatedSettings.MaxClaudeCodeVersion,
		CodexVersionGateEnabled:              updatedSettings.CodexVersionGateEnabled,
		CodexMinVersion:                      updatedSettings.CodexMinVersion,
		CodexMaxVersion:                      updatedSettings.CodexMaxVersion,
		AllowUngroupedKeyScheduling:          updatedSettings.AllowUngroupedKeyScheduling,
		BackendModeEnabled:                   updatedSettings.BackendModeEnabled,
		ClientBrandName:                      updatedSettings.ClientBrandName,
		ClientSetupCommand:                   updatedSettings.ClientSetupCommand,
		AITPInstallCodeEnabled:               updatedSettings.AITPInstallCodeEnabled,
		StatusPageEnabled:                    updatedSettings.StatusPageEnabled,
		StatusAvailabilityEnabled:            updatedSettings.StatusAvailabilityEnabled,
		CommunityURL:                         updatedSettings.CommunityURL,
		KeyResaleEnabled:                     updatedSettings.KeyResaleEnabled,
		AnalyticsGAMeasurementID:             updatedSettings.AnalyticsGAMeasurementID,
		AnalyticsCFBeaconToken:               updatedSettings.AnalyticsCFBeaconToken,
	})
}

func (h *SettingHandler) auditSettingsUpdate(c *gin.Context, before *service.SystemSettings, after *service.SystemSettings, req UpdateSettingsRequest) {
	if before == nil || after == nil {
		return
	}

	changed := diffSettings(before, after, req)
	if len(changed) == 0 {
		return
	}

	subject, _ := middleware.GetAuthSubjectFromContext(c)
	role, _ := middleware.GetUserRoleFromContext(c)
	log.Printf("AUDIT: settings updated at=%s user_id=%d role=%s changed=%v",
		time.Now().UTC().Format(time.RFC3339),
		subject.UserID,
		role,
		changed,
	)
}

func diffSettings(before *service.SystemSettings, after *service.SystemSettings, req UpdateSettingsRequest) []string {
	changed := make([]string, 0, 20)
	if before.RegistrationEnabled != after.RegistrationEnabled {
		changed = append(changed, "registration_enabled")
	}
	if before.EmailVerifyEnabled != after.EmailVerifyEnabled {
		changed = append(changed, "email_verify_enabled")
	}
	if !equalStringSlice(before.RegistrationEmailSuffixWhitelist, after.RegistrationEmailSuffixWhitelist) {
		changed = append(changed, "registration_email_suffix_whitelist")
	}
	if before.PasswordResetEnabled != after.PasswordResetEnabled {
		changed = append(changed, "password_reset_enabled")
	}
	if before.FrontendURL != after.FrontendURL {
		changed = append(changed, "frontend_url")
	}
	if before.TotpEnabled != after.TotpEnabled {
		changed = append(changed, "totp_enabled")
	}
	if before.SMTPHost != after.SMTPHost {
		changed = append(changed, "smtp_host")
	}
	if before.SMTPPort != after.SMTPPort {
		changed = append(changed, "smtp_port")
	}
	if before.SMTPUsername != after.SMTPUsername {
		changed = append(changed, "smtp_username")
	}
	if req.SMTPPassword != "" {
		changed = append(changed, "smtp_password")
	}
	if before.SMTPFrom != after.SMTPFrom {
		changed = append(changed, "smtp_from_email")
	}
	if before.SMTPFromName != after.SMTPFromName {
		changed = append(changed, "smtp_from_name")
	}
	if before.SMTPUseTLS != after.SMTPUseTLS {
		changed = append(changed, "smtp_use_tls")
	}
	if before.TurnstileEnabled != after.TurnstileEnabled {
		changed = append(changed, "turnstile_enabled")
	}
	if before.TurnstileSiteKey != after.TurnstileSiteKey {
		changed = append(changed, "turnstile_site_key")
	}
	if req.TurnstileSecretKey != "" {
		changed = append(changed, "turnstile_secret_key")
	}
	if before.LinuxDoConnectEnabled != after.LinuxDoConnectEnabled {
		changed = append(changed, "linuxdo_connect_enabled")
	}
	if before.LinuxDoConnectClientID != after.LinuxDoConnectClientID {
		changed = append(changed, "linuxdo_connect_client_id")
	}
	if req.LinuxDoConnectClientSecret != "" {
		changed = append(changed, "linuxdo_connect_client_secret")
	}
	if before.LinuxDoConnectRedirectURL != after.LinuxDoConnectRedirectURL {
		changed = append(changed, "linuxdo_connect_redirect_url")
	}
	if before.GoogleOAuthEnabled != after.GoogleOAuthEnabled {
		changed = append(changed, "google_oauth_enabled")
	}
	if before.GoogleOAuthClientID != after.GoogleOAuthClientID {
		changed = append(changed, "google_oauth_client_id")
	}
	if strings.TrimSpace(req.GoogleOAuthClientSecret) != "" {
		changed = append(changed, "google_oauth_client_secret")
	}
	if before.GitHubOAuthEnabled != after.GitHubOAuthEnabled {
		changed = append(changed, "github_oauth_enabled")
	}
	if before.GitHubOAuthClientID != after.GitHubOAuthClientID {
		changed = append(changed, "github_oauth_client_id")
	}
	if strings.TrimSpace(req.GitHubOAuthClientSecret) != "" {
		changed = append(changed, "github_oauth_client_secret")
	}
	if before.InvitationCodeHint != after.InvitationCodeHint {
		changed = append(changed, "invitation_code_hint")
	}
	if before.UserInviteEnabled != after.UserInviteEnabled {
		changed = append(changed, "user_invite_enabled")
	}
	if before.UserInviteMaxUnused != after.UserInviteMaxUnused {
		changed = append(changed, "user_invite_max_unused")
	}
	if before.UserInviteMaxTotal != after.UserInviteMaxTotal {
		changed = append(changed, "user_invite_max_total")
	}
	if before.UserInviteMaxPerWeek != after.UserInviteMaxPerWeek {
		changed = append(changed, "user_invite_max_per_week")
	}
	changed = append(changed, diffRedeemPurchaseSettings(before, after)...)
	changed = append(changed, diffHostedSelfOnboardSettings(before, after)...)
	changed = append(changed, diffMarketSettings(before, after)...)
	changed = append(changed, diffInviteRewardSettings(before, after)...)
	if before.SiteName != after.SiteName {
		changed = append(changed, "site_name")
	}
	if before.ClientBrandName != after.ClientBrandName {
		changed = append(changed, "client_brand_name")
	}
	if before.ClientSetupCommand != after.ClientSetupCommand {
		changed = append(changed, "client_setup_command")
	}
	if before.AITPInstallCodeEnabled != after.AITPInstallCodeEnabled {
		changed = append(changed, "aitp_install_code_enabled")
	}
	if before.StatusPageEnabled != after.StatusPageEnabled {
		changed = append(changed, "status_page_enabled")
	}
	if before.StatusAvailabilityEnabled != after.StatusAvailabilityEnabled {
		changed = append(changed, "status_availability_enabled")
	}
	if before.CommunityURL != after.CommunityURL {
		changed = append(changed, "community_url")
	}
	if before.AnalyticsGAMeasurementID != after.AnalyticsGAMeasurementID {
		changed = append(changed, "analytics_ga_measurement_id")
	}
	if before.AnalyticsCFBeaconToken != after.AnalyticsCFBeaconToken {
		changed = append(changed, "analytics_cf_beacon_token")
	}
	if before.KeyResaleEnabled != after.KeyResaleEnabled {
		changed = append(changed, "key_resale_enabled")
	}
	if before.SiteLogo != after.SiteLogo {
		changed = append(changed, "site_logo")
	}
	if before.SiteSubtitle != after.SiteSubtitle {
		changed = append(changed, "site_subtitle")
	}
	if before.APIBaseURL != after.APIBaseURL {
		changed = append(changed, "api_base_url")
	}
	if !equalAPIEndpoints(before.APIEndpoints, after.APIEndpoints) {
		changed = append(changed, "api_endpoints")
	}
	if before.ContactInfo != after.ContactInfo {
		changed = append(changed, "contact_info")
	}
	if before.DocURL != after.DocURL {
		changed = append(changed, "doc_url")
	}
	if before.HomeContent != after.HomeContent {
		changed = append(changed, "home_content")
	}
	if before.HideCcsImportButton != after.HideCcsImportButton {
		changed = append(changed, "hide_ccs_import_button")
	}
	if before.DefaultConcurrency != after.DefaultConcurrency {
		changed = append(changed, "default_concurrency")
	}
	if before.DefaultBalance != after.DefaultBalance {
		changed = append(changed, "default_balance")
	}
	if !equalDefaultSubscriptions(before.DefaultSubscriptions, after.DefaultSubscriptions) {
		changed = append(changed, "default_subscriptions")
	}
	if !equalStringMap(before.PricingModelAliases, after.PricingModelAliases) {
		changed = append(changed, "pricing_model_aliases")
	}
	if before.EnableModelFallback != after.EnableModelFallback {
		changed = append(changed, "enable_model_fallback")
	}
	if before.FallbackModelAnthropic != after.FallbackModelAnthropic {
		changed = append(changed, "fallback_model_anthropic")
	}
	if before.FallbackModelOpenAI != after.FallbackModelOpenAI {
		changed = append(changed, "fallback_model_openai")
	}
	if before.FallbackModelGemini != after.FallbackModelGemini {
		changed = append(changed, "fallback_model_gemini")
	}
	if before.FallbackModelAntigravity != after.FallbackModelAntigravity {
		changed = append(changed, "fallback_model_antigravity")
	}
	if before.EnableIdentityPatch != after.EnableIdentityPatch {
		changed = append(changed, "enable_identity_patch")
	}
	if before.IdentityPatchPrompt != after.IdentityPatchPrompt {
		changed = append(changed, "identity_patch_prompt")
	}
	if before.OpsMonitoringEnabled != after.OpsMonitoringEnabled {
		changed = append(changed, "ops_monitoring_enabled")
	}
	if before.OpsRealtimeMonitoringEnabled != after.OpsRealtimeMonitoringEnabled {
		changed = append(changed, "ops_realtime_monitoring_enabled")
	}
	if before.OpsQueryModeDefault != after.OpsQueryModeDefault {
		changed = append(changed, "ops_query_mode_default")
	}
	if before.OpsMetricsIntervalSeconds != after.OpsMetricsIntervalSeconds {
		changed = append(changed, "ops_metrics_interval_seconds")
	}
	if before.MinClaudeCodeVersion != after.MinClaudeCodeVersion {
		changed = append(changed, "min_claude_code_version")
	}
	if before.MaxClaudeCodeVersion != after.MaxClaudeCodeVersion {
		changed = append(changed, "max_claude_code_version")
	}
	if before.CodexVersionGateEnabled != after.CodexVersionGateEnabled {
		changed = append(changed, "codex_version_gate_enabled")
	}
	if before.CodexMinVersion != after.CodexMinVersion {
		changed = append(changed, "codex_min_version")
	}
	if before.CodexMaxVersion != after.CodexMaxVersion {
		changed = append(changed, "codex_max_version")
	}
	if before.AllowUngroupedKeyScheduling != after.AllowUngroupedKeyScheduling {
		changed = append(changed, "allow_ungrouped_key_scheduling")
	}
	if before.BackendModeEnabled != after.BackendModeEnabled {
		changed = append(changed, "backend_mode_enabled")
	}
	if before.PurchaseSubscriptionEnabled != after.PurchaseSubscriptionEnabled {
		changed = append(changed, "purchase_subscription_enabled")
	}
	if before.PurchaseSubscriptionURL != after.PurchaseSubscriptionURL {
		changed = append(changed, "purchase_subscription_url")
	}
	if before.CustomMenuItems != after.CustomMenuItems {
		changed = append(changed, "custom_menu_items")
	}
	return changed
}

func equalStringMap(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for key, value := range a {
		if b[key] != value {
			return false
		}
	}
	return true
}

func normalizeDefaultSubscriptions(input []dto.DefaultSubscriptionSetting) []dto.DefaultSubscriptionSetting {
	if len(input) == 0 {
		return nil
	}
	normalized := make([]dto.DefaultSubscriptionSetting, 0, len(input))
	for _, item := range input {
		if item.GroupID <= 0 || item.ValidityDays <= 0 {
			continue
		}
		if item.ValidityDays > service.MaxValidityDays {
			item.ValidityDays = service.MaxValidityDays
		}
		normalized = append(normalized, item)
	}
	return normalized
}

func equalStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalAPIEndpoints(a, b []service.APIEndpoint) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func equalDefaultSubscriptions(a, b []service.DefaultSubscriptionSetting) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].GroupID != b[i].GroupID || a[i].ValidityDays != b[i].ValidityDays {
			return false
		}
	}
	return true
}

// TestSMTPRequest 测试SMTP连接请求
type TestSMTPRequest struct {
	SMTPHost     string `json:"smtp_host" binding:"required"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPUsername string `json:"smtp_username"`
	SMTPPassword string `json:"smtp_password"`
	SMTPUseTLS   bool   `json:"smtp_use_tls"`
}

// TestSMTPConnection 测试SMTP连接
// POST /api/v1/admin/settings/test-smtp
func (h *SettingHandler) TestSMTPConnection(c *gin.Context) {
	var req TestSMTPRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if req.SMTPPort <= 0 {
		req.SMTPPort = 587
	}

	// 如果未提供密码，从数据库获取已保存的密码
	password := req.SMTPPassword
	if password == "" {
		savedConfig, err := h.emailService.GetSMTPConfig(c.Request.Context())
		if err == nil && savedConfig != nil {
			password = savedConfig.Password
		}
	}

	config := &service.SMTPConfig{
		Host:     req.SMTPHost,
		Port:     req.SMTPPort,
		Username: req.SMTPUsername,
		Password: password,
		UseTLS:   req.SMTPUseTLS,
	}

	err := h.emailService.TestSMTPConnectionWithConfig(config)
	if err != nil {
		response.BadRequest(c, "SMTP connection test failed: "+err.Error())
		return
	}

	response.Success(c, gin.H{"message": "SMTP connection successful"})
}

// SendTestEmailRequest 发送测试邮件请求
type SendTestEmailRequest struct {
	Email        string `json:"email" binding:"required,email"`
	SMTPHost     string `json:"smtp_host" binding:"required"`
	SMTPPort     int    `json:"smtp_port"`
	SMTPUsername string `json:"smtp_username"`
	SMTPPassword string `json:"smtp_password"`
	SMTPFrom     string `json:"smtp_from_email"`
	SMTPFromName string `json:"smtp_from_name"`
	SMTPUseTLS   bool   `json:"smtp_use_tls"`
}

// SendTestEmail 发送测试邮件
// POST /api/v1/admin/settings/send-test-email
func (h *SettingHandler) SendTestEmail(c *gin.Context) {
	var req SendTestEmailRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	if req.SMTPPort <= 0 {
		req.SMTPPort = 587
	}

	// 如果未提供密码，从数据库获取已保存的密码
	password := req.SMTPPassword
	if password == "" {
		savedConfig, err := h.emailService.GetSMTPConfig(c.Request.Context())
		if err == nil && savedConfig != nil {
			password = savedConfig.Password
		}
	}

	config := &service.SMTPConfig{
		Host:     req.SMTPHost,
		Port:     req.SMTPPort,
		Username: req.SMTPUsername,
		Password: password,
		From:     req.SMTPFrom,
		FromName: req.SMTPFromName,
		UseTLS:   req.SMTPUseTLS,
	}

	siteName := h.settingService.GetSiteName(c.Request.Context())
	subject, body := service.BuildTestEmail(siteName)

	if err := h.emailService.SendEmailWithConfig(config, req.Email, subject, body); err != nil {
		response.BadRequest(c, "Failed to send test email: "+err.Error())
		return
	}

	response.Success(c, gin.H{"message": "Test email sent successfully"})
}

// GetAdminAPIKey 获取管理员 API Key 状态
// GET /api/v1/admin/settings/admin-api-key
func (h *SettingHandler) GetAdminAPIKey(c *gin.Context) {
	maskedKey, exists, err := h.settingService.GetAdminAPIKeyStatus(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"exists":     exists,
		"masked_key": maskedKey,
	})
}

// RegenerateAdminAPIKey 生成/重新生成管理员 API Key
// POST /api/v1/admin/settings/admin-api-key/regenerate
func (h *SettingHandler) RegenerateAdminAPIKey(c *gin.Context) {
	key, err := h.settingService.GenerateAdminAPIKey(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{
		"key": key, // 完整 key 只在生成时返回一次
	})
}

// DeleteAdminAPIKey 删除管理员 API Key
// DELETE /api/v1/admin/settings/admin-api-key
func (h *SettingHandler) DeleteAdminAPIKey(c *gin.Context) {
	if err := h.settingService.DeleteAdminAPIKey(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Admin API key deleted"})
}

// GetOverloadCooldownSettings 获取529过载冷却配置
// GET /api/v1/admin/settings/overload-cooldown
func (h *SettingHandler) GetOverloadCooldownSettings(c *gin.Context) {
	settings, err := h.settingService.GetOverloadCooldownSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.OverloadCooldownSettings{
		Enabled:         settings.Enabled,
		CooldownMinutes: settings.CooldownMinutes,
	})
}

// UpdateOverloadCooldownSettingsRequest 更新529过载冷却配置请求
type UpdateOverloadCooldownSettingsRequest struct {
	Enabled         bool `json:"enabled"`
	CooldownMinutes int  `json:"cooldown_minutes"`
}

// UpdateOverloadCooldownSettings 更新529过载冷却配置
// PUT /api/v1/admin/settings/overload-cooldown
func (h *SettingHandler) UpdateOverloadCooldownSettings(c *gin.Context) {
	var req UpdateOverloadCooldownSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	settings := &service.OverloadCooldownSettings{
		Enabled:         req.Enabled,
		CooldownMinutes: req.CooldownMinutes,
	}

	if err := h.settingService.SetOverloadCooldownSettings(c.Request.Context(), settings); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	updatedSettings, err := h.settingService.GetOverloadCooldownSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.OverloadCooldownSettings{
		Enabled:         updatedSettings.Enabled,
		CooldownMinutes: updatedSettings.CooldownMinutes,
	})
}

// GetStreamTimeoutSettings 获取流超时处理配置
// GET /api/v1/admin/settings/stream-timeout
func (h *SettingHandler) GetStreamTimeoutSettings(c *gin.Context) {
	settings, err := h.settingService.GetStreamTimeoutSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.StreamTimeoutSettings{
		Enabled:                settings.Enabled,
		Action:                 settings.Action,
		TempUnschedMinutes:     settings.TempUnschedMinutes,
		ThresholdCount:         settings.ThresholdCount,
		ThresholdWindowMinutes: settings.ThresholdWindowMinutes,
	})
}

// UpdateStreamTimeoutSettingsRequest 更新流超时配置请求
type UpdateStreamTimeoutSettingsRequest struct {
	Enabled                bool   `json:"enabled"`
	Action                 string `json:"action"`
	TempUnschedMinutes     int    `json:"temp_unsched_minutes"`
	ThresholdCount         int    `json:"threshold_count"`
	ThresholdWindowMinutes int    `json:"threshold_window_minutes"`
}

// UpdateStreamTimeoutSettings 更新流超时处理配置
// PUT /api/v1/admin/settings/stream-timeout
func (h *SettingHandler) UpdateStreamTimeoutSettings(c *gin.Context) {
	var req UpdateStreamTimeoutSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	settings := &service.StreamTimeoutSettings{
		Enabled:                req.Enabled,
		Action:                 req.Action,
		TempUnschedMinutes:     req.TempUnschedMinutes,
		ThresholdCount:         req.ThresholdCount,
		ThresholdWindowMinutes: req.ThresholdWindowMinutes,
	}

	if err := h.settingService.SetStreamTimeoutSettings(c.Request.Context(), settings); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	// 重新获取设置返回
	updatedSettings, err := h.settingService.GetStreamTimeoutSettings(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, dto.StreamTimeoutSettings{
		Enabled:                updatedSettings.Enabled,
		Action:                 updatedSettings.Action,
		TempUnschedMinutes:     updatedSettings.TempUnschedMinutes,
		ThresholdCount:         updatedSettings.ThresholdCount,
		ThresholdWindowMinutes: updatedSettings.ThresholdWindowMinutes,
	})
}

// validateCodexVersionGateSettings returns an error message when a Codex
// version bound is not SemVer (prerelease allowed, e.g. 0.165.0-alpha.1) or
// min > max. Empty bounds are unbounded.
func validateCodexVersionGateSettings(minVersion, maxVersion string) string {
	var minParsed, maxParsed pkgopenai.CodexSemver
	var ok bool
	if minVersion != "" {
		if minParsed, ok = pkgopenai.ParseCodexSemver(minVersion); !ok {
			return "codex_min_version must be empty or a valid semver (e.g. 0.164.0)"
		}
	}
	if maxVersion != "" {
		if maxParsed, ok = pkgopenai.ParseCodexSemver(maxVersion); !ok {
			return "codex_max_version must be empty or a valid semver (e.g. 0.170.0)"
		}
	}
	if minVersion != "" && maxVersion != "" && maxParsed.Compare(minParsed) < 0 {
		return "codex_max_version must be greater than or equal to codex_min_version"
	}
	return ""
}

type socialOAuthUpdate struct {
	enabled      bool
	clientID     string
	clientSecret string // empty = keep the stored secret
}

// resolveSocialOAuthUpdate merges a (possibly partial) update with the stored values and
// validates it. Returns a non-empty message for a 400 response.
func resolveSocialOAuthUpdate(
	label string,
	reqEnabled *bool, reqClientID *string, reqSecret string,
	prevEnabled bool, prevClientID, prevSecret string,
	frontendURL string, provider service.SocialOAuthProvider,
) (socialOAuthUpdate, string) {
	out := socialOAuthUpdate{enabled: prevEnabled, clientID: prevClientID, clientSecret: strings.TrimSpace(reqSecret)}
	if reqEnabled != nil {
		out.enabled = *reqEnabled
	}
	if reqClientID != nil {
		out.clientID = strings.TrimSpace(*reqClientID)
	}
	if !out.enabled {
		return out, ""
	}
	if out.clientID == "" {
		return out, label + " Client ID is required when enabled"
	}
	if out.clientSecret == "" && strings.TrimSpace(prevSecret) == "" {
		return out, label + " Client Secret is required when enabled"
	}
	if service.SocialOAuthRedirectURL(frontendURL, provider) == "" {
		return out, label + " sign-in requires Frontend URL to be a bare origin such as https://example.com (no path, query or fragment) to derive the callback URL"
	}
	return out, ""
}

// socialOAuthRedirectURL is the callback URL admins must register with the provider.
func (h *SettingHandler) socialOAuthRedirectURL(settings *service.SystemSettings, provider service.SocialOAuthProvider) string {
	if settings == nil {
		return ""
	}
	return service.SocialOAuthRedirectURL(h.settingService.EffectiveFrontendURL(settings.FrontendURL), provider)
}

// syntheticEmailCollision refuses the first-ever enable of a provider while users already
// hold addresses in its reserved domain (they could be signed into by whoever owns the
// matching provider account). Fails closed when the count cannot be read.
func (h *SettingHandler) syntheticEmailCollision(ctx context.Context, label string, provider service.SocialOAuthProvider) string {
	if h.reservedEmails == nil {
		return "Cannot enable " + label + " sign-in: unable to check existing accounts"
	}
	n, err := h.reservedEmails.CountUsersWithEmailDomain(ctx, provider.SyntheticEmailDomain())
	if err != nil {
		return "Cannot enable " + label + " sign-in: unable to check existing accounts"
	}
	if n > 0 {
		return fmt.Sprintf("Cannot enable %s sign-in: %d existing user(s) already use an email ending in %s; change those emails first",
			label, n, provider.SyntheticEmailDomain())
	}
	return ""
}

// StatusNoticeView is the public status page notice as the admin edits it
// (bounds in UTC RFC 3339, null = open).
type StatusNoticeView struct {
	Text     string     `json:"text"`
	StartsAt *time.Time `json:"starts_at"`
	EndsAt   *time.Time `json:"ends_at"`
}

func statusNoticeView(n *service.StatusNotice) *StatusNoticeView {
	if n == nil {
		return nil
	}
	v := &StatusNoticeView{Text: n.Text}
	if n.StartsAt != nil {
		t := n.StartsAt.UTC()
		v.StartsAt = &t
	}
	if n.EndsAt != nil {
		t := n.EndsAt.UTC()
		v.EndsAt = &t
	}
	return v
}

// GetStatusNotice returns the stored status page notice (null = none).
// GET /api/v1/admin/settings/status-notice
func (h *SettingHandler) GetStatusNotice(c *gin.Context) {
	notice, err := h.settingService.GetStatusNotice(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, statusNoticeView(notice))
}

// UpdateStatusNotice stores the notice published on the public status page
// (own route: an ordinary settings save never writes it).
// PUT /api/v1/admin/settings/status-notice
func (h *SettingHandler) UpdateStatusNotice(c *gin.Context) {
	var req StatusNoticeView
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}
	notice, err := h.settingService.SetStatusNotice(c.Request.Context(), &service.StatusNotice{
		Text:     req.Text,
		StartsAt: req.StartsAt,
		EndsAt:   req.EndsAt,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, statusNoticeView(notice))
}

// DeleteStatusNotice clears the status page notice.
// DELETE /api/v1/admin/settings/status-notice
func (h *SettingHandler) DeleteStatusNotice(c *gin.Context) {
	if err := h.settingService.ClearStatusNotice(c.Request.Context()); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, nil)
}
