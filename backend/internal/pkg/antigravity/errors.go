package antigravity

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// ErrorKind classifies upstream Antigravity OAuth and Cloud Code failures
// without leaking tokens, secrets, or raw upstream response bodies.
type ErrorKind string

const (
	// ErrKindNotConfigured indicates client_secret is missing locally.
	ErrKindNotConfigured ErrorKind = "not_configured"
	// ErrKindAccountAuthRevoked indicates the account grant/authorization is
	// permanently revoked (only HTTP 400/401 with invalid_grant or access_denied).
	ErrKindAccountAuthRevoked ErrorKind = "account_auth_revoked"
	// ErrKindClientConfig indicates a client-side OAuth configuration error
	// (invalid_client, unauthorized_client, or invalid_scope on HTTP 400/401).
	ErrKindClientConfig ErrorKind = "client_config"
	// ErrKindRateLimited indicates HTTP 429 from upstream.
	ErrKindRateLimited ErrorKind = "rate_limited"
	// ErrKindTransient indicates 5xx, network/proxy errors, timeouts, oversize
	// bodies, malformed JSON, or other non-permanent upstream failures.
	ErrKindTransient ErrorKind = "transient"
	// ErrKindCanceled indicates context cancellation or deadline exceeded.
	ErrKindCanceled ErrorKind = "canceled"
)

// OAuthError is a structured, secret-safe error returned by the Antigravity client.
// Its Error() string only includes Kind, HTTPStatus (when non-zero), OAuthCode
// (when allowlisted), RPCStatus (when allowlisted), and SafeMessage — never
// tokens, secrets, or raw bodies.
type OAuthError struct {
	Kind        ErrorKind
	HTTPStatus  int
	OAuthCode   string
	RPCStatus   string
	SafeMessage string
}

func (e *OAuthError) Error() string {
	if e == nil {
		return "<nil>"
	}
	parts := []string{fmt.Sprintf("antigravity_error kind=%s", e.Kind)}
	if e.HTTPStatus > 0 {
		parts = append(parts, fmt.Sprintf("http_status=%d", e.HTTPStatus))
	}
	if e.OAuthCode != "" {
		parts = append(parts, fmt.Sprintf("oauth_code=%s", e.OAuthCode))
	}
	if e.RPCStatus != "" {
		parts = append(parts, fmt.Sprintf("rpc_status=%s", e.RPCStatus))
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

// classifyHTTPError maps an upstream non-2xx HTTP response into a safe OAuthError.
// Critically: HTTP 5xx is ALWAYS classified as ErrKindTransient regardless of
// response body contents (even if it mentions invalid_grant).
func classifyHTTPError(status int, body []byte) *OAuthError {
	rpcStatus := parseSafeRPCStatus(body)
	if status == http.StatusTooManyRequests {
		return &OAuthError{
			Kind:        ErrKindRateLimited,
			HTTPStatus:  status,
			RPCStatus:   rpcStatus,
			SafeMessage: "upstream rate limited",
		}
	}
	if status >= 500 {
		return &OAuthError{
			Kind:        ErrKindTransient,
			HTTPStatus:  status,
			RPCStatus:   rpcStatus,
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
				RPCStatus:   rpcStatus,
				SafeMessage: "oauth authorization rejected",
			}
		case "invalid_client", "unauthorized_client", "invalid_scope":
			return &OAuthError{
				Kind:        ErrKindClientConfig,
				HTTPStatus:  status,
				OAuthCode:   code,
				RPCStatus:   rpcStatus,
				SafeMessage: "oauth client configuration rejected",
			}
		}
		if status == http.StatusUnauthorized {
			// Unknown 401 (e.g. proxy/edge auth challenge without explicit
			// invalid_grant/access_denied JSON) stays transient so we never
			// permanently disable a healthy account.
			return &OAuthError{
				Kind:        ErrKindTransient,
				HTTPStatus:  status,
				RPCStatus:   rpcStatus,
				SafeMessage: "upstream unauthorized without revocation code",
			}
		}
	}
	return &OAuthError{
		Kind:        ErrKindTransient,
		HTTPStatus:  status,
		RPCStatus:   rpcStatus,
		SafeMessage: "upstream request failed",
	}
}

// parseSafeOAuthCode extracts only allowlisted OAuth error codes from JSON bodies.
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
	case "invalid_grant", "access_denied", "invalid_client", "unauthorized_client", "invalid_scope":
		return strings.ToLower(strings.TrimSpace(payload.Error))
	default:
		return ""
	}
}

// parseSafeRPCStatus extracts only allowlisted canonical gRPC status codes
// from Google RPC error JSON bodies ({"error":{"status":"..."}}). Raw error
// messages and bodies are never parsed or retained.
func parseSafeRPCStatus(body []byte) string {
	if len(body) == 0 {
		return ""
	}
	var payload struct {
		Error struct {
			Status string `json:"status"`
		} `json:"error"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return ""
	}
	status := strings.ToUpper(strings.TrimSpace(payload.Error.Status))
	switch status {
	case "INVALID_ARGUMENT",
		"PERMISSION_DENIED",
		"FAILED_PRECONDITION",
		"RESOURCE_EXHAUSTED",
		"UNAUTHENTICATED",
		"NOT_FOUND",
		"UNAVAILABLE",
		"INTERNAL",
		"DEADLINE_EXCEEDED",
		"ABORTED",
		"UNIMPLEMENTED":
		return status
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
