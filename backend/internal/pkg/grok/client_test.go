//go:build unit

package grok

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestClient_StartDeviceCode(t *testing.T) {
	var gotForm url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/x-www-form-urlencoded", r.Header.Get("Content-Type"))
		require.Empty(t, r.Header.Get("Cookie"))
		raw, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		gotForm, err = url.ParseQuery(string(raw))
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"device_code": "dev-secret-123",
			"user_code": "ABCD-EFGH",
			"verification_uri": "https://accounts.x.ai/oauth2/device",
			"verification_uri_complete": "https://accounts.x.ai/oauth2/device?user_code=ABCD-EFGH",
			"expires_in": 1800,
			"interval": 5
		}`))
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{DeviceCodeURL: srv.URL})
	res, err := c.StartDeviceCode(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, DefaultClientID, gotForm.Get("client_id"))
	require.Equal(t, DefaultScopes, gotForm.Get("scope"))
	require.Empty(t, gotForm.Get("client_secret"))
	require.Equal(t, "dev-secret-123", res.DeviceCode)
	require.Equal(t, "ABCD-EFGH", res.UserCode)
	require.Equal(t, "https://accounts.x.ai/oauth2/device?user_code=ABCD-EFGH", res.VerificationURIComplete)
	require.Equal(t, int64(1800), res.ExpiresIn)
	require.Equal(t, int64(5), res.Interval)
}

func TestClient_PollDeviceToken_SuccessAndErrors(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		var gotForm url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			gotForm, _ = url.ParseQuery(string(raw))
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"access_token": "at-jwt-123",
				"refresh_token": "rt-456",
				"id_token": "should-not-retain",
				"expires_in": 21600,
				"token_type": "Bearer",
				"scope": "openid offline_access"
			}`))
		}))
		defer srv.Close()

		c := NewClient(ClientConfig{TokenURL: srv.URL})
		tok, err := c.PollDeviceToken(context.Background(), "dev-code-1", "")
		require.NoError(t, err)
		require.Equal(t, DeviceCodeGrantType, gotForm.Get("grant_type"))
		require.Equal(t, DefaultClientID, gotForm.Get("client_id"))
		require.Equal(t, "dev-code-1", gotForm.Get("device_code"))
		require.Equal(t, "at-jwt-123", tok.AccessToken)
		require.Equal(t, "rt-456", tok.RefreshToken)
		require.Equal(t, int64(21600), tok.ExpiresIn)
	})

	cases := []struct {
		name     string
		status   int
		body     string
		wantKind ErrorKind
	}{
		{"pending", http.StatusBadRequest, `{"error":"authorization_pending","error_description":"secret-leak-token"}`, ErrKindAuthorizationPending},
		{"slow_down", http.StatusBadRequest, `{"error":"slow_down"}`, ErrKindSlowDown},
		{"expired", http.StatusBadRequest, `{"error":"expired_token"}`, ErrKindExpiredToken},
		{"denied", http.StatusBadRequest, `{"error":"access_denied"}`, ErrKindAccessDenied},
		{"invalid_grant", http.StatusBadRequest, `{"error":"invalid_grant"}`, ErrKindAccountAuthRevoked},
		{"rate_limited", http.StatusTooManyRequests, `{"error":"rate_limit"}`, ErrKindRateLimited},
		{"server_500_with_invalid_grant", http.StatusInternalServerError, `{"error":"invalid_grant"}`, ErrKindTransient},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()

			c := NewClient(ClientConfig{TokenURL: srv.URL})
			_, err := c.PollDeviceToken(context.Background(), "dev-1", "")
			require.Error(t, err)
			require.True(t, IsOAuthErrorKind(err, tc.wantKind), "got err=%v want kind=%s", err, tc.wantKind)
			require.NotContains(t, err.Error(), "secret-leak-token")
		})
	}
}

