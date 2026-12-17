package service

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
)

// claudeInboundRequestBodyKey stores the request-level inbound body facts of
// a Claude Messages / count_tokens request (set by the handler right after
// the body is read and decoded; never changed afterwards).
const claudeInboundRequestBodyKey = "claude_inbound_request_body"

// ClaudeInboundRequestBody describes how the client sent the request body.
type ClaudeInboundRequestBody struct {
	// Encoding is the client's request content coding: identity, gzip or zstd.
	Encoding string
	// WireBytes is the body size as received (before decoding).
	WireBytes int64
	// DecodedBytes is the decoded body size, frozen before any rewrite.
	DecodedBytes int64
}

// SetClaudeInboundRequestBody records the inbound body facts on the request.
func SetClaudeInboundRequestBody(c *gin.Context, facts ClaudeInboundRequestBody) {
	if c == nil {
		return
	}
	c.Set(claudeInboundRequestBodyKey, facts)
}

// ClaudeInboundRequestBodyFrom returns the inbound body facts, if recorded.
func ClaudeInboundRequestBodyFrom(c *gin.Context) (ClaudeInboundRequestBody, bool) {
	if c == nil {
		return ClaudeInboundRequestBody{}, false
	}
	value, ok := c.Get(claudeInboundRequestBodyKey)
	if !ok {
		return ClaudeInboundRequestBody{}, false
	}
	facts, ok := value.(ClaudeInboundRequestBody)
	return facts, ok
}

// claudeUpstreamWireBody returns the bytes to send for one upstream attempt
// and their content coding ("" = plain). The gateway keeps the client's gzip
// only toward official Anthropic (or an explicitly configured origin): the
// inbound coding must have been gzip, the emergency switch
// gateway.claude_request_gzip_upstream must be on, and targetURL must be the
// official Messages/count_tokens endpoint or an origin listed in
// gateway.claude_request_gzip_upstream_hosts. The final plain body is always
// re-gzipped (the inbound wire bytes are never reused: the body may have been
// rewritten). Any failure falls back to the plain body.
//
// It is decided per attempt from targetURL; callers must not cache it.
func (s *GatewayService) claudeUpstreamWireBody(ctx context.Context, c *gin.Context, targetURL string, body []byte) ([]byte, string) {
	if !s.claudeUpstreamGzipAllowed(c, targetURL) {
		return body, ""
	}
	// Wait for the encode slot on the client's request context: streaming
	// builders get a context detached from client cancellation (for the
	// upstream HTTP lifetime), which must not keep a gone client's encode
	// queued.
	encodeCtx := ctx
	if c != nil && c.Request != nil {
		encodeCtx = c.Request.Context()
	}
	encoded, err := httputil.GzipEncodeRequestBody(encodeCtx, body)
	if err != nil {
		logger.LegacyPrintf("service.gateway", "Warning: gzip of upstream request body failed, sending plain: %v", err)
		return body, ""
	}
	return encoded, httputil.ContentEncodingGzip
}

func (s *GatewayService) claudeUpstreamGzipAllowed(c *gin.Context, targetURL string) bool {
	if s == nil || s.cfg == nil || !s.cfg.Gateway.ClaudeRequestGzipUpstream {
		return false
	}
	facts, ok := ClaudeInboundRequestBodyFrom(c)
	if !ok || facts.Encoding != httputil.ContentEncodingGzip {
		return false
	}
	target, err := url.Parse(targetURL)
	if err != nil {
		return false
	}
	if isOfficialAnthropicMessagesTarget(target) {
		return true
	}
	origin, ok := httpsOriginOf(target)
	if !ok {
		return false
	}
	for _, allowed := range s.cfg.Gateway.ClaudeRequestGzipUpstreamHosts {
		if normalized, err := NormalizeClaudeGzipUpstreamOrigin(allowed); err == nil && normalized == origin {
			return true
		}
	}
	return false
}

// isOfficialAnthropicMessagesTarget: https, host api.anthropic.com
// (case-insensitive), port empty or 443, no userinfo, path exactly
// /v1/messages or /v1/messages/count_tokens (the query is ignored).
func isOfficialAnthropicMessagesTarget(target *url.URL) bool {
	if target == nil || target.Opaque != "" || target.User != nil || !strings.EqualFold(target.Scheme, "https") {
		return false
	}
	if !strings.EqualFold(target.Hostname(), "api.anthropic.com") {
		return false
	}
	if port := target.Port(); port != "" && port != "443" {
		return false
	}
	// Compare the path as it is sent (escaped form), not only decoded.
	path := target.EscapedPath()
	return path == "/v1/messages" || path == "/v1/messages/count_tokens"
}

// httpsOriginOf returns the normalized origin "https://host[:port]" of an
// https URL without userinfo (host lowercased, default port 443 dropped).
func httpsOriginOf(target *url.URL) (string, bool) {
	if target == nil || target.Opaque != "" || target.User != nil || !strings.EqualFold(target.Scheme, "https") {
		return "", false
	}
	host := strings.ToLower(target.Hostname())
	if host == "" {
		return "", false
	}
	port := target.Port()
	if port == "" || port == "443" {
		if strings.Contains(host, ":") {
			host = "[" + host + "]"
		}
		return "https://" + host, true
	}
	return "https://" + net.JoinHostPort(host, port), true
}

// NormalizeClaudeGzipUpstreamOrigin validates one
// gateway.claude_request_gzip_upstream_hosts entry: an https origin with no
// userinfo, path (a single "/" is allowed), query or fragment. It returns the
// normalized origin used for matching.
func NormalizeClaudeGzipUpstreamOrigin(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("invalid origin %q: %w", raw, err)
	}
	if parsed.Path != "" && parsed.Path != "/" {
		return "", fmt.Errorf("origin %q must not have a path", raw)
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return "", fmt.Errorf("origin %q must not have a query or fragment", raw)
	}
	origin, ok := httpsOriginOf(parsed)
	if !ok {
		return "", fmt.Errorf("origin %q must be https://host[:port] without userinfo", raw)
	}
	return origin, nil
}

// applyClaudeUpstreamBodyEncodingHeaders runs at the end of an Anthropic
// builder's header handling: no inbound or admin-set Content-Encoding /
// Content-Length header survives, and Content-Encoding is set only when the
// wire body was encoded here. req.ContentLength comes from the body reader.
func applyClaudeUpstreamBodyEncodingHeaders(req *http.Request, encoding string) {
	if req == nil {
		return
	}
	req.Header.Del("Content-Encoding")
	req.Header.Del("Content-Length")
	if encoding != "" {
		req.Header.Set("Content-Encoding", encoding)
	}
}
