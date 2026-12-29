package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const refusalStopReasonValue = "refusal"

var (
	ErrRefusalAuditForbidden     = infraerrors.Forbidden("REFUSAL_AUDIT_PERSONAL_LOGIN_REQUIRED", "refusal audit requires a personal administrator login")
	ErrRefusalAuditNotFound      = infraerrors.NotFound("REFUSAL_AUDIT_NOT_FOUND", "refusal audit not found or expired")
	ErrRefusalAuditUnavailable   = infraerrors.ServiceUnavailable("REFUSAL_AUDIT_UNAVAILABLE", "refusal audit is unavailable")
	ErrRefusalAuditUndecryptable = infraerrors.InternalServer("REFUSAL_AUDIT_UNDECRYPTABLE", "refusal audit could not be decrypted with the configured keys")
)

// RefusalAuditResponseSnapshot holds bounded upstream refusal output observed
// during forwarding. It is attached to ForwardResult only when the final
// stop_reason is "refusal".
type RefusalAuditResponseSnapshot struct {
	ResponseText     string
	RawResponseBytes int
	Truncated        bool
	Category         string
	StopDetails      json.RawMessage
}

// RefusalAuditCapture holds the extracted request and response summaries ready
// to be encrypted and stored once usage_logs.id is assigned. It never holds
// a reference to the raw decoded request body.
type RefusalAuditCapture struct {
	RequestExcerpt    string
	RequestInputBytes int
	RequestTruncated  bool
	ResponseText      string
	ResponseBytes     int
	ResponseTruncated bool
	RefusalCategory   string
	StopDetails       json.RawMessage
}

// UsageRefusalAuditPlaintext is the JSON payload encrypted at rest inside
// usage_refusal_audits.ciphertext.
type UsageRefusalAuditPlaintext struct {
	RequestExcerpt string          `json:"request_excerpt"`
	ResponseText   string          `json:"response_text"`
	StopDetails    json.RawMessage `json:"stop_details,omitempty"`
}

// UsageRefusalAuditRecord is one encrypted row stored in usage_refusal_audits.
type UsageRefusalAuditRecord struct {
	UsageLogID        int64
	UserID            int64
	APIKeyID          int64
	AccountID         int64
	RequestID         string
	SessionID         string
	Model             string
	StopReason        string
	RefusalCategory   string
	RequestInputBytes int
	RequestTruncated  bool
	ResponseBytes     int
	ResponseTruncated bool
	KeyID             string
	AAD               UsageRefusalAuditAAD
	Ciphertext        string
	CreatedAt         time.Time
	ExpiresAt         time.Time
}

// UsageRefusalAuditView is the decrypted admin API response payload.
type UsageRefusalAuditView struct {
	UsageLogID        int64           `json:"usage_log_id"`
	UserID            int64           `json:"user_id"`
	APIKeyID          int64           `json:"api_key_id"`
	AccountID         int64           `json:"account_id"`
	RequestID         string          `json:"request_id"`
	SessionID         string          `json:"session_id"`
	Model             string          `json:"model"`
	StopReason        string          `json:"stop_reason"`
	RefusalCategory   string          `json:"refusal_category"`
	RequestExcerpt    string          `json:"request_excerpt"`
	RequestInputBytes int             `json:"request_input_bytes"`
	RequestTruncated  bool            `json:"request_truncated"`
	ResponseText      string          `json:"response_text"`
	ResponseBytes     int             `json:"response_bytes"`
	ResponseTruncated bool            `json:"response_truncated"`
	StopDetails       json.RawMessage `json:"stop_details,omitempty"`
	CreatedAt         time.Time       `json:"created_at"`
	ExpiresAt         time.Time       `json:"expires_at"`
}

type UsageRefusalAuditRepository interface {
	InsertRefusalAudit(ctx context.Context, row *UsageRefusalAuditRecord) error
	FindActiveRefusalAuditLogIDs(ctx context.Context, usageLogIDs []int64) (map[int64]bool, error)
	LoadActiveRefusalAudit(ctx context.Context, usageLogID int64) (*UsageRefusalAuditRecord, error)
	PurgeExpiredRefusalAudits(ctx context.Context, db SQLExecer, limit int) (int64, error)
}

// UsageRefusalAuditService seals refusal audit captures at rest and serves
// decrypted views strictly to personally logged-in administrators.
type UsageRefusalAuditService struct {
	repo             UsageRefusalAuditRepository
	crypto           *usageRefusalAuditCrypto
	enabled          bool
	retentionDays    int
	maxRequestBytes  int
	maxResponseBytes int
	missingKeyOnce   sync.Once
}

