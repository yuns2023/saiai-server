//go:build unit

package server_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/ent/apikey"
	"github.com/Wei-Shaw/sub2api/ent/proxy"
	_ "github.com/Wei-Shaw/sub2api/ent/runtime"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var jsonHeaders = map[string]string{"Content-Type": "application/json"}

// fixtureKey builds an obviously fake key from parts (no key-looking literal
// for secret scanners); at least 16 characters like real custom keys.
func fixtureKey(tag string) string { return "sk" + "_" + "fixture" + "_" + tag + "_" + "key" }

type keyEnvelope struct {
	Code     int               `json:"code"`
	Reason   string            `json:"reason"`
	Metadata map[string]string `json:"metadata"`
	Data     json.RawMessage   `json:"data"`
}

func decodeKeyEnvelope(t *testing.T, body string) keyEnvelope {
	t.Helper()
	var env keyEnvelope
	require.NoError(t, json.Unmarshal([]byte(body), &env), body)
	return env
}

// expiredOf reads data.expired (or data.items[i].expired) and fails when the
// key is absent, so a handler that drops the field cannot pass as "false".
func expiredOf(t *testing.T, raw json.RawMessage) bool {
	t.Helper()
	var m map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &m))
	v, ok := m["expired"]
	require.True(t, ok, "expired is serialized: %s", raw)
	var b bool
	require.NoError(t, json.Unmarshal(v, &b))
	return b
}

func TestAPIContract_KeyExpiredField(t *testing.T) {
	deps := newContractDeps(t)
	past := time.Now().Add(-time.Hour).UTC()
	future := time.Now().Add(24 * time.Hour).UTC()
	deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 100, UserID: 1, Key: fixtureKey("expired"), Name: "old", Status: service.StatusActive, ExpiresAt: &past, CreatedAt: deps.now, UpdatedAt: deps.now})
	deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 101, UserID: 1, Key: fixtureKey("future"), Name: "new", Status: service.StatusActive, ExpiresAt: &future, CreatedAt: deps.now, UpdatedAt: deps.now})
	deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 102, UserID: 1, Key: fixtureKey("never"), Name: "never", Status: service.StatusActive, CreatedAt: deps.now, UpdatedAt: deps.now})

	// List
	status, body := doRequest(t, deps.router, http.MethodGet, "/api/v1/keys?page=1&page_size=10", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	var page struct {
		Items []json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal(decodeKeyEnvelope(t, body).Data, &page))
	got := map[string]bool{}
	for _, item := range page.Items {
		var k struct {
			Name   string `json:"name"`
			Status string `json:"status"`
		}
		require.NoError(t, json.Unmarshal(item, &k))
		require.Equal(t, service.StatusActive, k.Status, "status keeps its stored meaning")
		got[k.Name] = expiredOf(t, item)
	}
	require.Equal(t, map[string]bool{"old": true, "new": false, "never": false}, got)

	// Detail
	status, body = doRequest(t, deps.router, http.MethodGet, "/api/v1/keys/100", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	require.True(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))
	status, body = doRequest(t, deps.router, http.MethodGet, "/api/v1/keys/102", "", nil)
	require.Equal(t, http.StatusOK, status, body)
	require.False(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))

	// Update: rename keeps it expired; moving expires_at into the past expires it.
	status, body = doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/100", `{"name":"renamed"}`, jsonHeaders)
	require.Equal(t, http.StatusOK, status, body)
	require.True(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))
	status, body = doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/101",
		`{"expires_at":"`+past.Format(time.RFC3339)+`"}`, jsonHeaders)
	require.Equal(t, http.StatusOK, status, body)
	require.True(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))
	// Clearing expires_at = never expires.
	status, body = doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/100", `{"expires_at":""}`, jsonHeaders)
	require.Equal(t, http.StatusOK, status, body)
	require.False(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))

	// Create
	status, body = doRequest(t, deps.router, http.MethodPost, "/api/v1/keys", `{"name":"fresh","expires_in_days":3}`, jsonHeaders)
	require.Equal(t, http.StatusOK, status, body)
	require.False(t, expiredOf(t, decodeKeyEnvelope(t, body).Data))
}

