package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// ForwardNativeCodexImage preserves the standalone image_gen protocol used by
// official Codex. It does not use the public Images-to-Responses adapter.
// An OAuth account calls ChatGPT directly; a Codex native relay account
// forwards the same request to another Gateway, which owns turn state.
func (s *OpenAIGatewayService) ForwardNativeCodexImage(
	ctx context.Context, c *gin.Context, account *Account, endpoint string, body []byte, model, imageSize string,
) (*OpenAIForwardResult, error) {
	if account == nil || !account.IsOpenAICodexNativeImageCapable() {
		return nil, fmt.Errorf("native Codex images require an OpenAI OAuth or Codex native relay account")
	}
	if c == nil || c.Request == nil || !openai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator")) {
		return nil, fmt.Errorf("native Codex images require the official Codex client")
	}
	if endpoint != OpenAIImageEndpointGenerations && endpoint != OpenAIImageEndpointEdits {
		return nil, fmt.Errorf("unsupported native Codex image endpoint")
	}
	nativeRelay := account.IsOpenAICodexNativeRelay()
	var target *url.URL
	if nativeRelay {
		relayTarget, err := s.nativeCodexImageRelayTarget(c, account, endpoint)
		if err != nil {
			return nil, err
		}
		target = relayTarget
	}
	ctx = s.withOpenAIProviderAttemptBudget(ctx, c, account)
	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, err
	}
	if !nativeRelay {
		target, err = url.Parse(strings.TrimSuffix(chatgptCodexURL, "/responses") + "/images/" + endpoint)
		if err != nil {
			return nil, err
		}
	}
	target.RawQuery = c.Request.URL.RawQuery
	sendBody := body
	targetInstallationID := ""
	if !nativeRelay {
		sendBody, targetInstallationID, err = s.prepareOpenAICodexInstallationIDImageRequest(account, c.Request.Header, body, cachedOpenAIDecodedRequestBody(c))
		if err != nil {
			return nil, err
		}
	}
	req, err := http.NewRequestWithContext(WithNativeCodexRedirectPolicy(ctx), http.MethodPost, target.String(), bytes.NewReader(sendBody))
	if err != nil {
		return nil, err
	}
	// The original wire bytes are forwarded, so Content-Encoding and
	// Content-Type are copied with them; the transport sets the length.
	copyOpenAINativeRequestHeaders(req.Header, c.Request.Header, false)
	if !nativeRelay {
		applyOpenAICodexNormalizedUserAgent(account, req.Header)
	}
	if targetInstallationID != "" {
		rewriteOpenAICodexInstallationIDHeaders(req.Header, targetInstallationID)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if nativeRelay {
		// Turn state and session headers stay verbatim: the next Gateway
		// validates them against the account it selects.
		if accountID := strings.TrimSpace(c.GetHeader("chatgpt-account-id")); accountID != "" {
			req.Header.Set("chatgpt-account-id", accountID)
		}
		req.Header.Set(openAINativeRelayChainHeader, appendOpenAINativeRelayChain(c.GetHeader(openAINativeRelayChainHeader), s.openAINativeRelayID()))
	} else {
		req.Host = "chatgpt.com"
		if accountID := account.GetChatGPTAccountID(); accountID != "" {
			req.Header.Set("Chatgpt-Account-Id", accountID)
		}
		if err := s.validateOpenAINativeTurnState(c.Request.Context(), account, getOpenAIUserIDFromContext(c), s.openAINativeResponseSessionHash(c), c.Request.Header); err != nil {
			return nil, err
		}
	}
	// Image generation is not replay-safe. Preserve any supplied idempotency
	// header but do not allow Transport to replay the POST body implicitly.
	req.GetBody = nil
	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	started := time.Now()
	// Official Codex sends image_gen through the same reqwest/OpenSSL client
	// as its other HTTP calls, so the Codex HTTP identity applies here too.
	resp, err := s.doOpenAIUpstreamWithPolicy(req, proxyURL, account.ID, account.Concurrency,
		codexTransportPolicyFor(s.cfg, account, tlsfingerprint.RoleHTTP, req.Header.Get("User-Agent")))
	if err != nil {
		if nativeRelay {
			if isOpenAIProviderAttemptBudgetError(err) {
				// A local budget refusal never reached the next Gateway.
				return nil, err
			}
			err = redactOpenAINativeRelayError(err, token)
			safeErr := sanitizeUpstreamErrorMessage(err.Error())
			setOpsUpstreamError(c, 0, safeErr, "")
			appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
				Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
				Kind: "request_error", Message: safeErr,
			})
		}
		return nil, fmt.Errorf("native Codex image request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if nativeRelay {
		// Nothing from the next hop may echo this hop's credential: headers
		// reach the client, Ops (request id) and the usage result.
		resp.Header = redactOpenAINativeRelayHeaders(resp.Header, token)
	}
	if nativeRelay && resp.StatusCode >= 300 && resp.StatusCode < 400 {
		// The redirect policy returned the first response. It is neither an
		// image nor billable: relay it once and stop.
		payload, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		payload = redactOpenAINativeRelayToken(payload, token)
		s.writeOpenAIResponseHeaders(c.Writer.Header(), resp.Header, account)
		c.Status(resp.StatusCode)
		_, _ = c.Writer.Write(payload)
		if readErr != nil {
			return nil, redactOpenAINativeRelayError(readErr, token)
		}
		return nil, fmt.Errorf("native Codex image relay redirect rejected: status %d", resp.StatusCode)
	}
	if nativeRelay && resp.StatusCode >= http.StatusBadRequest {
		// Branch before the image reader so an oversized or truncated error
		// body still keeps the next hop's status. Same boundary as relayed
		// Responses errors: redacted, recorded, quota exhaustion mapped once.
		errorBody, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		return s.handleNativeRelayErrorResponse(resp, c, account, redactOpenAINativeRelayToken(errorBody, token))
	}
	responseBody, err := s.readOpenAIImageResponse(resp.Body)
	if err != nil {
		if nativeRelay {
			return nil, redactOpenAINativeRelayError(err, token)
		}
		return nil, err
	}
	if nativeRelay {
		// The next hop's body reaches the client too; same raw-byte rule as
		// the Responses relay error path.
		responseBody = redactOpenAINativeRelayToken(responseBody, token)
	}
	s.writeOpenAINativeResponseHeaders(c.Writer.Header(), resp.Header)
	contentType := resp.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/json"
	}
	c.Data(resp.StatusCode, contentType, responseBody)
	if resp.StatusCode >= http.StatusBadRequest {
		markOpsUpstreamBodyRelayed(c, resp.StatusCode)
		// Return the provider's actual error once. Do not automatically repeat
		// a possibly accepted image job on this or another pooled account.
		return nil, fmt.Errorf("native Codex image upstream returned status %d", resp.StatusCode)
	}
	if !nativeRelay && resp.StatusCode >= 200 && resp.StatusCode < 300 && !gjson.GetBytes(responseBody, "error").Exists() && len(gjson.GetBytes(responseBody, "data").Array()) > 0 {
		s.renewOpenAINativeTurnStateAfterSuccess(ctx, account, getOpenAIUserIDFromContext(c), openAINativeTurnStateKeys(getOpenAIUserIDFromContext(c), c.Request.Header, nil))
	}
	requestID := resp.Header.Get("X-Request-Id")
	if requestID == "" {
		requestID = resp.Header.Get("X-Codex-Imagegen-Request-Id")
	}
	usage, imageCount := s.resolveOpenAIImageResponseUsage(ctx, account, model, requestID, contentType, responseBody)
	return &OpenAIForwardResult{
		UpstreamEndpoint: req.URL.Path,
		RequestID:        requestID, Usage: OpenAIUsage{InputTokens: usage.totalInputTokens(), OutputTokens: usage.ImageOutputTokens},
		Model: model, BillingModel: model, UpstreamModel: model, ResponseHeaders: resp.Header.Clone(), Duration: time.Since(started),
		TextInputTokens: usage.TextInputTokens, ImageInputTokens: usage.ImageInputTokens, ImageOutputTokens: usage.ImageOutputTokens,
		ImageCount: imageCount, ImageSize: imageSize, MediaType: "image",
	}, nil
}

