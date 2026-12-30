//go:build unit

package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestExtractRefusalAuditRequest(t *testing.T) {
	t.Run("plain user message", func(t *testing.T) {
		body := []byte(`{"messages":[{"role":"user","content":"hello world"}]}`)
		excerpt, inputBytes, truncated := extractRefusalAuditRequest(body, 16384)
		require.Equal(t, "hello world", excerpt)
		require.Equal(t, len("hello world"), inputBytes)
		require.False(t, truncated)
	})

	t.Run("strips base64 image and document blocks", func(t *testing.T) {
		big := strings.Repeat("A", 2048)
		body := []byte(`{"messages":[{"role":"user","content":[
			{"type":"text","text":"describe this"},
			{"type":"image","source":{"type":"base64","media_type":"image/png","data":"` + big + `"}},
			{"type":"document","source":{"type":"base64","media_type":"application/pdf","data":"` + big + `"}}
		]}]}`)
		excerpt, inputBytes, truncated := extractRefusalAuditRequest(body, 16384)
		require.False(t, truncated)
		require.NotContains(t, excerpt, big)
		require.Contains(t, excerpt, "describe this")
		require.Contains(t, excerpt, "[image omitted]")
		require.Contains(t, excerpt, "[document omitted]")
		require.Less(t, inputBytes, 100)
	})

	t.Run("tool_result only includes previous natural user message", func(t *testing.T) {
		body := []byte(`{"messages":[
			{"role":"user","content":"original goal"},
			{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"bash"}]},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","content":"file output line"}]}
		]}`)
		excerpt, _, truncated := extractRefusalAuditRequest(body, 16384)
		require.False(t, truncated)
		require.Contains(t, excerpt, "[previous user message]\noriginal goal")
		require.Contains(t, excerpt, "[current turn]\n[tool_result]\nfile output line")
	})

	t.Run("includes trailing system mid-turn user message", func(t *testing.T) {
		framed := claudeCodeMidTurnPrefix + "\nplease stop and pivot\n\n" + claudeCodeMidTurnSuffix + " and continue.\n\n<system-reminder>noise</system-reminder>"
		payload, err := json.Marshal(map[string]any{
			"messages": []map[string]any{
				{"role": "user", "content": []map[string]any{{"type": "tool_result", "content": "ok"}}},
				{"role": "system", "content": framed},
			},
		})
		require.NoError(t, err)
		excerpt, _, truncated := extractRefusalAuditRequest(payload, 16384)
		require.False(t, truncated)
		require.Contains(t, excerpt, "[tool_result]\nok")
		require.Contains(t, excerpt, "[mid-turn user]\nplease stop and pivot")
		require.NotContains(t, excerpt, "noise")
	})

	t.Run("truncates safely on UTF-8 rune boundary", func(t *testing.T) {
		text := strings.Repeat("你", 10) // 30 bytes
		body, err := json.Marshal(map[string]any{
			"messages": []map[string]any{{"role": "user", "content": text}},
		})
		require.NoError(t, err)
		excerpt, inputBytes, truncated := extractRefusalAuditRequest(body, 10)
		require.True(t, truncated)
		require.Equal(t, 30, inputBytes)
		require.Equal(t, strings.Repeat("你", 3), excerpt) // 9 bytes, no split rune
	})

	t.Run("truncated string detaches from large backing buffer", func(t *testing.T) {
		large := strings.Repeat("x", 65536) + "你好"
		out, truncated := truncateRefusalUTF8(large, 16)
		require.True(t, truncated)
		require.Equal(t, strings.Repeat("x", 16), out)
		require.NotEqual(t, uintptr(unsafe.Pointer(unsafe.StringData(large))), uintptr(unsafe.Pointer(unsafe.StringData(out))))

		short := large[:10]
		outShort, truncatedShort := truncateRefusalUTF8(short, 64)
		require.False(t, truncatedShort)
		require.Equal(t, short, outShort)
		require.NotEqual(t, uintptr(unsafe.Pointer(unsafe.StringData(large))), uintptr(unsafe.Pointer(unsafe.StringData(outShort))))
	})

	t.Run("large previous user message preserves current tool_result turn", func(t *testing.T) {
		hugePrev := strings.Repeat("p", 20480)
		currOut := "critical tool_result output line"
		body, err := json.Marshal(map[string]any{
			"messages": []map[string]any{
				{"role": "user", "content": hugePrev},
				{"role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "bash"}}},
				{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": currOut}}},
			},
		})
		require.NoError(t, err)
		excerpt, inputBytes, truncated := extractRefusalAuditRequest(body, 16384)
		require.True(t, truncated)
		require.LessOrEqual(t, len(excerpt), 16384)
		require.Greater(t, inputBytes, 20480)
		require.Contains(t, excerpt, "[previous user message]\n")
		require.Contains(t, excerpt, "[current turn]\n[tool_result]\n"+currOut)
	})

	t.Run("previous user message strips system-reminder and skips reminder-only messages", func(t *testing.T) {
		body, err := json.Marshal(map[string]any{
			"messages": []map[string]any{
				{"role": "user", "content": "<system-reminder>early noise</system-reminder>real earlier intent"},
				{"role": "assistant", "content": []map[string]any{{"type": "text", "text": "ok"}}},
				{"role": "user", "content": "<system-reminder>only reminder</system-reminder>"},
				{"role": "assistant", "content": []map[string]any{{"type": "tool_use", "id": "t2", "name": "read"}}},
				{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "t2", "content": "result data"}}},
			},
		})
		require.NoError(t, err)
		excerpt, _, truncated := extractRefusalAuditRequest(body, 16384)
		require.False(t, truncated)
		require.Contains(t, excerpt, "[previous user message]\nreal earlier intent")
		require.NotContains(t, excerpt, "only reminder")
		require.NotContains(t, excerpt, "early noise")
		require.Contains(t, excerpt, "[current turn]\n[tool_result]\nresult data")
	})
}