func NewUsageRefusalAuditService(repo UsageRefusalAuditRepository, cfg *config.Config) *UsageRefusalAuditService {
	s := &UsageRefusalAuditService{
		repo:             repo,
		crypto:           refusalAuditCryptoFromConfig(cfg),
		enabled:          true,
		retentionDays:    14,
		maxRequestBytes:  defaultRefusalAuditMaxRequestBytes,
		maxResponseBytes: defaultRefusalAuditMaxResponseBytes,
	}
	if cfg != nil {
		ra := cfg.Gateway.RefusalAudit
		s.enabled = ra.Enabled
		s.retentionDays = ra.RetentionDays
		if ra.MaxRequestBytes > 0 {
			s.maxRequestBytes = ra.MaxRequestBytes
		}
		if ra.MaxResponseBytes > 0 {
			s.maxResponseBytes = ra.MaxResponseBytes
		}
	}
	return s
}

func (s *UsageRefusalAuditService) Enabled() bool {
	return s != nil && s.enabled && s.retentionDays > 0
}

func (s *UsageRefusalAuditService) MaxRequestBytes() int {
	if s == nil || s.maxRequestBytes <= 0 {
		return defaultRefusalAuditMaxRequestBytes
	}
	return s.maxRequestBytes
}

func (s *UsageRefusalAuditService) MaxResponseBytes() int {
	if s == nil || s.maxResponseBytes <= 0 {
		return defaultRefusalAuditMaxResponseBytes
	}
	return s.maxResponseBytes
}

// BuildRefusalAuditCapture constructs the bounded capture before the async
// usage task is submitted. Returns nil unless the feature is enabled and
// result.StopReason == "refusal".
func BuildRefusalAuditCapture(cfg *config.Config, body []byte, result *ForwardResult) *RefusalAuditCapture {
	if result == nil || result.StopReason == nil || *result.StopReason != refusalStopReasonValue {
		return nil
	}
	enabled := true
	retentionDays := 14
	maxReq := defaultRefusalAuditMaxRequestBytes
	if cfg != nil {
		ra := cfg.Gateway.RefusalAudit
		enabled = ra.Enabled
		retentionDays = ra.RetentionDays
		if ra.MaxRequestBytes > 0 {
			maxReq = ra.MaxRequestBytes
		}
	}
	if !enabled || retentionDays <= 0 {
		return nil
	}
	excerpt, inputBytes, reqTruncated := extractRefusalAuditRequest(body, maxReq)
	capture := &RefusalAuditCapture{
		RequestExcerpt:    excerpt,
		RequestInputBytes: inputBytes,
		RequestTruncated:  reqTruncated,
	}
	if snap := result.RefusalResponse; snap != nil {
		capture.ResponseText = snap.ResponseText
		capture.ResponseBytes = snap.RawResponseBytes
		capture.ResponseTruncated = snap.Truncated
		capture.RefusalCategory = snap.Category
		capture.StopDetails = snap.StopDetails
	}
	return capture
}

// Save encrypts and persists one refusal audit row. Any failure (including
// missing encryption key) only logs a WARN and never impacts billing or
// usage_logs persistence.
func (s *UsageRefusalAuditService) Save(ctx context.Context, usageLog *UsageLog, capture *RefusalAuditCapture) {
	if s == nil || s.repo == nil || !s.Enabled() || usageLog == nil || usageLog.ID <= 0 || capture == nil {
		return
	}
	if s.crypto == nil {
		s.missingKeyOnce.Do(func() {
			slog.Warn("usage_refusal_audit_encryption_key_unavailable",
				"reason", "totp encryption key not configured; skipping refusal audit storage (fail-closed)")
		})
		return
	}
	stopReason := refusalStopReasonValue
	if usageLog.StopReason != nil && *usageLog.StopReason != "" {
		stopReason = *usageLog.StopReason
	}
	aad := UsageRefusalAuditAAD{
		UsageLogID: usageLog.ID,
		UserID:     usageLog.UserID,
		APIKeyID:   usageLog.APIKeyID,
		AccountID:  usageLog.AccountID,
		StopReason: stopReason,
	}
	plaintext, err := json.Marshal(UsageRefusalAuditPlaintext{
		RequestExcerpt: capture.RequestExcerpt,
		ResponseText:   capture.ResponseText,
		StopDetails:    capture.StopDetails,
	})
	if err != nil {
		slog.Warn("usage_refusal_audit_marshal_failed", "usage_log_id", usageLog.ID, "error", err)
		return
	}
	ciphertext, err := s.crypto.Seal(aad, plaintext)
	if err != nil {
		slog.Warn("usage_refusal_audit_seal_failed", "usage_log_id", usageLog.ID, "error", err)
		return
	}
	sessionID := ""
	if usageLog.SessionID != nil {
		sessionID = truncateStringBytes(*usageLog.SessionID, 128)
	}
	now := time.Now().UTC()
	row := &UsageRefusalAuditRecord{
		UsageLogID:        usageLog.ID,
		UserID:            usageLog.UserID,
		APIKeyID:          usageLog.APIKeyID,
		AccountID:         usageLog.AccountID,
		RequestID:         truncateStringBytes(usageLog.RequestID, 128),
		SessionID:         sessionID,
		Model:             truncateStringBytes(usageLog.Model, 128),
		StopReason:        truncateStringBytes(stopReason, 32),
		RefusalCategory:   truncateStringBytes(capture.RefusalCategory, 64),
		RequestInputBytes: capture.RequestInputBytes,
		RequestTruncated:  capture.RequestTruncated,
		ResponseBytes:     capture.ResponseBytes,
		ResponseTruncated: capture.ResponseTruncated,
		KeyID:             s.crypto.KeyID(),
		AAD:               aad,
		Ciphertext:        ciphertext,
		CreatedAt:         now,
		ExpiresAt:         now.Add(time.Duration(s.retentionDays) * 24 * time.Hour),
	}
	if err := s.repo.InsertRefusalAudit(ctx, row); err != nil {
		slog.Warn("usage_refusal_audit_insert_failed", "usage_log_id", usageLog.ID, "error", err)
	}
}