// nativeCodexImageRelayTarget validates the relay account before any network
// I/O and returns the next Gateway's native image URL. Refusals are written
// to the client with the same statuses as the Responses relay.
func (s *OpenAIGatewayService) nativeCodexImageRelayTarget(c *gin.Context, account *Account, endpoint string) (*url.URL, error) {
	reject := func(status int, errType, message string) error {
		c.JSON(status, gin.H{"error": gin.H{"type": errType, "message": message}})
		return errors.New("native Codex image relay: " + message)
	}
	if openAINativeRelayChainContains(c.GetHeader(openAINativeRelayChainHeader), s.openAINativeRelayID()) {
		return nil, reject(http.StatusLoopDetected, "relay_loop_detected", "OpenAI relay loop detected")
	}
	raw := strings.TrimSpace(account.GetCredential("base_url"))
	if raw == "" || isOfficialOpenAIModelsBaseURL(raw) {
		return nil, reject(http.StatusBadRequest, "invalid_request_error", "Codex native relay requires an upstream Gateway Base URL and cannot target api.openai.com")
	}
	validated, err := s.validateUpstreamBaseURL(raw)
	if err != nil {
		return nil, reject(http.StatusBadRequest, "invalid_request_error", "Codex native relay Base URL is not allowed")
	}
	target, err := buildOpenAINativeImageRelayURL(validated, endpoint)
	if err != nil {
		return nil, reject(http.StatusBadRequest, "invalid_request_error", "Codex native relay Base URL must be a Gateway root URL")
	}
	return target, nil
}

