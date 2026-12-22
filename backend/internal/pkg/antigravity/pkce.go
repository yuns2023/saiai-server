package antigravity

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/url"
	"strings"
)

// GenerateState generates a cryptographically random URL-safe OAuth state string.
func GenerateState() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GenerateSessionID generates a cryptographically random opaque session ID.
func GenerateSessionID() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// GenerateCodeVerifier generates an RFC 7636 PKCE code verifier (43 chars base64url).
func GenerateCodeVerifier() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GenerateCodeChallenge computes the RFC 7636 S256 PKCE code challenge.
func GenerateCodeChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// BuildAuthorizationURL constructs the Google OAuth 2.0 authorization URL for
// Antigravity using the fixed redirect URI and authorize scope.
func BuildAuthorizationURL(authorizeBaseURL, clientID, state, codeChallenge string) string {
	base := strings.TrimSpace(authorizeBaseURL)
	if base == "" {
		base = AuthorizeURL
	}
	cid := strings.TrimSpace(clientID)
	if cid == "" {
		cid = DefaultClientID
	}
	q := url.Values{}
	q.Set("client_id", cid)
	q.Set("redirect_uri", DefaultRedirectURI)
	q.Set("response_type", "code")
	q.Set("scope", AuthorizeScope)
	q.Set("access_type", "offline")
	q.Set("prompt", "consent")
	q.Set("code_challenge", codeChallenge)
	q.Set("code_challenge_method", "S256")
	q.Set("state", state)
	return base + "?" + q.Encode()
}
