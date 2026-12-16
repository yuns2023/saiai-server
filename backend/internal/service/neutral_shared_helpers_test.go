package service

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/stretchr/testify/require"
)

// shortHash feeds Anthropic/Gemini digest chains that are persisted as
// session keys; its output for a given input must never change.
func TestShortHash_FixedDigest(t *testing.T) {
	// Reference values: XXH64("") = 0xef46db3751d8e999, XXH64("hello") = 0x26c7827d889f6da3, rendered in base 36.
	require.Equal(t, "3mzsru4d4ty1l", shortHash([]byte("")))
	require.Equal(t, "l8a8u0vgmher", shortHash([]byte("hello")))
	require.Equal(t, strconv.FormatUint(0x26c7827d889f6da3, 36), shortHash([]byte("hello")))
}

func TestDummyThoughtSignature_FixedValue(t *testing.T) {
	require.Equal(t, "skip_thought_signature_validator", dummyThoughtSignature)
	require.Equal(t, antigravity.DummyThoughtSignature, dummyThoughtSignature)
}

func TestFilterThinkingBlocks_DropsDummySignature(t *testing.T) {
	body := []byte(`{"thinking":{"type":"enabled"},"messages":[{"role":"assistant","content":[` +
		`{"type":"thinking","thinking":"a","signature":"skip_thought_signature_validator"},` +
		`{"type":"thinking","thinking":"b","signature":"real-sig"},` +
		`{"type":"text","text":"hi"}]}]}`)
	out := FilterThinkingBlocks(body)
	require.NotContains(t, string(out), "skip_thought_signature_validator")
	require.Contains(t, string(out), "real-sig")
}

func TestSanitizeUpstreamErrorMessage_MasksCredentialQueryParams(t *testing.T) {
	cases := map[string]string{
		"":          "",
		"no params": "no params",
		`GET https://x.googleapis.com/v1/models?key=AIzaSECRET&alt=sse failed`: `GET https://x.googleapis.com/v1/models?key=***&alt=sse failed`,
		`url "https://h/p?alt=json&access_token=ya29.abc" denied`:              `url "https://h/p?alt=json&access_token=***" denied`,
		`https://h/token?client_secret=s1&refresh_token=r1 x`:                  `https://h/token?client_secret=***&refresh_token=*** x`,
		`https://h/p?KEY=UPPER&monkey=keep`:                                    `https://h/p?KEY=***&monkey=keep`,
		`plain key=value without query separator`:                              `plain key=value without query separator`,
	}
	for in, want := range cases {
		require.Equal(t, want, sanitizeUpstreamErrorMessage(in), "input %q", in)
	}
}

type tempUnscheduleRecordingRepo struct {
	AccountRepository
	ids     []int64
	until   []time.Time
	reasons []string
}

func (r *tempUnscheduleRecordingRepo) SetTempUnschedulable(_ context.Context, id int64, until time.Time, reason string) error {
	r.ids = append(r.ids, id)
	r.until = append(r.until, until)
	r.reasons = append(r.reasons, reason)
	return nil
}

func TestTempUnscheduleRetryableError_CooldownsAndReasonsUnchanged(t *testing.T) {
	require.Equal(t, time.Minute, googleConfigErrorCooldown)
	require.Equal(t, time.Minute, emptyResponseCooldown)

	repo := &tempUnscheduleRecordingRepo{}
	svc := &GatewayService{accountRepo: repo}
	ctx := context.Background()

	before := time.Now()
	svc.TempUnscheduleRetryableError(ctx, 11, &UpstreamFailoverError{StatusCode: http.StatusBadRequest, RetryableOnSameAccount: true})
	svc.TempUnscheduleRetryableError(ctx, 12, &UpstreamFailoverError{StatusCode: http.StatusBadGateway, RetryableOnSameAccount: true})
	// Not retryable on same account / other status: no temp-unschedule.
	svc.TempUnscheduleRetryableError(ctx, 13, &UpstreamFailoverError{StatusCode: http.StatusBadRequest})
	svc.TempUnscheduleRetryableError(ctx, 14, &UpstreamFailoverError{StatusCode: http.StatusInternalServerError, RetryableOnSameAccount: true})
	svc.TempUnscheduleRetryableError(ctx, 15, nil)
	after := time.Now()

	require.Equal(t, []int64{11, 12}, repo.ids)
	require.Equal(t, []string{
		"400: invalid project resource name (auto temp-unschedule 1m)",
		"empty stream response (auto temp-unschedule 1m)",
	}, repo.reasons)
	for _, until := range repo.until {
		require.False(t, until.Before(before.Add(time.Minute)))
		require.False(t, until.After(after.Add(time.Minute)))
	}
}
