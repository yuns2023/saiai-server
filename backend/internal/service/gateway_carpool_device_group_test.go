//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claudebilling"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const cdgUA = "claude-cli/2.1.202 (external, cli)"

var (
	cdgDevice1 = strings.Repeat("1", 64)
	cdgDevice2 = strings.Repeat("2", 64)
	cdgDevice3 = strings.Repeat("3", 64)
)

type cdgRequest struct {
	device, session string
	os, arch        string
	envPlatform     string // "" = no env message
	envText         string // overrides the env message text
	extraMessages   []string
	envOSVersion    string
	group           *Group
	cch             string // "real" (default), "00000", "absent"
}

// cdgBuild returns a Claude Code shaped request: the environment section is a
// role "system" message (current releases).
func cdgBuild(t *testing.T, r cdgRequest) (*gin.Context, *ParsedRequest, []byte) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	ctx := SetClaudeCodeClient(req.Context(), true)
	if r.group != nil {
		ctx = context.WithValue(ctx, ctxkey.Group, r.group)
	}
	req = req.WithContext(ctx)
	setRealClaudeCodeRequestHeaders(req, cdgUA)
	if r.os != "" {
		req.Header.Set("X-Stainless-Os", r.os)
	}
	if r.arch != "" {
		req.Header.Set("X-Stainless-Arch", r.arch)
	}
	c.Request = req
	session := r.session
	if session == "" {
		session = "11111111-2222-4333-8444-555555555555"
	}
	userID := FormatMetadataUserID(r.device, "", session, "2.1.202")
	header := "x-anthropic-billing-header: cc_version=2.1.202.000; cc_entrypoint=cli; cch=00000;"
	if r.cch == "absent" {
		header = "x-anthropic-billing-header: cc_version=2.1.202.000; cc_entrypoint=cli;"
	}
	messages := `{"role":"user","content":[{"type":"text","text":"hello <b>"}]}`
	for _, extra := range r.extraMessages {
		messages += "," + extra
	}
	if r.envPlatform != "" || r.envText != "" {
		text := r.envText
		if text == "" {
			text = cdpFixtureEnvMessageText(r.envPlatform, r.envOSVersion)
		}
		messages += `,{"role":"system","content":[{"type":"text","text":` + cdgJSONString(t, text) + `,"cache_control":{"type":"ephemeral","ttl":"1h"}}]}`
	}
	body := []byte(`{"model":"claude-fable-5","stream":true,"metadata":{"user_id":` + strconvQuote(userID) + `},"max_tokens":64000,"system":[{"type":"text","text":"` + header + `"},{"type":"text","text":"Instructions.\n\n# Environment\n - The most recent Claude models are the Claude 5 family.\n"}],"messages":[` + messages + `]}`)
	if r.cch == "" || r.cch == "real" {
		body = expectedOAuthBillingBodyForTest(t, body, cdgUA)
	}
	parsed, err := ParseGatewayRequest(body, PlatformAnthropic)
	require.NoError(t, err)
	return c, parsed, body
}

func cdgJSONString(t *testing.T, v string) string {
	t.Helper()
	raw, err := json.Marshal(v)
	require.NoError(t, err)
	return string(raw)
}

func cdgAccount(id int64, grouped bool, limit int) *Account {
	extra := map[string]any{
		"claude_oauth_mode":                 ClaudeOAuthModeCarpool,
		"claude_oauth_carpool_device_limit": limit,
	}
	if grouped {
		extra[ClaudeOAuthCarpoolGroupDeviceIDsKey] = true
	}
	return &Account{ID: id, Name: "carpool-group", Platform: PlatformAnthropic, Type: AccountTypeSetupToken, Concurrency: 1,
		Credentials: map[string]any{"access_token": "setup-token"}, Extra: extra, Status: StatusActive, Schedulable: true}
}

func cdgUpstreamDevice(t *testing.T, body []byte) *ParsedUserID {
	t.Helper()
	parsed := ParseMetadataUserID(gjson.GetBytes(body, "metadata.user_id").String())
	require.NotNil(t, parsed)
	return parsed
}