func TestClient_RefreshToken(t *testing.T) {
	t.Run("rotated_refresh_token", func(t *testing.T) {
		var gotForm url.Values
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			gotForm, _ = url.ParseQuery(string(raw))
			_, _ = w.Write([]byte(`{"access_token":"new-at","refresh_token":"new-rt","expires_in":21600,"token_type":"Bearer"}`))
		}))
		defer srv.Close()

		c := NewClient(ClientConfig{TokenURL: srv.URL})
		tok, err := c.RefreshToken(context.Background(), "old-rt", "")
		require.NoError(t, err)
		require.Equal(t, "refresh_token", gotForm.Get("grant_type"))
		require.Equal(t, DefaultClientID, gotForm.Get("client_id"))
		require.Equal(t, "old-rt", gotForm.Get("refresh_token"))
		require.Equal(t, "new-at", tok.AccessToken)
		require.Equal(t, "new-rt", tok.RefreshToken)
		require.Equal(t, int64(21600), tok.ExpiresIn)
	})

	t.Run("invalid_grant_400_is_revoked", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"do-not-leak-rt"}`))
		}))
		defer srv.Close()

		c := NewClient(ClientConfig{TokenURL: srv.URL})
		_, err := c.RefreshToken(context.Background(), "old-rt", "")
		require.True(t, IsOAuthErrorKind(err, ErrKindAccountAuthRevoked))
		require.NotContains(t, err.Error(), "do-not-leak-rt")
	})

	t.Run("500_with_invalid_grant_stays_transient", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
		}))
		defer srv.Close()

		c := NewClient(ClientConfig{TokenURL: srv.URL})
		_, err := c.RefreshToken(context.Background(), "old-rt", "")
		require.True(t, IsOAuthErrorKind(err, ErrKindTransient))
	})
}

func TestClient_FetchUserSubscription(t *testing.T) {
	var gotHeaders http.Header
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotHeaders = r.Header.Clone()
		w.Header().Set("Set-Cookie", "cf_clearance=secret")
		_, _ = w.Write([]byte(`{
			"userId": "usr_123",
			"email": "grok@example.com",
			"subscriptionTier": "GrokPro",
			"hasGrokCodeAccess": true,
			"userBlockedReason": null,
			"codingDataRetentionOptOut": true
		}`))
	}))
	defer srv.Close()

	c := NewClient(ClientConfig{ChatProxyBaseURL: srv.URL})
	sub, err := c.FetchUserSubscription(context.Background(), "tok-abc", "")
	require.NoError(t, err)
	require.Equal(t, UserSubscriptionPath, gotPath)
	require.Equal(t, "Bearer tok-abc", gotHeaders.Get("Authorization"))
	require.Equal(t, TokenAuthHeaderValue, gotHeaders.Get(TokenAuthHeaderName))
	require.Equal(t, DefaultClientIdentifier, gotHeaders.Get("x-grok-client-identifier"))
	require.Equal(t, DefaultClientVersion, gotHeaders.Get("x-grok-client-version"))
	require.Equal(t, DefaultUserAgent, gotHeaders.Get("User-Agent"))
	require.Empty(t, gotHeaders.Get("Cookie"))
	require.Equal(t, "usr_123", sub.UserID)
	require.Equal(t, "grok@example.com", sub.Email)
	require.Equal(t, "GrokPro", sub.SubscriptionTier)
	require.True(t, sub.HasGrokCodeAccess)
	require.Empty(t, sub.UserBlockedReason)
	require.True(t, sub.CodingDataRetentionOptOut)

	// Verify error never echoes Authorization token or body.
	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"message":"Bearer tok-secret-999 rejected"}`))
	}))
	defer errSrv.Close()
	c2 := NewClient(ClientConfig{ChatProxyBaseURL: errSrv.URL})
	_, err = c2.FetchUserSubscription(context.Background(), "tok-secret-999", "")
	require.Error(t, err)
	require.False(t, strings.Contains(err.Error(), "tok-secret-999"))
}
