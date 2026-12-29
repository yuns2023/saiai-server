package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCodexModelsSingleflightIsolatesDuplicateInstallationMetadata(t *testing.T) {
	acct := codexModelsFallbackAccount(31)
	acct.Extra = map[string]any{
		service.OpenAICodexInstallationIDModeKey: service.OpenAICodexInstallationIDModePlatform,
	}
	env := newCodexModelsGroupCacheEnv(t, nil, acct)
	groupID := int64(7)
	key := service.CodexModelsManifestFallbackKey{
		GroupID:    groupID,
		RawQuery:   "client_version=0.180.0",
		Official:   true,
		Version:    "0.180.0",
		Originator: "codex_cli_rs",
	}

	rawID := "11111111-1111-4111-8111-111111111111"
	dupHeaders := http.Header{
		"User-Agent":            []string{"codex_cli_rs/0.180.0 (Mac OS 26.2.0; arm64)"},
		"originator":            []string{"codex_cli_rs"},
		"x-codex-turn-metadata": []string{`{"installation_id":"` + rawID + `","installation_id":"22222222-2222-4222-8222-222222222222"}`},
	}
	okHeaders := http.Header{
		"User-Agent":              []string{"codex_cli_rs/0.180.0 (Mac OS 26.2.0; arm64)"},
		"originator":              []string{"codex_cli_rs"},
		"x-codex-installation-id": []string{rawID},
		"x-codex-turn-metadata":   []string{`{"installation_id":"` + rawID + `"}`},
	}

	makeFetch := func(h http.Header) codexModelsManifestFetch {
		return codexModelsManifestFetch{
			key:           key,
			groupID:       &groupID,
			rawQuery:      "client_version=0.180.0",
			headers:       h.Clone(),
			sharedHeaders: h.Clone(),
			maxSwitches:   1,
			userAgent:     h.Get("User-Agent"),
			originator:    h.Get("originator"),
			version:       "0.180.0",
			clientVersion: "0.180.0",
		}
	}

	leaderFetch := makeFetch(dupHeaders)
	followerFetch := makeFetch(okHeaders)

	// Block the leader's singleflight entry briefly so the follower joins the exact same flight.
	leaderStarted := make(chan struct{})
	releaseLeader := make(chan struct{})
	var leaderRes, followerRes codexModelsManifestFetchResult
	var leaderOwn, leaderOK, followerOwn, followerOK bool
	var wg sync.WaitGroup
	wg.Add(2)

	go func() {
		defer wg.Done()
		ch := env.h.codexModelsManifestFlight.DoChan(leaderFetch.flightKey(), func() (any, error) {
			close(leaderStarted)
			<-releaseLeader
			return env.h.runCodexModelsManifestFlight(context.Background(), leaderFetch, "miss"), nil
		})
		r := <-ch
		leaderRes, _ = r.Val.(codexModelsManifestFetchResult)
		leaderOwn, leaderOK = true, !leaderRes.canceled
	}()

	<-leaderStarted
	go func() {
		defer wg.Done()
		followerRes, followerOwn, followerOK = env.h.awaitCodexModelsManifestFlight(context.Background(), followerFetch)
	}()

	// Give follower a moment to coalesce onto the leader's in-flight key.
	time.Sleep(25 * time.Millisecond)
	close(releaseLeader)
	wg.Wait()

	require.True(t, leaderOwn)
	require.True(t, leaderOK)
	require.ErrorIs(t, leaderRes.err, service.ErrDuplicateCodexInstallationMetadata)

	// Verify handler maps leader's error to HTTP 400.
	recLeader := httptest.NewRecorder()
	cLeader, _ := gin.CreateTestContext(recLeader)
	env.h.writeCodexModelsManifestResult(cLeader, key, &service.Group{ID: groupID}, false, leaderRes, leaderOwn)
	require.Equal(t, http.StatusBadRequest, recLeader.Code)

	// Follower must NOT inherit leader's 400; it fetches independently and gets 200.
	require.True(t, followerOwn)
	require.True(t, followerOK)
	require.NoError(t, followerRes.err)
	require.NotNil(t, followerRes.manifest)

	recFollower := httptest.NewRecorder()
	cFollower, _ := gin.CreateTestContext(recFollower)
	cFollower.Request = httptest.NewRequest(http.MethodGet, "/v1/models?client_version=0.180.0", nil)
	env.h.writeCodexModelsManifestResult(cFollower, key, &service.Group{ID: groupID}, false, followerRes, followerOwn)
	require.Equal(t, http.StatusOK, recFollower.Code)
}
