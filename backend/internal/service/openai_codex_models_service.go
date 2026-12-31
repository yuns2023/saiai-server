package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httpclient"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"golang.org/x/sync/singleflight"
)

// chatgptCodexModelsURL is a variable so local tests can replace it with a
// mock server. Diagnostics must not use a real account token.
var chatgptCodexModelsURL = "https://chatgpt.com/backend-api/codex/models"

const (
	codexModelsManifestBodyLimit       int64 = 8 << 20
	codexModelsManifestCacheBodyLimit        = 1 << 20
	codexModelsManifestCacheMaxEntries       = 64
	codexModelsManifestCacheTTL              = 30 * time.Second
	codexModelsManifestCacheStaleTTL         = 5 * time.Minute
	codexModelsManifestRequestTimeout        = 15 * time.Second
)

type CodexModelsManifest struct {
	Body         []byte
	ETag         string
	upstreamETag string
	NotModified  bool
	Headers      http.Header
	// fetchedAt is when an upstream answer produced or revalidated this
	// manifest; the API-key cache keeps it on cached copies so serving from
	// that cache does not look like a new upstream success.
	fetchedAt time.Time
	// groupCacheable marks a direct answer of an OpenAI OAuth account (not a
	// native relay, not an API-key upstream or its cache).
	groupCacheable bool
}

type codexModelsManifestUpstreamError struct {
	err       error
	retryable bool
	// staleFallback marks upstream unavailability (transport failure, 429,
	// 5xx) for which the handler may serve the last good manifest. Account
	// decisions (401/403/404) and malformed manifests never qualify.
	staleFallback  bool
	upstreamStatus int
}

func (e *codexModelsManifestUpstreamError) Error() string { return e.err.Error() }
func (e *codexModelsManifestUpstreamError) Unwrap() error { return e.err }

// IsRetryableCodexModelsManifestError reports whether selecting a different
// account can reasonably recover the manifest request.
func IsRetryableCodexModelsManifestError(err error) bool {
	var upstreamErr *codexModelsManifestUpstreamError
	return errors.As(err, &upstreamErr) && upstreamErr.retryable
}

func isRetryableCodexModelsManifestTransportError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr)
}

type codexModelsManifestRequest struct {
	url                   string
	headers               http.Header
	proxyURL              string
	accountID             int64
	accountConcurrency    int
	useAPIKeyUpstream     bool
	nativeRelay           bool
	preserveClientHeaders bool
	// transportPolicy is the explicit TLS identity for the OAuth branch
	// (zero = standard Go TLS through the shared httpclient pool).
	transportPolicy tlsfingerprint.TransportPolicy
}

type codexModelsManifestCacheEntry struct {
	manifest   *CodexModelsManifest
	order      uint64
	expiresAt  time.Time
	staleUntil time.Time
}

type codexModelsManifestCacheState uint8

const (
	codexModelsManifestCacheMiss codexModelsManifestCacheState = iota
	codexModelsManifestCacheFresh
	codexModelsManifestCacheStale
)

type codexModelsManifestCache struct {
	mu        sync.Mutex
	entries   map[string]codexModelsManifestCacheEntry
	nextOrder uint64
	refresh   singleflight.Group
}

func (c *codexModelsManifestCache) get(key string, now time.Time) (*CodexModelsManifest, codexModelsManifestCacheState) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[key]
	if !ok {
		return nil, codexModelsManifestCacheMiss
	}
	if !now.Before(entry.staleUntil) {
		delete(c.entries, key)
		return nil, codexModelsManifestCacheMiss
	}
	if now.Before(entry.expiresAt) {
		return entry.manifest, codexModelsManifestCacheFresh
	}
	return entry.manifest, codexModelsManifestCacheStale
}

func (c *codexModelsManifestCache) set(key string, manifest *CodexModelsManifest, now time.Time) {
	if manifest == nil || len(manifest.Body) > codexModelsManifestCacheBodyLimit {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]codexModelsManifestCacheEntry)
	}
	if _, exists := c.entries[key]; !exists && len(c.entries) >= codexModelsManifestCacheMaxEntries {
		oldestKey := ""
		var oldestOrder uint64
		for candidateKey, entry := range c.entries {
			if !now.Before(entry.staleUntil) {
				delete(c.entries, candidateKey)
				continue
			}
			if oldestKey == "" || entry.order < oldestOrder {
				oldestKey = candidateKey
				oldestOrder = entry.order
			}
		}
		if len(c.entries) >= codexModelsManifestCacheMaxEntries && oldestKey != "" {
			delete(c.entries, oldestKey)
		}
	}
	c.nextOrder++
	c.entries[key] = codexModelsManifestCacheEntry{
		manifest:   manifest,
		order:      c.nextOrder,
		expiresAt:  now.Add(codexModelsManifestCacheTTL),
		staleUntil: now.Add(codexModelsManifestCacheStaleTTL),
	}
}

