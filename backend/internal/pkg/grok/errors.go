package grok

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrorKind classifies upstream Grok OAuth and control-plane failures without
// leaking tokens, secrets, cookies, or raw upstream response bodies.
type ErrorKind string

const (
	// ErrKindAuthorizationPending indicates the user has not completed browser
	// approval for the device code yet (RFC 8628 authorization_pending).
	ErrKindAuthorizationPending ErrorKind = "authorization_pending"
	// ErrKindSlowDown indicates the client should slow down device code polling
	// (RFC 8628 slow_down).
	ErrKindSlowDown ErrorKind = "slow_down"
	// ErrKindExpiredToken indicates the device code expired (RFC 8628 expired_token).
	ErrKindExpiredToken ErrorKind = "expired_token"
	// ErrKindAccessDenied indicates the user denied device authorization (RFC 8628 access_denied).
	ErrKindAccessDenied ErrorKind = "access_denied"
	// ErrKindAccountAuthRevoked indicates a refresh token or grant is permanently
	// revoked (HTTP 400/401 with invalid_grant or access_denied).
	ErrKindAccountAuthRevoked ErrorKind = "account_auth_revoked"
	// ErrKindClientConfig indicates a client-side OAuth configuration error.
	ErrKindClientConfig ErrorKind = "client_config"
	// ErrKindRateLimited indicates HTTP 429 from upstream.
	ErrKindRateLimited ErrorKind = "rate_limited"
	// ErrKindTransient indicates 5xx, network/proxy errors, timeouts, oversize
	// bodies, malformed JSON, or other non-permanent upstream failures.
	ErrKindTransient ErrorKind = "transient"
	// ErrKindCanceled indicates context cancellation or deadline exceeded.
	ErrKindCanceled ErrorKind = "canceled"
)

// OAuthError is a structured, secret-safe error returned by the Grok client.
// Its Error() string never includes tokens, cookies, or raw upstream bodies.
type OAuthError struct {
	Kind        ErrorKind
	HTTPStatus  int
	OAuthCode   string
	SafeMessage string
}

func (e *OAuthError) Error() string {
	if e == nil {
		return "<nil>"
	}
	parts := []string{fmt.Sprintf("grok_error kind=%s", e.Kind)}
	if e.HTTPStatus > 0 {
		parts = append(parts, fmt.Sprintf("http_status=%d", e.HTTPStatus))
	}
	if e.OAuthCode != "" {
		parts = append(parts, fmt.Sprintf("oauth_code=%s", e.OAuthCode))
	}
	if e.SafeMessage != "" {
		parts = append(parts, fmt.Sprintf("msg=%q", e.SafeMessage))
	}
	return strings.Join(parts, " ")
}

// IsOAuthErrorKind reports whether err wraps an *OAuthError with the given kind.
func IsOAuthErrorKind(err error, kind ErrorKind) bool {
	var oauthErr *OAuthError
	return errors.As(err, &oauthErr) && oauthErr.Kind == kind
}

// AsOAuthError extracts an *OAuthError from err if present.
func AsOAuthError(err error) (*OAuthError, bool) {
	var oauthErr *OAuthError
	if errors.As(err, &oauthErr) {
		return oauthErr, true
	}
	return nil, false
}

// classifyDeviceTokenHTTPError maps non-2xx responses from RFC 8628 device
// token polling. HTTP 5xx is always ErrKindTransient regardless of body.
func classifyDeviceTokenHTTPError(status int, body []byte) *OAuthError {
	if status == http.StatusTooManyRequests {
		return &OAuthError{
			Kind:        ErrKindRateLimited,
			HTTPStatus:  status,
			SafeMessage: "upstream rate limited",
		}
	}
	if status >= 500 {
		return &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "upstream server error",
		}
	}
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		code := parseSafeOAuthCode(body)
		switch code {
		case "authorization_pending":
			return &OAuthError{
				Kind:        ErrKindAuthorizationPending,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "device authorization pending",
			}
		case "slow_down":
			return &OAuthError{
				Kind:        ErrKindSlowDown,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "device authorization polling too fast",
			}
		case "expired_token":
			return &OAuthError{
				Kind:        ErrKindExpiredToken,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "device code expired",
			}
		case "access_denied":
			return &OAuthError{
				Kind:        ErrKindAccessDenied,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "device authorization denied by user",
			}
		case "invalid_grant":
			return &OAuthError{
				Kind:        ErrKindAccountAuthRevoked,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "device grant rejected",
			}
		case "invalid_client", "unauthorized_client", "invalid_scope":
			return &OAuthError{
				Kind:        ErrKindClientConfig,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "oauth client configuration rejected",
			}
		}
	}
	return &OAuthError{
		Kind:        ErrKindTransient,
		HTTPStatus:  status,
		SafeMessage: "upstream device token request failed",
	}
}

// classifyHTTPError maps non-2xx responses from refresh_token or control-plane
// endpoints. HTTP 5xx is ALWAYS ErrKindTransient regardless of body contents.
func classifyHTTPError(status int, body []byte) *OAuthError {
	if status == http.StatusTooManyRequests {
		return &OAuthError{
			Kind:        ErrKindRateLimited,
			HTTPStatus:  status,
			SafeMessage: "upstream rate limited",
		}
	}
	if status >= 500 {
		return &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			SafeMessage: "upstream server error",
		}
	}
	if status == http.StatusBadRequest || status == http.StatusUnauthorized {
		code := parseSafeOAuthCode(body)
		switch code {
		case "invalid_grant", "access_denied":
			return &OAuthError{
				Kind:        ErrKindAccountAuthRevoked,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "oauth authorization rejected",
			}
		case "invalid_client", "unauthorized_client", "invalid_scope":
			return &OAuthError{
				Kind:        ErrKindClientConfig,
				HTTPStatus:  status,
				OAuthCode:   code,
				SafeMessage: "oauth client configuration rejected",
			}
		}
		if status == http.StatusUnauthorized {
			return &OAuthError{
				Kind:        ErrKindTransient,
				HTTPStatus:  status,
				SafeMessage: "upstream unauthorized without revocation code",
			}
		}
	}
	return &OAuthError{
		Kind:        ErrKindTransient,
		HTTPStatus:  status,
		SafeMessage: "upstream request failed",
	}
}

func parseSafeOAuthCode(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(payload.Error)) {
	case "authorization_pending",
		"slow_down",
		"expired_token",
		"access_denied",
		"invalid_grant",
		"invalid_client",
		"unauthorized_client",
		"invalid_scope":
		return strings.ToLower(strings.TrimSpace(payload.Error))
	default:
		return ""
	}
}

func classifyTransportError(err error) *OAuthError {
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return &OAuthError{
			Kind:        ErrKindCanceled,
			SafeMessage: "upstream request canceled or timed out",
		}
	}
	return &OAuthError{
		Kind:        ErrKindTransient,
		SafeMessage: "upstream transport failure",
	}
}
