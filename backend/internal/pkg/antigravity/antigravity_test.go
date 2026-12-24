//go:build unit

package antigravity

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestPKCEAndBuildAuthorizationURL(t *testing.T) {
	verifier, err := GenerateCodeVerifier()
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(verifier), 43)

	challenge := GenerateCodeChallenge(verifier)
	require.NotEmpty(t, challenge)
	require.NotEqual(t, verifier, challenge)

	state, err := GenerateState()
	require.NoError(t, err)
	sessionID, err := GenerateSessionID()
	require.NoError(t, err)
	require.Len(t, sessionID, 48)

	raw := BuildAuthorizationURL("", "", state, challenge)
	parsed, err := url.Parse(raw)
	require.NoError(t, err)
	require.Equal(t, "accounts.google.com", parsed.Host)
	q := parsed.Query()
	require.Equal(t, DefaultClientID, q.Get("client_id"))
	require.Equal(t, DefaultRedirectURI, q.Get("redirect_uri"))
	require.Equal(t, AuthorizeScope, q.Get("scope"))
	require.Equal(t, "S256", q.Get("code_challenge_method"))
	require.Equal(t, challenge, q.Get("code_challenge"))
	require.Equal(t, state, q.Get("state"))
	require.Equal(t, "offline", q.Get("access_type"))
	require.Equal(t, "consent", q.Get("prompt"))
}

func TestClientExchangeAndRefresh(t *testing.T) {
	const testSecret = "test-antigravity-secret"
	var gotExchange, gotRefresh url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Empty(t, r.Header.Get("X-Aicode-Account-Track"))
		require.NotEqual(t, DefaultUserAgent, r.Header.Get("User-Agent"))
		require.NoError(t, r.ParseForm())
		switch r.Form.Get("grant_type") {
		case "authorization_code":
			gotExchange = r.Form
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"ex-at","refresh_token":"ex-rt","expires_in":3600,"scope":"openid","token_type":"Bearer","id_token":"should-be-ignored"}`))
		case "refresh_token":
			gotRefresh = r.Form
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"access_token":"rf-at","expires_in":3599,"scope":"all","token_type":"Bearer"}`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{
		ClientSecret: testSecret,
		TokenURL:     srv.URL,
	})

	ex, err := c.ExchangeCode(context.Background(), "auth-code", "verifier-1", "")
	require.NoError(t, err)
	require.Equal(t, "ex-rt", ex.RefreshToken)
	require.Equal(t, DefaultRedirectURI, gotExchange.Get("redirect_uri"))
	require.Equal(t, ExchangeScope, gotExchange.Get("scope"))
	require.Equal(t, "verifier-1", gotExchange.Get("code_verifier"))
	require.Equal(t, testSecret, gotExchange.Get("client_secret"))

	rf, err := c.RefreshToken(context.Background(), "ex-rt", "")
	require.NoError(t, err)
	require.Equal(t, "rf-at", rf.AccessToken)
	require.Equal(t, int64(3599), rf.ExpiresIn)
	require.Equal(t, RefreshScopes, gotRefresh.Get("scope"))
	require.Equal(t, "ex-rt", gotRefresh.Get("refresh_token"))
}