// FetchCodexModelsManifest proxies the account-authoritative Codex manifest.
// OAuth manifests are validated and otherwise passed through byte-for-byte.
// Custom platform-compatible API-key upstreams may return either a Codex
// manifest or a standard OpenAI model list; the latter receives the minimum
// shape conversion needed by Codex clients and a bounded stale-while-revalidate
// cache. Native-relay accounts preserve the manifest and identity headers.
func (s *OpenAIGatewayService) FetchCodexModelsManifest(ctx context.Context, account *Account, clientVersion, ifNoneMatch string, clientHeaders ...http.Header) (*CodexModelsManifest, error) {
	return s.fetchCodexModelsManifest(ctx, account, clientVersion, ifNoneMatch, "", false, clientHeaders...)
}

// FetchNativeCodexModelsManifest preserves the catalog request emitted by the
// client, including query order/duplicates and future application headers.
func (s *OpenAIGatewayService) FetchNativeCodexModelsManifest(ctx context.Context, account *Account, rawQuery, ifNoneMatch string, headers http.Header) (*CodexModelsManifest, error) {
	query, _ := url.ParseQuery(rawQuery)
	return s.fetchCodexModelsManifest(ctx, account, query.Get("client_version"), ifNoneMatch, rawQuery, true, headers)
}