func truncateStringBytes(s string, maxBytes int) string {
	out, _ := truncateRefusalUTF8(strings.TrimSpace(s), maxBytes)
	return out
}

// FindActiveLogIDs returns the subset of usageLogIDs that currently have an
// unexpired refusal audit row.
func (s *UsageRefusalAuditService) FindActiveLogIDs(ctx context.Context, usageLogIDs []int64) (map[int64]bool, error) {
	if s == nil || s.repo == nil || len(usageLogIDs) == 0 {
		return nil, nil
	}
	return s.repo.FindActiveRefusalAuditLogIDs(ctx, usageLogIDs)
}

// View decrypts and returns one unexpired refusal audit record. Only a
// personal administrator JWT login is permitted.
func (s *UsageRefusalAuditService) View(ctx context.Context, usageLogID int64, actor InputModerationEvidenceActor) (*UsageRefusalAuditView, error) {
	if s == nil || s.repo == nil {
		return nil, ErrRefusalAuditUnavailable
	}
	if actor.UserID <= 0 || actor.AuthMethod != ModerationEvidenceAuthJWT {
		return nil, ErrRefusalAuditForbidden
	}
	record, err := s.repo.LoadActiveRefusalAudit(ctx, usageLogID)
	if err != nil {
		return nil, err
	}
	if record == nil {
		return nil, ErrRefusalAuditNotFound
	}
	if s.crypto == nil {
		return nil, ErrRefusalAuditUnavailable
	}
	if record.UsageLogID != usageLogID {
		return nil, ErrRefusalAuditUndecryptable
	}
	expectedAAD := UsageRefusalAuditAAD{
		UsageLogID: usageLogID,
		UserID:     record.UserID,
		APIKeyID:   record.APIKeyID,
		AccountID:  record.AccountID,
		StopReason: record.StopReason,
	}
	if record.AAD != expectedAAD {
		return nil, ErrRefusalAuditUndecryptable
	}
	plaintext, err := s.crypto.Open(record.KeyID, expectedAAD, record.Ciphertext)
	if err != nil {
		return nil, ErrRefusalAuditUndecryptable
	}
	var payload UsageRefusalAuditPlaintext
	if err := json.Unmarshal(plaintext, &payload); err != nil {
		return nil, ErrRefusalAuditUndecryptable
	}
	slog.Info("usage_refusal_audit_viewed",
		"admin_user_id", actor.UserID,
		"usage_log_id", usageLogID,
	)
	return &UsageRefusalAuditView{
		UsageLogID:        record.UsageLogID,
		UserID:            record.UserID,
		APIKeyID:          record.APIKeyID,
		AccountID:         record.AccountID,
		RequestID:         record.RequestID,
		SessionID:         record.SessionID,
		Model:             record.Model,
		StopReason:        record.StopReason,
		RefusalCategory:   record.RefusalCategory,
		RequestExcerpt:    payload.RequestExcerpt,
		RequestInputBytes: record.RequestInputBytes,
		RequestTruncated:  record.RequestTruncated,
		ResponseText:      payload.ResponseText,
		ResponseBytes:     record.ResponseBytes,
		ResponseTruncated: record.ResponseTruncated,
		StopDetails:       payload.StopDetails,
		CreatedAt:         record.CreatedAt,
		ExpiresAt:         record.ExpiresAt,
	}, nil
}