func TestClientErrorClassificationAndRedaction(t *testing.T) {
	const testSecret = "test-antigravity-secret"

	// Missing client_secret -> ErrKindNotConfigured.
	unconfigured := NewClient(ClientConfig{TokenURL: "http://127.0.0.1:1"})
	_, err := unconfigured.RefreshToken(context.Background(), "rt", "")
	require.True(t, IsOAuthErrorKind(err, ErrKindNotConfigured))

	cases := []struct {
		name          string
		status        int
		body          string
		wantKind      ErrorKind
		wantCode      string
		wantRPCStatus string
	}{
		{"400 invalid_grant", 400, `{"error":"invalid_grant","error_description":"secret-detail-xyz"}`, ErrKindAccountAuthRevoked, "invalid_grant", ""},
		{"401 access_denied", 401, `{"error":"access_denied"}`, ErrKindAccountAuthRevoked, "access_denied", ""},
		{"401 without revocation code stays transient", 401, `{"error":"proxy_auth_required"}`, ErrKindTransient, "", ""},
		{"400 invalid_client", 400, `{"error":"invalid_client","error_description":"bad secret"}`, ErrKindClientConfig, "invalid_client", ""},
		{"401 unauthorized_client", 401, `{"error":"unauthorized_client"}`, ErrKindClientConfig, "unauthorized_client", ""},
		{"400 invalid_scope", 400, `{"error":"invalid_scope"}`, ErrKindClientConfig, "invalid_scope", ""},
		{"429 rate limited", 429, `{"error":"rate_limit_exceeded"}`, ErrKindRateLimited, "", ""},
		// I14: 5xx containing invalid_grant MUST remain ErrKindTransient.
		{"500 with invalid_grant stays transient", 500, `{"error":"invalid_grant","detail":"tok-leak"}`, ErrKindTransient, "", ""},
		{"502 gateway error", 502, `bad gateway tok-leak`, ErrKindTransient, "", ""},
		{"503 with access_denied stays transient", 503, `{"error":"access_denied"}`, ErrKindTransient, "", ""},
		{"200 malformed json", 200, `{not-json tok-leak`, ErrKindTransient, "", ""},
		{"200 missing access_token", 200, `{"expires_in":3600}`, ErrKindTransient, "", ""},
		{"200 missing expires_in", 200, `{"access_token":"tok-leak"}`, ErrKindTransient, "", ""},
		{"200 oversize body", 200, strings.Repeat("a", MaxResponseBodyBytes+10), ErrKindTransient, "", ""},
		{"400 rpc INVALID_ARGUMENT parsed safely", 400, `{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"secret-should-not-appear"}}`, ErrKindTransient, "", "INVALID_ARGUMENT"},
		{"400 rpc unknown status ignored", 400, `{"error":{"code":400,"status":"CUSTOM_SECRET_STATUS","message":"secret-should-not-appear"}}`, ErrKindTransient, "", ""},
		{"500 rpc UNAVAILABLE stays transient", 500, `{"error":{"code":500,"status":"UNAVAILABLE","message":"secret-should-not-appear"}}`, ErrKindTransient, "", "UNAVAILABLE"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewClient(ClientConfig{ClientSecret: testSecret, TokenURL: srv.URL})
			_, err := c.RefreshToken(context.Background(), "rt-leak", "")
			require.Error(t, err)
			oauthErr, ok := AsOAuthError(err)
			require.True(t, ok)
			require.Equal(t, tc.wantKind, oauthErr.Kind)
			require.Equal(t, tc.wantCode, oauthErr.OAuthCode)
			require.Equal(t, tc.wantRPCStatus, oauthErr.RPCStatus)
			if tc.wantRPCStatus != "" {
				require.Contains(t, err.Error(), "rpc_status="+tc.wantRPCStatus)
			} else {
				require.NotContains(t, err.Error(), "rpc_status=")
			}
			require.NotContains(t, err.Error(), testSecret)
			require.NotContains(t, err.Error(), "rt-leak")
			require.NotContains(t, err.Error(), "tok-leak")
			require.NotContains(t, err.Error(), "secret-detail-xyz")
			require.NotContains(t, err.Error(), "secret-should-not-appear")
			require.NotContains(t, err.Error(), "CUSTOM_SECRET_STATUS")
		})
	}
}