func (s *OpenAIGatewayService) fetchCodexModelsManifest(ctx context.Context, account *Account, clientVersion, ifNoneMatch, rawQuery string, nativeIngress bool, clientHeaders ...http.Header) (*CodexModelsManifest, error) {
	if account == nil {
		return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_ACCOUNT_REQUIRED", "account is required")
	}
	clientVersion = strings.TrimSpace(clientVersion)
	if clientVersion == "" {
		clientVersion = openAICodexProbeVersion
	}
	nativeRelay := account.IsOpenAICodexNativeRelay()
	var incomingHeaders http.Header
	if len(clientHeaders) > 0 {
		incomingHeaders = clientHeaders[0]
	}
	if nativeRelay && openAINativeRelayChainContains(incomingHeaders.Get(openAINativeRelayChainHeader), s.openAINativeRelayID()) {
		return nil, infraerrors.New(http.StatusLoopDetected, "OPENAI_CODEX_MODELS_RELAY_LOOP", "OpenAI relay loop detected")
	}

	token, _, err := s.GetAccessToken(ctx, account)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_TOKEN_MISSING", "get Codex models credentials: %v", err)
	}

	endpoint := chatgptCodexModelsURL
	useAPIKeyUpstream := false
	appendModelsPath := false
	switch {
	case account.IsOpenAIOAuth():
	case account.IsOpenAIApiKey():
		baseURL := strings.TrimSpace(account.GetOpenAIBaseURL())
		if baseURL == "" || isOfficialOpenAIModelsBaseURL(baseURL) {
			return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_CODEX_MODELS_API_KEY_UPSTREAM_UNSUPPORTED", "Codex models manifest requires a custom API key upstream base URL")
		}
		validatedBaseURL, validateErr := s.validateUpstreamBaseURL(baseURL)
		if validateErr != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_API_KEY_UPSTREAM_INVALID", "invalid Codex models upstream base URL: %v", validateErr)
		}
		endpoint = validatedBaseURL
		useAPIKeyUpstream = true
		appendModelsPath = true
	default:
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_ACCOUNT_TYPE_UNSUPPORTED", "account type %q cannot fetch the Codex models manifest", account.Type)
	}

	requestURL, err := buildCodexModelsManifestURL(endpoint, appendModelsPath, clientVersion)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_REQUEST_FAILED", "build Codex models URL: %v", err)
	}
	if nativeIngress && (nativeRelay || account.IsOpenAIOAuth()) {
		requestURL.RawQuery = rawQuery
	}
	var fixedUAVersion string
	if !nativeRelay && account.IsOpenAIOAuth() && account.GetOpenAICodexUAMode() == OpenAICodexUAModeFixed {
		// Resolve the global fixed UA version once per request so query
		// client_version and outbound headers stay consistent across concurrent saves.
		fixedUAVersion = s.codexFixedUAVersion(ctx)
		applyOpenAICodexModelsURLVersion(account, requestURL, fixedUAVersion)
	}
	headers := make(http.Header)
	preserveHeaders := nativeRelay || (account.IsOpenAIOAuth() && incomingHeaders != nil)
	if preserveHeaders {
		copyOpenAINativeRequestHeaders(headers, incomingHeaders, false)
	}
	if !nativeRelay && account.IsOpenAIOAuth() && incomingHeaders != nil {
		targetInstallationID, err := s.prepareOpenAICodexInstallationIDHeadersOnly(account, incomingHeaders)
		if err != nil {
			return nil, err
		}
		if targetInstallationID != "" {
			rewriteOpenAICodexInstallationIDHeaders(headers, targetInstallationID)
		}
	}
	if nativeRelay {
		if accountID := strings.TrimSpace(incomingHeaders.Get("chatgpt-account-id")); accountID != "" {
			headers.Set("chatgpt-account-id", accountID)
		}
		headers.Set(openAINativeRelayChainHeader, appendOpenAINativeRelayChain(incomingHeaders.Get(openAINativeRelayChainHeader), s.openAINativeRelayID()))
	}
	headers.Set("Authorization", "Bearer "+token)
	if !preserveHeaders && headers.Get("Accept") == "" {
		headers.Set("Accept", "application/json")
	}
	if !preserveHeaders {
		headers.Set("Originator", "codex_cli_rs")
		headers.Set("Version", clientVersion)
		headers.Set("User-Agent", codexCLIUserAgent)
	}
	if account.IsOpenAIOAuth() {
		if accountID := strings.TrimSpace(account.GetChatGPTAccountID()); accountID != "" {
			headers.Set("ChatGPT-Account-ID", accountID)
		}
		if !nativeRelay {
			applyOpenAICodexUAPolicy(account, headers, fixedUAVersion)
		}
	} else if !preserveHeaders {
		if customUA := strings.TrimSpace(account.GetOpenAIUserAgent()); customUA != "" {
			headers.Set("User-Agent", customUA)
		}
	}

	proxyURL := ""
	if account.ProxyID != nil && account.Proxy != nil {
		proxyURL = account.Proxy.URL()
	}
	request := codexModelsManifestRequest{
		url:                   requestURL.String(),
		headers:               headers,
		proxyURL:              proxyURL,
		accountID:             account.ID,
		accountConcurrency:    account.Concurrency,
		useAPIKeyUpstream:     useAPIKeyUpstream,
		nativeRelay:           nativeRelay,
		preserveClientHeaders: preserveHeaders,
		transportPolicy:       codexTransportPolicyFor(s.cfg, account, tlsfingerprint.RoleHTTP, headers.Get("User-Agent")),
	}
	if nativeRelay {
		return s.fetchCodexModelsManifestUpstream(ctx, request, ifNoneMatch)
	}
	if useAPIKeyUpstream {
		return s.fetchCachedAPIKeyCodexModelsManifest(ctx, request, ifNoneMatch)
	}
	return s.fetchCodexModelsManifestUpstream(ctx, request, ifNoneMatch)
}

func (s *OpenAIGatewayService) fetchCachedAPIKeyCodexModelsManifest(ctx context.Context, request codexModelsManifestRequest, ifNoneMatch string) (*CodexModelsManifest, error) {
	cacheKey := buildCodexModelsManifestCacheKey(request)
	manifest, state := s.codexModelsManifestCache.get(cacheKey, time.Now())
	if state == codexModelsManifestCacheFresh {
		return codexModelsManifestForClient(manifest, ifNoneMatch), nil
	}
	resultCh := s.codexModelsManifestCache.refresh.DoChan(cacheKey, func() (any, error) {
		cached, _ := s.codexModelsManifestCache.get(cacheKey, time.Now())
		upstreamETag := ""
		if cached != nil {
			upstreamETag = cached.upstreamETag
		}
		fresh, err := s.fetchCodexModelsManifestUpstream(context.Background(), request, upstreamETag)
		if err != nil {
			return nil, err
		}
		if fresh.NotModified {
			if cached == nil {
				return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_INVALID_MANIFEST", "Codex models upstream returned 304 without a cached manifest")
			}
			revalidated := *cached
			revalidated.fetchedAt = time.Now()
			s.codexModelsManifestCache.set(cacheKey, &revalidated, time.Now())
			return &revalidated, nil
		}
		s.codexModelsManifestCache.set(cacheKey, fresh, time.Now())
		return fresh, nil
	})
	if state == codexModelsManifestCacheStale {
		return codexModelsManifestForClient(manifest, ifNoneMatch), nil
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case result := <-resultCh:
		if result.Err != nil {
			return nil, result.Err
		}
		fresh, ok := result.Val.(*CodexModelsManifest)
		if !ok || fresh == nil {
			return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_REQUEST_FAILED", "invalid shared Codex models manifest result")
		}
		return codexModelsManifestForClient(fresh, ifNoneMatch), nil
	}
}

