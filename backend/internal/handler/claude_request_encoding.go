package handler

import (
	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// claudeRequestBodyLimit is the Anthropic decoded request-body limit: the
// same gateway.max_body_size that caps the wire body on /v1/messages.
func (h *GatewayHandler) claudeRequestBodyLimit() int64 {
	if h != nil && h.cfg != nil && h.cfg.Gateway.MaxBodySize > 0 {
		return h.cfg.Gateway.MaxBodySize
	}
	return 256 << 20
}

// decodeClaudeRequestBody decodes a Messages / count_tokens body sent with
// Content-Encoding gzip or zstd (identity passes through), records the
// request-level inbound facts (coding, wire size, decoded size) in the gin
// context, and removes Content-Encoding / Content-Length from the inbound
// headers so nothing downstream sees a coding the body no longer has. On
// failure it writes the Anthropic error (415 / 400 / 413 request_too_large)
// and returns false.
func (h *GatewayHandler) decodeClaudeRequestBody(c *gin.Context, wire []byte) ([]byte, bool) {
	values := c.Request.Header.Values("Content-Encoding")
	limit := h.claudeRequestBodyLimit()
	encoding, err := pkghttputil.ParseRequestContentEncoding(values)
	body := wire
	if err == nil {
		body, err = pkghttputil.DecodeRequestBody(c.Request.Context(), wire, encoding, limit)
	}
	if err != nil {
		status, errType, message := pkghttputil.AnthropicRequestDecodeError(err, limit)
		h.errorResponse(c, status, errType, message)
		return nil, false
	}
	service.SetClaudeInboundRequestBody(c, service.ClaudeInboundRequestBody{
		Encoding:     encoding,
		WireBytes:    int64(len(wire)),
		DecodedBytes: int64(len(body)),
	})
	// Always drop both headers: nothing downstream may see a coding or a
	// length the plain body no longer has. c.Request.ContentLength is left as
	// the wire size (it describes what was received; no later reader uses it
	// as the plain length, and outbound requests get their own length).
	c.Request.Header.Del("Content-Encoding")
	c.Request.Header.Del("Content-Length")
	return body, true
}