func TestUpstreamObservationRefusalCapture(t *testing.T) {
	t.Run("streaming refusal captures text and stop_details", func(t *testing.T) {
		obs := anthropicUpstreamObservation{maxResponseBytes: 64}
		obs.observeStreamEvent(gjson.Parse(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"I cannot help "}}`))
		obs.observeStreamEvent(gjson.Parse(`{"type":"content_block_delta","delta":{"type":"refusal_delta","refusal":"with cyber attacks."}}`))
		obs.observeStreamEvent(gjson.Parse(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"type":"refusal","category":"cyber","explanation":"unsafe request"}},"usage":{"output_tokens":9}}`))

		res := &ForwardResult{}
		obs.applyTo(res)
		require.NotNil(t, res.StopReason)
		require.Equal(t, "refusal", *res.StopReason)
		require.NotNil(t, res.RefusalResponse)
		require.Equal(t, "I cannot help with cyber attacks.", res.RefusalResponse.ResponseText)
		require.Equal(t, "cyber", res.RefusalResponse.Category)
		require.False(t, res.RefusalResponse.Truncated)
		require.Contains(t, string(res.RefusalResponse.StopDetails), `"explanation":"unsafe request"`)
	})

	t.Run("streaming refusal truncates at UTF-8 boundary", func(t *testing.T) {
		obs := anthropicUpstreamObservation{maxResponseBytes: 8}
		obs.observeStreamEvent(gjson.Parse(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"拒绝请求内容"}}`))
		obs.observeStreamEvent(gjson.Parse(`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`))

		res := &ForwardResult{}
		obs.applyTo(res)
		require.NotNil(t, res.RefusalResponse)
		require.True(t, res.RefusalResponse.Truncated)
		require.Equal(t, len("拒绝请求内容"), res.RefusalResponse.RawResponseBytes)
		require.Equal(t, "拒绝", res.RefusalResponse.ResponseText)
	})

	t.Run("non-refusal discards buffered text", func(t *testing.T) {
		obs := anthropicUpstreamObservation{maxResponseBytes: 1024}
		obs.observeStreamEvent(gjson.Parse(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"normal answer"}}`))
		obs.observeStreamEvent(gjson.Parse(`{"type":"message_delta","delta":{"stop_reason":"end_turn"}}`))

		res := &ForwardResult{}
		obs.applyTo(res)
		require.Nil(t, res.RefusalResponse)
	})

	t.Run("non-streaming refusal captures content and stop_details", func(t *testing.T) {
		obs := observeAnthropicNonStreamBodyWithLimit([]byte(`{
			"stop_reason":"refusal",
			"stop_details":{"type":"refusal","category":"cyber"},
			"content":[{"type":"text","text":"blocked"}],
			"usage":{"output_tokens":3}
		}`), 1024)
		res := &ForwardResult{}
		obs.applyTo(res)
		require.NotNil(t, res.RefusalResponse)
		require.Equal(t, "blocked", res.RefusalResponse.ResponseText)
		require.Equal(t, "cyber", res.RefusalResponse.Category)
	})

	t.Run("bedrock streaming refusal captures text before conversion", func(t *testing.T) {
		obs := anthropicUpstreamObservation{maxResponseBytes: 1024}
		obs.observeBedrockStreamChunk([]byte(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"bedrock refused"}}`))
		obs.observeBedrockStreamChunk([]byte(`{"type":"message_delta","delta":{"stop_reason":"refusal","stop_details":{"category":"bio"}},"amazon-bedrock-invocationMetrics":{"outputTokenCount":2}}`))
		res := &ForwardResult{}
		obs.applyTo(res)
		require.NotNil(t, res.RefusalResponse)
		require.Equal(t, "bedrock refused", res.RefusalResponse.ResponseText)
		require.Equal(t, "bio", res.RefusalResponse.Category)
	})
}

type fakeRefusalAuditRepo struct {
	inserted []*UsageRefusalAuditRecord
	stored   map[int64]*UsageRefusalAuditRecord
	purged   int
}

func (f *fakeRefusalAuditRepo) InsertRefusalAudit(_ context.Context, row *UsageRefusalAuditRecord) error {
	f.inserted = append(f.inserted, row)
	if f.stored == nil {
		f.stored = map[int64]*UsageRefusalAuditRecord{}
	}
	f.stored[row.UsageLogID] = row
	return nil
}

func (f *fakeRefusalAuditRepo) FindActiveRefusalAuditLogIDs(_ context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	for _, id := range ids {
		if r, ok := f.stored[id]; ok && r.ExpiresAt.After(time.Now()) {
			out[id] = true
		}
	}
	return out, nil
}

func (f *fakeRefusalAuditRepo) LoadActiveRefusalAudit(_ context.Context, id int64) (*UsageRefusalAuditRecord, error) {
	if r, ok := f.stored[id]; ok && r.ExpiresAt.After(time.Now()) {
		return r, nil
	}
	return nil, nil
}

func (f *fakeRefusalAuditRepo) PurgeExpiredRefusalAudits(_ context.Context, _ SQLExecer, _ int) (int64, error) {
	f.purged++
	return 2, nil
}

type stubCreateUsageLogRepo struct {
	UsageLogRepository
	fn func(ctx context.Context, log *UsageLog) (bool, error)
}

func (s *stubCreateUsageLogRepo) Create(ctx context.Context, log *UsageLog) (bool, error) {
	return s.fn(ctx, log)
}

func TestUsageRefusalAuditCryptoAndService(t *testing.T) {
	keyA := strings.Repeat("a", 64)
	keyB := strings.Repeat("b", 64)

	t.Run("seal, open, tamper detection, and key rotation", func(t *testing.T) {
		cA, err := newUsageRefusalAuditCrypto(keyA, nil)
		require.NoError(t, err)
		aad := UsageRefusalAuditAAD{UsageLogID: 42, UserID: 7, APIKeyID: 9, AccountID: 11, StopReason: "refusal"}
		ct, err := cA.Seal(aad, []byte(`{"request_excerpt":"hi","response_text":"no"}`))
		require.NoError(t, err)

		// Wrong AAD fails authentication.
		tampered := aad
		tampered.UserID = 8
		_, err = cA.Open(cA.KeyID(), tampered, ct)
		require.Error(t, err)

		// Rotated key decrypts old record via EvidencePreviousKeys.
		cB, err := newUsageRefusalAuditCrypto(keyB, []string{keyA})
		require.NoError(t, err)
		plain, err := cB.Open(cA.KeyID(), aad, ct)
		require.NoError(t, err)
		require.Contains(t, string(plain), `"request_excerpt":"hi"`)
	})

	t.Run("fail-closed when encryption key is missing", func(t *testing.T) {
		repo := &fakeRefusalAuditRepo{}
		cfg := &config.Config{}
		cfg.Gateway.RefusalAudit = config.GatewayRefusalAuditConfig{Enabled: true, RetentionDays: 14, MaxRequestBytes: 16384, MaxResponseBytes: 8192}
		svc := NewUsageRefusalAuditService(repo, cfg)
		reason := "refusal"
		svc.Save(context.Background(), &UsageLog{ID: 1, UserID: 2, APIKeyID: 3, AccountID: 4, StopReason: &reason}, &RefusalAuditCapture{
			RequestExcerpt: "secret",
			ResponseText:   "refused",
		})
		require.Empty(t, repo.inserted)
	})

	t.Run("save encrypts and view enforces personal JWT", func(t *testing.T) {
		repo := &fakeRefusalAuditRepo{}
		cfg := &config.Config{}
		cfg.Totp.EncryptionKey = keyA
		cfg.Totp.EncryptionKeyConfigured = true
		cfg.Gateway.RefusalAudit = config.GatewayRefusalAuditConfig{Enabled: true, RetentionDays: 14, MaxRequestBytes: 16384, MaxResponseBytes: 8192}
		svc := NewUsageRefusalAuditService(repo, cfg)

		reason := "refusal"
		svc.Save(context.Background(), &UsageLog{ID: 100, UserID: 2, APIKeyID: 3, AccountID: 4, Model: "claude-sonnet-4-6", StopReason: &reason}, &RefusalAuditCapture{
			RequestExcerpt:    "user ask",
			RequestInputBytes: 8,
			ResponseText:      "cannot comply",
			ResponseBytes:     13,
			RefusalCategory:   "cyber",
		})
		require.Len(t, repo.inserted, 1)
		require.NotContains(t, repo.inserted[0].Ciphertext, "user ask")

		// Reject shared admin API key.
		_, err := svc.View(context.Background(), 100, InputModerationEvidenceActor{UserID: 1, AuthMethod: "admin_api_key"})
		require.ErrorIs(t, err, ErrRefusalAuditForbidden)

		// Missing / expired returns not found.
		_, err = svc.View(context.Background(), 999, InputModerationEvidenceActor{UserID: 1, AuthMethod: ModerationEvidenceAuthJWT})
		require.ErrorIs(t, err, ErrRefusalAuditNotFound)

		// Personal JWT succeeds.
		view, err := svc.View(context.Background(), 100, InputModerationEvidenceActor{UserID: 1, AuthMethod: ModerationEvidenceAuthJWT})
		require.NoError(t, err)
		require.Equal(t, "user ask", view.RequestExcerpt)
		require.Equal(t, "cannot comply", view.ResponseText)
		require.Equal(t, "cyber", view.RefusalCategory)

		// Copied ciphertext + AAD onto a different usage_log_id row must fail.
		copied := *repo.stored[100]
		repo.stored[200] = &copied
		_, err = svc.View(context.Background(), 200, InputModerationEvidenceActor{UserID: 1, AuthMethod: ModerationEvidenceAuthJWT})
		require.ErrorIs(t, err, ErrRefusalAuditUndecryptable)

		// Mismatched row metadata (user_id / account_id) against stored AAD must fail.
		mismatchedUser := *repo.stored[100]
		mismatchedUser.UsageLogID = 201
		mismatchedUser.UserID = 999
		repo.stored[201] = &mismatchedUser
		_, err = svc.View(context.Background(), 201, InputModerationEvidenceActor{UserID: 1, AuthMethod: ModerationEvidenceAuthJWT})
		require.ErrorIs(t, err, ErrRefusalAuditUndecryptable)

		mismatchedAccount := *repo.stored[100]
		mismatchedAccount.UsageLogID = 202
		mismatchedAccount.AccountID = 888
		repo.stored[202] = &mismatchedAccount
		_, err = svc.View(context.Background(), 202, InputModerationEvidenceActor{UserID: 1, AuthMethod: ModerationEvidenceAuthJWT})
		require.ErrorIs(t, err, ErrRefusalAuditUndecryptable)
	})

	t.Run("persistUsageLog skips refusal audit when usage log Create deduplicates", func(t *testing.T) {
		auditRepo := &fakeRefusalAuditRepo{}
		cfg := &config.Config{}
		cfg.Totp.EncryptionKey = keyA
		cfg.Totp.EncryptionKeyConfigured = true
		cfg.Gateway.RefusalAudit = config.GatewayRefusalAuditConfig{Enabled: true, RetentionDays: 14, MaxRequestBytes: 16384, MaxResponseBytes: 8192}
		auditSvc := NewUsageRefusalAuditService(auditRepo, cfg)

		createInserted := false
		createID := int64(50)
		gw := &GatewayService{
			usageLogRepo: &stubCreateUsageLogRepo{
				fn: func(_ context.Context, log *UsageLog) (bool, error) {
					log.ID = createID
					return createInserted, nil
				},
			},
			refusalAudit: auditSvc,
		}
		reason := "refusal"
		capture := &RefusalAuditCapture{RequestExcerpt: "dup", ResponseText: "refused"}

		gw.persistUsageLogWithMeta(context.Background(), &UsageLog{UserID: 2, APIKeyID: 3, AccountID: 4, StopReason: &reason}, capture, refusalGuardPersistMeta{})
		require.Empty(t, auditRepo.inserted)

		createInserted = true
		createID = 51
		gw.persistUsageLogWithMeta(context.Background(), &UsageLog{UserID: 2, APIKeyID: 3, AccountID: 4, StopReason: &reason}, capture, refusalGuardPersistMeta{})
		require.Len(t, auditRepo.inserted, 1)
		require.Equal(t, int64(51), auditRepo.inserted[0].UsageLogID)
	})

	t.Run("cleanup runs under advisory lock on single connection", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)

		mock.ExpectQuery("pg_try_advisory_lock").WithArgs(refusalAuditCleanupLockID).
			WillReturnRows(sqlmock.NewRows([]string{"locked"}).AddRow(true))
		mock.ExpectQuery("pg_advisory_unlock").WithArgs(refusalAuditCleanupLockID).
			WillReturnRows(sqlmock.NewRows([]string{"unlocked"}).AddRow(true))

		repo := &fakeRefusalAuditRepo{}
		NewUsageRefusalAuditCleanupService(db, repo, time.Hour).runOnce()
		require.Equal(t, 1, repo.purged)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