func (s *OpenAIGatewayService) fetchCodexModelsManifestUpstream(ctx context.Context, request codexModelsManifestRequest, ifNoneMatch string) (*CodexModelsManifest, error) {
	reqCtx, cancel := context.WithTimeout(ctx, codexModelsManifestRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, request.url, nil)
	if err != nil {
		return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_REQUEST_FAILED", "create Codex models request: %v", err)
	}
	req.Header = request.headers.Clone()
	if request.preserveClientHeaders {
		req = req.WithContext(WithNativeCodexRedirectPolicy(req.Context()))
	}
	if ifNoneMatch = strings.TrimSpace(ifNoneMatch); ifNoneMatch != "" && (!request.preserveClientHeaders || len(req.Header.Values("If-None-Match")) == 0) {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}

	var resp *http.Response
	if request.useAPIKeyUpstream {
		if s.httpUpstream == nil {
			return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_UPSTREAM_NOT_CONFIGURED", "Codex models upstream HTTP client is not configured")
		}
		resp, err = s.httpUpstream.Do(req, request.proxyURL, request.accountID, request.accountConcurrency)
	} else if request.transportPolicy.Enabled() {
		// Opted-in OAuth account: the Codex control-plane request uses the
		// pinned Codex HTTP identity through the account's upstream pool.
		if s.httpUpstream == nil {
			return nil, infraerrors.New(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_UPSTREAM_NOT_CONFIGURED", "Codex models upstream HTTP client is not configured")
		}
		resp, err = doWithTransportPolicy(s.httpUpstream, req, request.proxyURL, request.accountID, request.accountConcurrency, request.transportPolicy)
	} else {
		client, clientErr := httpclient.GetClient(httpclient.Options{
			ProxyURL:              request.proxyURL,
			Timeout:               codexModelsManifestRequestTimeout,
			ResponseHeaderTimeout: 10 * time.Second,
		})
		if clientErr != nil {
			return nil, infraerrors.Newf(http.StatusInternalServerError, "OPENAI_CODEX_MODELS_PROXY_INVALID", "invalid proxy configuration: %v", clientErr)
		}
		if NativeCodexRejectsRedirects(req.Context()) {
			nativeClient := *client
			nativeClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			client = &nativeClient
		}
		resp, err = client.Do(req)
	}
	if err != nil {
		return nil, &codexModelsManifestUpstreamError{
			err:           infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_FAILED", "Codex models manifest request failed: %v", err),
			retryable:     !request.nativeRelay && isRetryableCodexModelsManifestTransportError(err),
			staleFallback: !request.nativeRelay && isRetryableCodexModelsManifestTransportError(err),
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusNotModified {
		return &CodexModelsManifest{ETag: resp.Header.Get("ETag"), NotModified: true, Headers: resp.Header.Clone(), fetchedAt: s.codexModelsManifestNow()}, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &codexModelsManifestUpstreamError{
			err: infraerrors.Newf(
				http.StatusBadGateway,
				"OPENAI_CODEX_MODELS_UPSTREAM_FAILED",
				"Codex models manifest upstream returned status %d",
				resp.StatusCode,
			),
			retryable: !request.nativeRelay && ((!request.useAPIKeyUpstream && resp.StatusCode == http.StatusUnauthorized) ||
				resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= http.StatusInternalServerError),
			// A native relay is another gateway: its 502/508 can carry a
			// downstream auth failure or relay loop, and it has its own
			// fallback, so relay errors never qualify.
			staleFallback: !request.nativeRelay && (resp.StatusCode == http.StatusTooManyRequests ||
				resp.StatusCode >= http.StatusInternalServerError),
			upstreamStatus: resp.StatusCode,
		}
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, codexModelsManifestBodyLimit+1))
	if err != nil {
		return nil, &codexModelsManifestUpstreamError{
			err:           infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_FAILED", "read Codex models manifest response: %v", err),
			retryable:     !request.nativeRelay && isRetryableCodexModelsManifestTransportError(err),
			staleFallback: !request.nativeRelay && isRetryableCodexModelsManifestTransportError(err),
		}
	}
	if int64(len(body)) > codexModelsManifestBodyLimit {
		return nil, infraerrors.New(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_INVALID_MANIFEST", "Codex models manifest exceeds the response size limit")
	}
	upstreamBody := body
	if request.useAPIKeyUpstream && !request.nativeRelay {
		body = convertOpenAIModelListToCodexManifest(body)
	}
	if err := validateCodexModelsManifestEnvelope(body); err != nil {
		return nil, &codexModelsManifestUpstreamError{
			err:       infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_INVALID_MANIFEST", "Codex models manifest has an invalid envelope: %v", err),
			retryable: !request.nativeRelay,
		}
	}
	if request.useAPIKeyUpstream && !request.nativeRelay {
		body, err = adjustAPIKeyCodexModelsManifest(body)
		if err != nil {
			return nil, infraerrors.Newf(http.StatusBadGateway, "OPENAI_CODEX_MODELS_UPSTREAM_INVALID_MANIFEST", "adjust Codex models manifest: %v", err)
		}
	}
	manifest := &CodexModelsManifest{Body: body, ETag: resp.Header.Get("ETag"), Headers: resp.Header.Clone(), fetchedAt: s.codexModelsManifestNow(),
		groupCacheable: !request.useAPIKeyUpstream && !request.nativeRelay}
	if request.useAPIKeyUpstream && !request.nativeRelay {
		manifest.upstreamETag = manifest.ETag
		if !bytes.Equal(body, upstreamBody) {
			manifest.ETag = codexModelsManifestBodyETag(body)
		}
	}
	return manifest, nil
}

func codexModelsManifestBodyETag(body []byte) string {
	sum := sha256.Sum256(body)
	return fmt.Sprintf(`"%x"`, sum)
}

var apiKeyCodexModelsWithoutResponsesLite = map[string]struct{}{
	"gpt-5.6-sol":   {},
	"gpt-5.6-terra": {},
	"gpt-5.6-luna":  {},
}

func adjustAPIKeyCodexModelsManifest(body []byte) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	var models []json.RawMessage
	if err := json.Unmarshal(envelope["models"], &models); err != nil {
		return nil, err
	}
	changed := false
	for i, rawModel := range models {
		var model map[string]json.RawMessage
		if err := json.Unmarshal(rawModel, &model); err != nil {
			continue
		}
		var slug string
		if err := json.Unmarshal(model["slug"], &slug); err != nil {
			continue
		}
		if _, targeted := apiKeyCodexModelsWithoutResponsesLite[slug]; !targeted {
			continue
		}
		var lite bool
		if err := json.Unmarshal(model["use_responses_lite"], &lite); err != nil || !lite {
			continue
		}
		model["use_responses_lite"] = json.RawMessage("false")
		adjusted, err := json.Marshal(model)
		if err != nil {
			return nil, err
		}
		models[i] = adjusted
		changed = true
	}
	if !changed {
		return body, nil
	}
	adjustedModels, err := json.Marshal(models)
	if err != nil {
		return nil, err
	}
	envelope["models"] = adjustedModels
	return json.Marshal(envelope)
}

func convertOpenAIModelListToCodexManifest(body []byte) []byte {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil || envelope == nil {
		return body
	}
	if _, ok := envelope["models"]; ok {
		return body
	}
	var entries []struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(envelope["data"], &entries); err != nil {
		return body
	}
	models := make([]map[string]string, 0, len(entries))
	for _, entry := range entries {
		if id := strings.TrimSpace(entry.ID); id != "" {
			models = append(models, map[string]string{"slug": id})
		}
	}
	if len(models) == 0 {
		return body
	}
	converted, err := json.Marshal(map[string]any{"models": models})
	if err != nil {
		return body
	}
	return converted
}

var codexModelsDiscoveryVersionPattern = regexp.MustCompile(`^\d+\.\d+\.\d+(-[0-9A-Za-z.]+)?$`)

// ApplyCodexModelsDiscoveryIdentity replaces the client identity of a model
// discovery request from a non-official Codex client (for example an
// app-server control client with its own clientInfo name). Discovery is open
// to every valid key, but an unrecognized originator must never reach the
// upstream account. Other headers, including relay metadata, are kept.
func ApplyCodexModelsDiscoveryIdentity(headers http.Header, clientVersion string) {
	userAgent := codexCLIUserAgent
	if version := strings.TrimSpace(clientVersion); codexModelsDiscoveryVersionPattern.MatchString(version) {
		userAgent = "codex_cli_rs/" + version
	}
	headers.Set("User-Agent", userAgent)
	headers.Set("Originator", "codex_cli_rs")
}

// FilterCodexModelsManifest removes catalog entries whose slug is blocked.
// The original bytes are returned when nothing is removed; otherwise only the
// models array is rewritten and every other field is preserved.
func FilterCodexModelsManifest(body []byte, blocked func(string) bool) ([]byte, error) {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return nil, err
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(envelope["models"], &entries); err != nil || entries == nil {
		return nil, errors.New("top-level models field is not an array")
	}
	kept := make([]json.RawMessage, 0, len(entries))
	for _, entry := range entries {
		// Read the exact "slug" key; struct decoding would also accept "Slug".
		var model map[string]json.RawMessage
		if err := json.Unmarshal(entry, &model); err != nil || model == nil {
			return nil, errors.New("models entry is not an object")
		}
		if rawSlug, ok := model["slug"]; ok {
			var slug string
			if err := json.Unmarshal(rawSlug, &slug); err != nil {
				return nil, errors.New("models entry slug is not a string")
			}
			if blocked(slug) {
				continue
			}
		}
		kept = append(kept, entry)
	}
	if len(kept) == len(entries) {
		return body, nil
	}
	models, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	envelope["models"] = models
	return json.Marshal(envelope)
}

func validateCodexModelsManifestEnvelope(body []byte) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		return err
	}
	models, ok := envelope["models"]
	if !ok {
		return errors.New("missing top-level models array")
	}
	var entries []json.RawMessage
	if err := json.Unmarshal(models, &entries); err != nil {
		return errors.New("top-level models field is not an array")
	}
	return nil
}