// buildOpenAINativeImageRelayURL maps a Gateway root (optionally ending in
// /v1) to its /v1/codex/images/<endpoint> route.
func buildOpenAINativeImageRelayURL(base, endpoint string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(base))
	if err != nil {
		return nil, err
	}
	if parsed.Scheme == "" || parsed.Host == "" || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return nil, errors.New("relay base URL must be an absolute URL without query or fragment")
	}
	path := strings.TrimRight(parsed.Path, "/")
	if strings.HasSuffix(path, "/responses") {
		return nil, errors.New("relay base URL must be a Gateway root, not a Responses URL")
	}
	if !strings.HasSuffix(path, "/v1") {
		path += "/v1"
	}
	parsed.Path = path + "/codex/images/" + endpoint
	parsed.RawPath = ""
	return parsed, nil
}

func redactOpenAINativeRelayToken(payload []byte, token string) []byte {
	if token == "" || !bytes.Contains(payload, []byte(token)) {
		return payload
	}
	return bytes.ReplaceAll(payload, []byte(token), []byte("[REDACTED]"))
}

func redactOpenAINativeRelayHeaders(headers http.Header, token string) http.Header {
	if token == "" || headers == nil {
		return headers
	}
	redacted := make(http.Header, len(headers))
	for name, values := range headers {
		copied := make([]string, len(values))
		for i, value := range values {
			copied[i] = strings.ReplaceAll(value, token, "[REDACTED]")
		}
		redacted[name] = copied
	}
	return redacted
}

// openAINativeRelayRedactedError hides this hop's credential from the message
// that reaches logs and Ops while keeping the cause for errors.Is/As.
type openAINativeRelayRedactedError struct {
	message string
	cause   error
}

func (e *openAINativeRelayRedactedError) Error() string { return e.message }
func (e *openAINativeRelayRedactedError) Unwrap() error { return e.cause }

func redactOpenAINativeRelayError(err error, token string) error {
	if err == nil || token == "" || !strings.Contains(err.Error(), token) {
		return err
	}
	return &openAINativeRelayRedactedError{message: strings.ReplaceAll(err.Error(), token, "[REDACTED]"), cause: err}
}