func TestAPIContract_KeyNameLength(t *testing.T) {
	cjk := func(n int) string { return strings.Repeat("中", n) }
	requireTooLong := func(t *testing.T, status int, body string) {
		t.Helper()
		require.Equal(t, http.StatusBadRequest, status, body)
		env := decodeKeyEnvelope(t, body)
		require.Equal(t, "API_KEY_NAME_TOO_LONG", env.Reason)
		require.Equal(t, strconv.Itoa(service.MaxAPIKeyNameRunes), env.Metadata["max"])
	}

	t.Run("create", func(t *testing.T) {
		deps := newContractDeps(t)
		// 34 CJK characters (102 bytes) and exactly 100 (300 bytes) are fine.
		for _, n := range []int{34, 100} {
			status, body := doRequest(t, deps.router, http.MethodPost, "/api/v1/keys", `{"name":"`+cjk(n)+`"}`, jsonHeaders)
			require.Equal(t, http.StatusOK, status, body)
		}
		status, body := doRequest(t, deps.router, http.MethodPost, "/api/v1/keys", `{"name":"`+cjk(101)+`"}`, jsonHeaders)
		requireTooLong(t, status, body)
		status, body = doRequest(t, deps.router, http.MethodPost, "/api/v1/keys", `{"name":"`+strings.Repeat("a", 101)+`"}`, jsonHeaders)
		requireTooLong(t, status, body)
	})

	t.Run("update", func(t *testing.T) {
		deps := newContractDeps(t)
		deps.apiKeyRepo.MustSeed(&service.APIKey{ID: 100, UserID: 1, Key: fixtureKey("custom"), Name: "k", Status: service.StatusActive, CreatedAt: deps.now, UpdatedAt: deps.now})
		for _, n := range []int{40, 100} {
			status, body := doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/100", `{"name":"`+cjk(n)+`"}`, jsonHeaders)
			require.Equal(t, http.StatusOK, status, body)
		}
		status, body := doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/100", `{"name":"`+cjk(101)+`"}`, jsonHeaders)
		requireTooLong(t, status, body)
		// No name sent = no name check.
		status, body = doRequest(t, deps.router, http.MethodPut, "/api/v1/keys/100", `{"max_concurrency":3}`, jsonHeaders)
		require.Equal(t, http.StatusOK, status, body)
	})
}

func TestAPIContract_KeyMaxConcurrencyMetadata(t *testing.T) {
	deps := newContractDeps(t)
	status, body := doRequest(t, deps.router, http.MethodPost, "/api/v1/keys", `{"name":"k","max_concurrency":100000}`, jsonHeaders)
	require.Equal(t, http.StatusBadRequest, status, body)
	env := decodeKeyEnvelope(t, body)
	require.Equal(t, "API_KEY_MAX_CONCURRENCY_INVALID", env.Reason)
	require.Equal(t, strconv.Itoa(service.MaxAPIKeyMaxConcurrency), env.Metadata["max"])
}

// The generated ent validators count characters for the VARCHAR(100) columns
// a user or owner can fill: key name, username, proxy username/password.
// Proxy credentials also keep the 255-byte limit of hosted self-onboarding.
func TestEntValidators_CountRunes(t *testing.T) {
	ok, tooLong := strings.Repeat("中", 100), strings.Repeat("中", 101)
	for name, fn := range map[string]func(string) error{
		"api_keys.name":  apikey.NameValidator,
		"users.username": user.UsernameValidator,
	} {
		require.NoError(t, fn(ok), name)
		require.Error(t, fn(tooLong), name)
	}
	for name, fn := range map[string]func(string) error{
		"proxies.username": proxy.UsernameValidator,
		"proxies.password": proxy.PasswordValidator,
	} {
		require.NoError(t, fn(strings.Repeat("a", 100)), name)
		require.NoError(t, fn(strings.Repeat("中", 85)), name) // 255 bytes, 85 characters
		require.Error(t, fn(strings.Repeat("a", 101)), name)  // 101 characters
		require.Error(t, fn(strings.Repeat("中", 86)), name)   // 258 bytes
	}
}
