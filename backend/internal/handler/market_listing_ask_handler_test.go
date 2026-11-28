//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// The owner PUT carries ask_rate (strings only); the ask-change 429 sets
// Retry-After and metadata.next_ask_change_at.
func TestOwnerMarketHandlerAskRate(t *testing.T) {
	plan := "max"
	repo := &ownerMarketRepo{owner: 7, listing: &service.MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &plan,
		Status: service.MarketListingStatusUnlisted, Version: 1}}
	put := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		newOwnerMarketRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/hosted/owned-accounts/11/market", bytes.NewBufferString(body)))
		return w
	}
	w := put(`{"listed":true,"group_id":3,"ask_rate":"0.35"}`)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.True(t, repo.lastSet.AskSent)
	require.False(t, repo.lastSet.AskMalformed)
	require.Equal(t, "0.35", repo.lastSet.AskRate.String())
	w = put(`{"listed":true,"group_id":3,"ask_rate":0.35}`)
	require.Equal(t, http.StatusOK, w.Code, "the repository refuses it with the tier's range")
	require.True(t, repo.lastSet.AskMalformed, "a JSON number is not a price string")
	w = put(`{"listed":true,"group_id":3}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.False(t, repo.lastSet.AskSent || repo.lastSet.AskMalformed)
	w = put(`{"listed":false,"ask_rate":"bad"}`)
	require.Equal(t, http.StatusOK, w.Code)
	require.False(t, repo.lastSet.AskMalformed, "ignored when unlisting")

	next := time.Date(2026, 11, 29, 9, 30, 0, 0, time.UTC)
	repo.setErr = service.NewMarketAskChangeTooSoonError(next, 1200)
	w = put(`{"listed":true,"group_id":3,"ask_rate":"0.4"}`)
	require.Equal(t, http.StatusTooManyRequests, w.Code, w.Body.String())
	require.Equal(t, "1200", w.Header().Get("Retry-After"))
	var errBody struct {
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &errBody))
	require.Equal(t, "MARKET_ASK_CHANGE_TOO_SOON", errBody.Reason)
	require.Equal(t, "2026-11-29T09:30:00Z", errBody.Metadata["next_ask_change_at"])

	r := &service.MarketAskRange{Min: decimal.RequireFromString("0.3"), Max: decimal.RequireFromString("0.6"), Step: decimal.RequireFromString("0.05")}
	repo.setErr = service.NewMarketAskInvalidError(r)
	w = put(`{"listed":true,"group_id":3,"ask_rate":"0.31"}`)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Empty(t, w.Header().Get("Retry-After"))
	var invalid struct {
		Reason   string            `json:"reason"`
		Metadata map[string]string `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &invalid))
	require.Equal(t, "MARKET_ASK_INVALID", invalid.Reason)
	require.Equal(t, map[string]string{"min": "0.3", "max": "0.6", "step": "0.05"}, invalid.Metadata, "decimal strings")
}

// The owner GET of a listing in an ask tier: ask_rate as a string.
func TestOwnerMarketHandlerAskView(t *testing.T) {
	plan := "max"
	group := int64(3)
	ask := decimal.RequireFromString("0.4500")
	repo := &ownerMarketRepo{owner: 7, listing: &service.MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &plan, SelectedGroupID: &group,
		Status: service.MarketListingStatusListed, Version: 3, AskRate: &ask}}
	w := httptest.NewRecorder()
	newOwnerMarketRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/owned-accounts/11/market", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"ask_rate":"0.45"`)
	require.Contains(t, w.Body.String(), `"free_pricing_enabled":false`)
	require.Contains(t, w.Body.String(), `"next_ask_change_at":null`)
	require.Contains(t, w.Body.String(), `"pricing":"fixed"`, "tier options carry their pricing")
}

func (r *ownerMarketRepo) NextAskChangeAt(context.Context, int64, int) (*time.Time, error) {
	return nil, nil
}