func TestClientCloudCodeAndUserInfo(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "Bearer test-at", r.Header.Get("Authorization"))
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/userinfo":
			require.Equal(t, http.MethodGet, r.Method)
			require.Empty(t, r.Header.Get("X-Aicode-Account-Track"))
			require.NotEqual(t, DefaultUserAgent, r.Header.Get("User-Agent"))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":             "gid-123",
				"email":          "owner@example.com",
				"verified_email": true,
				"name":           "Owner",
			})
		case LoadCodeAssistPath:
			require.Equal(t, DefaultUserAgent, r.Header.Get("User-Agent"))
			require.Equal(t, DefaultAccountTrack, r.Header.Get("X-Aicode-Account-Track"))
			var reqBody map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&reqBody))
			require.Equal(t, map[string]any{"ideType": "ANTIGRAVITY"}, reqBody["metadata"])
			_, _ = w.Write([]byte(`{"cloudaicompanionProject":"proj-1","currentTier":{"id":"free","name":"Free"},"paidTier":{"id":"pro","name":"Pro"},"allowedTiers":[{"id":"free","name":"Free"}],"ineligibleTiers":[{"reasonCode":"UNSUPPORTED_LOCATION","tierId":"pro"}]}`))
		case RetrieveUserQuotaSummaryPath:
			require.Equal(t, DefaultUserAgent, r.Header.Get("User-Agent"))
			require.Equal(t, DefaultAccountTrack, r.Header.Get("X-Aicode-Account-Track"))
			var reqBody map[string]any
			require.NoError(t, json.NewDecoder(r.Body).Decode(&reqBody))
			require.Equal(t, map[string]any{"project": "aicode-consumers"}, reqBody)
			// One bucket has explicit 0, another omits remainingFraction (nil).
			_, _ = w.Write([]byte(`{"description":"summary","groups":[{"displayName":"G1","buckets":[{"bucketId":"b0","displayName":"Zero","window":"5h","resetTime":"2030-01-01T00:00:00Z","remainingFraction":0},{"bucketId":"bnil","displayName":"Unknown","window":"24h"}]}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{
		UserInfoURL:      srv.URL + "/userinfo",
		CloudCodeBaseURL: srv.URL,
	})

	ui, err := c.FetchUserInfo(context.Background(), "test-at", "")
	require.NoError(t, err)
	require.Equal(t, "gid-123", ui.ID)
	require.Equal(t, "owner@example.com", ui.Email)

	lca, err := c.LoadCodeAssist(context.Background(), "test-at", "")
	require.NoError(t, err)
	require.Equal(t, "proj-1", lca.CloudAICompanionProject)
	require.Equal(t, "pro", lca.EffectiveTier().ID)
	require.Len(t, lca.AllowedTiers, 1)
	require.Len(t, lca.IneligibleTiers, 1)
	require.Equal(t, "UNSUPPORTED_LOCATION", lca.IneligibleTiers[0].ReasonCode)
	require.Equal(t, "pro", lca.IneligibleTiers[0].TierID)

	qs, err := c.RetrieveUserQuotaSummary(context.Background(), "test-at", " aicode-consumers ", "")
	require.NoError(t, err)
	require.Len(t, qs.Groups, 1)
	require.Len(t, qs.Groups[0].Buckets, 2)
	require.NotNil(t, qs.Groups[0].Buckets[0].RemainingFraction)
	require.Equal(t, 0.0, *qs.Groups[0].Buckets[0].RemainingFraction)
	require.Nil(t, qs.Groups[0].Buckets[1].RemainingFraction)
}

func TestRetrieveUserQuotaSummaryOmitsWhitespaceProject(t *testing.T) {
	var gotBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, RetrieveUserQuotaSummaryPath, r.URL.Path)
		require.Equal(t, DefaultUserAgent, r.Header.Get("User-Agent"))
		require.Equal(t, DefaultAccountTrack, r.Header.Get("X-Aicode-Account-Track"))
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		gotBody = string(raw)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"groups":[]}`))
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{CloudCodeBaseURL: srv.URL})
	_, err := c.RetrieveUserQuotaSummary(context.Background(), "test-at", "   ", "")
	require.NoError(t, err)
	require.Equal(t, `{}`, gotBody)
}

func TestClientCanceledAndInvalidProxy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-time.After(2 * time.Second):
			w.WriteHeader(http.StatusOK)
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{
		ClientSecret:   "test-antigravity-secret",
		TokenURL:       srv.URL,
		RequestTimeout: 5 * time.Second,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	_, err := c.RefreshToken(ctx, "rt", "")
	require.True(t, IsOAuthErrorKind(err, ErrKindCanceled))

	_, err = c.RefreshToken(context.Background(), "rt", "://bad-proxy")
	require.True(t, IsOAuthErrorKind(err, ErrKindTransient))
}