func cdgPrepare(t *testing.T, svc *GatewayService, account *Account, r cdgRequest, countTokens bool) ([]byte, error) {
	t.Helper()
	c, parsed, body := cdgBuild(t, r)
	out, _, err := svc.prepareOAuthRequestIdentity(c.Request.Context(), c, account, parsed, body, countTokens)
	return out, err
}

func TestCarpoolDeviceGroup_GatewayGroupsByPlatform(t *testing.T) {
	cache := &identityCacheStub{}
	identity := NewIdentityService(cache, strings.Repeat("x", 32))
	svc := &GatewayService{identityService: identity}
	account := cdgAccount(501, true, 10)
	mac := func(device, session string) cdgRequest {
		return cdgRequest{device: device, session: session, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"}
	}

	out1, err := cdgPrepare(t, svc, account, mac(cdgDevice1, "11111111-2222-4333-8444-000000000001"), false)
	require.NoError(t, err)
	out2, err := cdgPrepare(t, svc, account, mac(cdgDevice2, "11111111-2222-4333-8444-000000000002"), false)
	require.NoError(t, err)
	group := identity.computeOAuthCarpoolGroupDeviceID(501, "macos|15|arm64")
	u1, u2 := cdgUpstreamDevice(t, out1), cdgUpstreamDevice(t, out2)
	require.Equal(t, group, u1.DeviceID)
	require.Equal(t, group, u2.DeviceID, "two real devices, one platform group")
	require.NotEqual(t, u1.SessionID, u2.SessionID, "session derivation unchanged")
	require.Equal(t, generateUUIDFromSeed("501::11111111-2222-4333-8444-000000000001"), u1.SessionID)

	// A sub-agent request without env section keeps the device's group.
	noEnv := mac(cdgDevice1, "")
	noEnv.envPlatform = ""
	out, err := cdgPrepare(t, svc, account, noEnv, false)
	require.NoError(t, err)
	require.Equal(t, group, cdgUpstreamDevice(t, out).DeviceID)

	// Full count_tokens through the carpool branch: same derivation.
	out, err = cdgPrepare(t, svc, account, mac(cdgDevice2, ""), true)
	require.NoError(t, err)
	require.Equal(t, group, cdgUpstreamDevice(t, out).DeviceID)

	// Another platform, another group; another account, another id.
	win := cdgRequest{device: cdgDevice3, os: "Windows", arch: "x64", envPlatform: "win32", envOSVersion: "Windows 11 Pro 10.0.26200"}
	out, err = cdgPrepare(t, svc, account, win, false)
	require.NoError(t, err)
	require.Equal(t, identity.computeOAuthCarpoolGroupDeviceID(501, "windows|11|x64"), cdgUpstreamDevice(t, out).DeviceID)
	out, err = cdgPrepare(t, svc, cdgAccount(502, true, 10), mac(cdgDevice1, ""), false)
	require.NoError(t, err)
	require.Equal(t, identity.computeOAuthCarpoolGroupDeviceID(502, "macos|15|arm64"), cdgUpstreamDevice(t, out).DeviceID)
	require.NotEqual(t, group, cdgUpstreamDevice(t, out).DeviceID)
}

func TestCarpoolDeviceGroup_SwitchOffIsByteIdentical(t *testing.T) {
	for _, r := range []cdgRequest{
		{device: cdgDevice1, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"},
		{device: cdgDevice2},
	} {
		cache := &identityCacheStub{}
		identity := NewIdentityService(cache, strings.Repeat("x", 32))
		svc := &GatewayService{identityService: identity}
		account := cdgAccount(601, false, 10)
		c, parsed, body := cdgBuild(t, r)
		out, _, err := svc.prepareOAuthRequestIdentity(c.Request.Context(), c, account, parsed, append([]byte(nil), body...), false)
		require.NoError(t, err)
		// Today's behavior: the per-device rewrite only.
		want, err := identity.RewriteCarpoolUserID(body, account, cdgUA, oauthUserIDRewriteOptions{})
		require.NoError(t, err)
		require.Equal(t, want, out)
		require.Equal(t, identity.computeOAuthCarpoolDeviceID(601, r.device), cdgUpstreamDevice(t, out).DeviceID)
		// No platform state is written while the switch is off.
		for _, record := range cache.carpoolDevices {
			require.Empty(t, record.PlatformSource)
		}
		require.Equal(t, 0, cache.platformScans)
	}
}

func TestCarpoolDeviceGroup_UnknownPlatformFallsBackPerDevice(t *testing.T) {
	var warned []int64
	saved := carpoolGroupFallback
	carpoolGroupFallback = &carpoolGroupFallbackWarner{now: saved.now, warn: func(count, _ int64) { warned = append(warned, count) }}
	t.Cleanup(func() { carpoolGroupFallback = saved })

	cache := &identityCacheStub{}
	identity := NewIdentityService(cache, strings.Repeat("x", 32))
	svc := &GatewayService{identityService: identity}
	account := cdgAccount(701, true, 10)

	// No X-Stainless headers (body has a Darwin section): per-device id,
	// no state written (case 5 shape: missing OS header).
	for _, r := range []cdgRequest{
		{device: cdgDevice1, envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"},
		{device: cdgDevice1, arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"},
		{device: cdgDevice1, os: "MacOS", arch: "ia32"},
	} {
		out, err := cdgPrepare(t, svc, account, r, false)
		require.NoError(t, err)
		require.Equal(t, identity.computeOAuthCarpoolDeviceID(701, cdgDevice1), cdgUpstreamDevice(t, out).DeviceID)
	}
	for _, record := range cache.carpoolDevices {
		require.Empty(t, record.PlatformSource)
		require.Empty(t, record.PlatformFamily)
	}
	require.Equal(t, []int64{1}, warned, "one WARN per interval, counting")

	// Header/body conflict on a decided device: state kept, group kept.
	_, err := cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice2, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"}, false)
	require.NoError(t, err)
	out, err := cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice2, os: "Windows", arch: "x64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"}, false)
	require.NoError(t, err)
	require.Equal(t, identity.computeOAuthCarpoolGroupDeviceID(701, "macos|15|arm64"), cdgUpstreamDevice(t, out).DeviceID)
}

func TestCarpoolDeviceGroup_FailoverRecomputesForNextAccount(t *testing.T) {
	cache := &identityCacheStub{}
	identity := NewIdentityService(cache, strings.Repeat("x", 32))
	svc := &GatewayService{identityService: identity}
	full := cdgAccount(801, true, 1)
	// Account A already holds another device (the stub's limit is global).
	_, err := identity.EnsureCarpoolDeviceAllowed(context.Background(), full, FormatMetadataUserID(cdgDevice3, "", "s", "2.1.202"), nil)
	require.NoError(t, err)
	scansBefore := cache.platformScans

	r := cdgRequest{device: cdgDevice1, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"}
	c, parsed, body := cdgBuild(t, r)
	original := append([]byte(nil), body...)
	_, _, err = svc.prepareOAuthRequestIdentity(c.Request.Context(), c, full, parsed, body, false)
	require.Error(t, err)
	var failover *UpstreamFailoverError
	require.True(t, errors.As(err, &failover), "devices full fails over")
	require.Equal(t, scansBefore, cache.platformScans, "a full reject never scans")
	require.Equal(t, original, body)

	// Failover to account B (fresh stub so its limit applies) from the
	// original body: B's own derivation.
	cacheB := &identityCacheStub{}
	identityB := NewIdentityService(cacheB, strings.Repeat("x", 32))
	svcB := &GatewayService{identityService: identityB}
	accountB := cdgAccount(802, true, 5)
	out, _, err := svcB.prepareOAuthRequestIdentity(c.Request.Context(), c, accountB, parsed, append([]byte(nil), original...), false)
	require.NoError(t, err)
	require.Equal(t, identityB.computeOAuthCarpoolGroupDeviceID(802, "macos|15|arm64"), cdgUpstreamDevice(t, out).DeviceID)
}

func TestCarpoolDeviceGroup_ForwardFinalBytes(t *testing.T) {
	for _, shape := range []string{"real", "00000", "absent"} {
		t.Run(shape, func(t *testing.T) {
			group := hydratedAnthropicGroup(true)
			if shape != "real" {
				// Non-real CCH shapes are accepted only with the group gate off.
				group.ClaudeOAuthRequestGateDisabled = true
			}
			c, parsed, _ := cdgBuild(t, cdgRequest{device: cdgDevice1, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0", group: group, cch: shape})
			inbound := append([]byte(nil), parsed.Body...)
			upstream := &queuedClaudeCodeUpstream{responses: []func() *http.Response{okClaudeStreamResponse}}
			svc := claudeCodeCacheSafeRetryService(upstream)
			account := cdgAccount(901, true, 5)

			_, err := svc.Forward(c.Request.Context(), c, account, parsed)
			require.NoError(t, err)
			require.Len(t, upstream.bodies, 1)
			sent := upstream.bodies[0]

			require.Equal(t, svc.identityService.computeOAuthCarpoolGroupDeviceID(901, "macos|15|arm64"), cdgUpstreamDevice(t, sent).DeviceID)
			envText := gjson.GetBytes(sent, "messages.1.content.0.text").String()
			require.True(t, strings.HasPrefix(envText, "# Runtime Context\n"), envText)
			require.Contains(t, envText, "Runtime platform is darwin")
			require.JSONEq(t, `{"type":"ephemeral","ttl":"1h"}`, gjson.GetBytes(sent, "messages.1.content.0.cache_control").Raw)
			require.Equal(t, gjson.GetBytes(inbound, "messages.0").Raw, gjson.GetBytes(sent, "messages.0").Raw)

			switch shape {
			case "real":
				require.Regexp(t, `cch=[0-9a-f]{5};`, string(sent))
				require.NotContains(t, string(sent), "cch=00000")
				// The CCH matches the final bytes (recomputing is a no-op).
				version, _ := claudebilling.ExtractCCVersionFromBody(sent)
				seed, mode := claudebilling.CCHProfileForCCVersion(version)
				require.Equal(t, sent, rewriteClaudeBillingHeaderPreservingCCVersionWithMode(sent, seed, mode))
				require.NotEqual(t, claudeBillingCCHPattern.Find(inbound), claudeBillingCCHPattern.Find(sent))
			case "00000":
				require.Contains(t, string(sent), "cch=00000;")
			case "absent":
				require.NotContains(t, string(sent), "cch=")
			}
		})
	}
}

func TestCarpoolDeviceGroup_MarketBuyerAndOwnerPaths(t *testing.T) {
	for _, grouped := range []bool{true, false} {
		// Buyer path.
		env, upstream, acc := marketForwardEnv(t)
		dev, ok := env.svc.identityService.cache.(*marketDeviceStub)
		require.True(t, ok)
		if grouped {
			acc.Extra[ClaudeOAuthCarpoolGroupDeviceIDsKey] = true
		}
		c, _, parsed := claudeCodeCacheSafeRetryContext(t)
		c.Request.Header.Set("X-Stainless-Os", "MacOS")
		c.Request.Header.Set("X-Stainless-Arch", "arm64")
		ctx, _ := buyerForwardCtx(t, c.Request.Context())
		_, err := env.svc.Forward(ctx, c, acc, parsed)
		require.NoError(t, err)
		require.Equal(t, []string{MarketDeviceClassBuyer}, dev.classes)
		require.Len(t, dev.platforms, 1)
		sent := cdgUpstreamDevice(t, upstream.bodies[0]).DeviceID
		if grouped {
			require.Equal(t, &CarpoolPlatformInput{Family: "macos", Arch: "arm64"}, dev.platforms[0])
			require.Equal(t, env.svc.identityService.computeOAuthCarpoolGroupDeviceID(1, "macos||arm64"), sent)
		} else {
			require.Nil(t, dev.platforms[0])
			require.Equal(t, env.svc.identityService.computeOAuthCarpoolDeviceID(1, strings.Repeat("a", 64)), sent)
		}

		// Owner path.
		env, upstream, acc, dev = ownerForwardEnv(t, true)
		if grouped {
			acc.Extra[ClaudeOAuthCarpoolGroupDeviceIDsKey] = true
		}
		c, _, parsed = claudeCodeCacheSafeRetryContext(t)
		c.Request.Header.Set("X-Stainless-Os", "Linux")
		c.Request.Header.Set("X-Stainless-Arch", "x64")
		ctx, _ = ownerForwardCtx(c.Request.Context(), ownerKey(mktOwner, mktHosted))
		_, err = env.svc.Forward(ctx, c, acc, parsed)
		require.NoError(t, err)
		require.Equal(t, []string{MarketDeviceClassOwner}, dev.classes)
		sent = cdgUpstreamDevice(t, upstream.bodies[0]).DeviceID
		if grouped {
			require.Equal(t, env.svc.identityService.computeOAuthCarpoolGroupDeviceID(1, "linux||x64"), sent)
		} else {
			require.Equal(t, env.svc.identityService.computeOAuthCarpoolDeviceID(1, strings.Repeat("a", 64)), sent)
		}
	}
}

func TestCarpoolDeviceGroup_RequestParseCachedPerRequest(t *testing.T) {
	c, parsed, _ := cdgBuild(t, cdgRequest{device: cdgDevice1, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"})
	first := requestClaudeDevicePlatform(c, c.Request.Header, parsed)
	require.Equal(t, "15", first.Sample.Major)
	// A second call (observation, next account attempt) reuses the parse.
	c.Request.Header.Set("X-Stainless-Os", "Windows")
	require.Equal(t, first, requestClaudeDevicePlatform(c, c.Request.Header, parsed))
}

func cdgPlatformState(r *CarpoolDeviceRecord) [5]any {
	return [5]any{r.PlatformFamily, r.PlatformArch, r.PlatformMajor, r.PlatformSource, r.PlatformSelfAt}
}

func TestCarpoolDeviceGroup_UnusableBodyLeavesStateUntouched(t *testing.T) {
	conflicting := "# Environment\n - Platform: win32\n - Platform: darwin\n - OS Version: Windows 11 Pro 10.0.26200\n"
	cache := &identityCacheStub{}
	identity := NewIdentityService(cache, strings.Repeat("x", 32))
	svc := &GatewayService{identityService: identity}
	account := cdgAccount(1001, true, 10)
	stored := func(device string) *CarpoolDeviceRecord {
		return cache.carpoolDevices[carpoolDeviceCacheKey(1001, device)]
	}

	// (a) Decided self record + other valid headers + conflicting section:
	// the whole platform state is unchanged, the group is kept.
	_, err := cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice1, os: "MacOS", arch: "arm64", envPlatform: "darwin", envOSVersion: "Darwin 24.3.0"}, false)
	require.NoError(t, err)
	before := cdgPlatformState(stored(cdgDevice1))
	require.Equal(t, CarpoolPlatformSourceSelf, before[3])
	scans := cache.platformScans
	out, err := cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice1, os: "Windows", arch: "x64", envText: conflicting}, false)
	require.NoError(t, err)
	require.Equal(t, before, cdgPlatformState(stored(cdgDevice1)))
	require.Equal(t, scans, cache.platformScans)
	require.Equal(t, identity.computeOAuthCarpoolGroupDeviceID(1001, "macos|15|arm64"), cdgUpstreamDevice(t, out).DeviceID)

	// (b) Undecided device + conflicting section: still undecided (no
	// source=none written, first decision not consumed).
	_, err = cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice2, os: "Windows", arch: "x64", envText: conflicting}, false)
	require.NoError(t, err)
	require.Equal(t, [5]any{"", "", "", "", int64(0)}, cdgPlatformState(stored(cdgDevice2)))
	// The next usable request still makes the first decision.
	_, err = cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice2, os: "Windows", arch: "x64", envPlatform: "win32", envOSVersion: "Windows 11 Pro 10.0.26200"}, false)
	require.NoError(t, err)
	require.Equal(t, CarpoolPlatformSourceSelf, stored(cdgDevice2).PlatformSource)

	// (c) Scan overflow without a section: no write.
	filler := make([]string, 0, claudeDevicePlatformMaxMessageSlots+1)
	for i := 0; i < claudeDevicePlatformMaxMessageSlots+1; i++ {
		filler = append(filler, `{"role":"assistant","content":"x"}`)
	}
	_, err = cdgPrepare(t, svc, account, cdgRequest{device: cdgDevice3, os: "MacOS", arch: "arm64", extraMessages: filler}, false)
	require.NoError(t, err)
	require.Equal(t, [5]any{"", "", "", "", int64(0)}, cdgPlatformState(stored(cdgDevice3)))
}