func buildCodexModelsManifestCacheKey(request codexModelsManifestRequest) string {
	hasher := sha256.New()
	_, _ = fmt.Fprintf(hasher, "%d\n%s\n%s\n", request.accountID, request.proxyURL, request.url)
	names := make([]string, 0, len(request.headers))
	for name := range request.headers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		_, _ = fmt.Fprintf(hasher, "%s\n%s\n", strings.ToLower(name), strings.Join(request.headers.Values(name), "\x00"))
	}
	return fmt.Sprintf("%x", hasher.Sum(nil))
}

func codexModelsManifestForClient(manifest *CodexModelsManifest, ifNoneMatch string) *CodexModelsManifest {
	if manifest == nil {
		return nil
	}
	if codexModelsManifestETagMatches(ifNoneMatch, manifest.ETag) {
		return &CodexModelsManifest{ETag: manifest.ETag, NotModified: true, fetchedAt: manifest.fetchedAt}
	}
	return manifest
}

func codexModelsManifestETagMatches(ifNoneMatch, etag string) bool {
	etag = strings.TrimSpace(etag)
	if etag == "" {
		return false
	}
	normalize := func(value string) string {
		value = strings.TrimSpace(value)
		if len(value) >= 2 && strings.EqualFold(value[:2], "W/") {
			return strings.TrimSpace(value[2:])
		}
		return value
	}
	want := normalize(etag)
	for _, candidate := range strings.Split(ifNoneMatch, ",") {
		candidate = strings.TrimSpace(candidate)
		if candidate == "*" || normalize(candidate) == want {
			return true
		}
	}
	return false
}

func isOfficialOpenAIModelsBaseURL(raw string) bool {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(parsed.Hostname(), "."), "api.openai.com")
}

func buildCodexModelsManifestURL(endpoint string, appendModelsPath bool, clientVersion string) (*url.URL, error) {
	requestURL, err := url.Parse(endpoint)
	if err != nil {
		return nil, err
	}
	if requestURL.Fragment != "" {
		return nil, errors.New("URL fragments are not supported")
	}
	query := requestURL.Query()
	requestURL.RawQuery = ""
	if appendModelsPath {
		path := strings.TrimRight(requestURL.Path, "/")
		switch {
		case strings.HasSuffix(path, "/v1/models"), strings.HasSuffix(path, "/models"):
		case strings.HasSuffix(path, "/v1"):
			path += "/models"
		default:
			path += "/v1/models"
		}
		requestURL.Path = path
		requestURL.RawPath = ""
	}
	query.Set("client_version", clientVersion)
	requestURL.RawQuery = query.Encode()
	return requestURL, nil
}
