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

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// ---- GET /hosted/owned-accounts: labels and owner_earning ----

type ownedAccountsRepo struct {
	service.HostedOwnerRepository
	owners []int64
}

func (r *ownedAccountsRepo) ListCurrentOwnedAccounts(_ context.Context, owner int64, _ int) ([]service.HostedOwnerCurrentAccount, error) {
	r.owners = append(r.owners, owner)
	name, email, status := "Work Max", "up@example.invalid", service.MarketListingStatusListed
	kind, plan := service.HostedPlanKindTeamStandard, "pro"
	return []service.HostedOwnerCurrentAccount{{AccountID: 5, ApplicationName: &name, UpstreamEmail: &email, MarketStatus: &status, ClaudePlanKind: &kind, MarketPlan: &plan},
		{AccountID: 6}}, nil
}

func (r *ownedAccountsRepo) ListEverOwnedAccounts(context.Context, int64, int) ([]service.HostedOwnerHistoricalAccount, error) {
	return []service.HostedOwnerHistoricalAccount{{AccountID: 3}, {AccountID: 5}, {AccountID: 6}}, nil
}

func (r *ownedAccountsRepo) SummarizeOwnedUsage(context.Context, int64, []int64, time.Time, time.Time, time.Time) (map[int64]service.HostedOwnerUsageTotals, map[int64]service.HostedOwnerUsageTotals, error) {
	return map[int64]service.HostedOwnerUsageTotals{}, map[int64]service.HostedOwnerUsageTotals{5: {OthersRequests: 3, OthersStandardCost: 1.5}}, nil
}

func (r *ownedAccountsRepo) SummarizeOwnedEarnings(context.Context, int64, time.Time, time.Time, time.Time) (map[int64]service.HostedOwnerEarningTotals, error) {
	return map[int64]service.HostedOwnerEarningTotals{
		5: {Last24h: decimal.RequireFromString("0.0320000000"), Last7d: decimal.RequireFromString("1.2800000000")},
		3: {Last7d: decimal.RequireFromString("-0.5000000000")},
	}, nil
}

type ownedAccountsAccounts struct{ service.AccountRepository }

func (ownedAccountsAccounts) GetByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		out = append(out, &service.Account{ID: id, Name: "seller@example.invalid internal", Notes: ptrString("admin note"),
			Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken, Status: service.StatusActive, Schedulable: true,
			Extra: map[string]any{"email_address": "extra-leak@example.invalid"}})
	}
	return out, nil
}

func ptrString(v string) *string { return &v }

func withSubject(r *gin.Engine, userID int64) {
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		c.Next()
	})
}

func responseData(t *testing.T, w *httptest.ResponseRecorder) json.RawMessage {
	t.Helper()
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	var body struct {
		Data json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	return body.Data
}

func TestOwnedAccountsHandlerLabelsAndEarningsJSON(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &ownedAccountsRepo{}
	h := NewHostedOwnerHandler(service.NewHostedOwnerService(repo, ownedAccountsAccounts{}))
	r := gin.New()
	withSubject(r, 7)
	r.GET("/hosted/owned-accounts", h.ListOwnedAccounts)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/owned-accounts?owner_user_id=8", nil))
	data := responseData(t, w)
	require.Equal(t, []int64{7}, repo.owners, "always the signed-in user")
	require.Equal(t, []string{"items"}, jsonKeys(t, data))
	var list struct {
		Items []json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal(data, &list))
	require.Len(t, list.Items, 3)
	itemKeys := []string{"account_id", "application_name", "claude_plan_kind", "current", "display_name", "hosted_plan_kind", "last_24h", "last_7d", "market_plan", "market_status",
		"owner_paused", "platform", "stale", "status", "type", "updated_at", "upstream_email", "windows", "withdraw_requested"}
	totalsKeys := []string{"others_requests", "others_standard_cost", "owner_earning", "self_requests", "self_service_fee", "self_standard_cost"}
	for _, item := range list.Items {
		require.Equal(t, itemKeys, jsonKeys(t, item))
		var totals struct {
			Day  json.RawMessage `json:"last_24h"`
			Week json.RawMessage `json:"last_7d"`
		}
		require.NoError(t, json.Unmarshal(item, &totals))
		require.Equal(t, totalsKeys, jsonKeys(t, totals.Day))
		require.Equal(t, totalsKeys, jsonKeys(t, totals.Week))
	}

	type card struct {
		AccountID       int64   `json:"account_id"`
		Current         bool    `json:"current"`
		ApplicationName *string `json:"application_name"`
		UpstreamEmail   *string `json:"upstream_email"`
		MarketStatus    *string `json:"market_status"`
		ClaudePlanKind  *string `json:"claude_plan_kind"`
		MarketPlan      *string `json:"market_plan"`
		Last24h         struct {
			OwnerEarning json.RawMessage `json:"owner_earning"`
		} `json:"last_24h"`
		Last7d struct {
			OwnerEarning json.RawMessage `json:"owner_earning"`
		} `json:"last_7d"`
	}
	cards := make([]card, len(list.Items))
	for i, item := range list.Items {
		require.NoError(t, json.Unmarshal(item, &cards[i]))
	}
	// Current with labels; money as JSON strings.
	require.Equal(t, int64(5), cards[0].AccountID)
	require.True(t, cards[0].Current)
	require.Equal(t, "Work Max", *cards[0].ApplicationName)
	require.Equal(t, "up@example.invalid", *cards[0].UpstreamEmail)
	require.Equal(t, "listed", *cards[0].MarketStatus)
	require.Equal(t, "team_standard", *cards[0].ClaudePlanKind)
	require.Equal(t, "pro", *cards[0].MarketPlan)
	require.JSONEq(t, `"0.032"`, string(cards[0].Last24h.OwnerEarning))
	require.JSONEq(t, `"1.28"`, string(cards[0].Last7d.OwnerEarning))
	// Current without labels: explicit nulls, earning "0".
	require.Equal(t, int64(6), cards[1].AccountID)
	require.True(t, cards[1].Current)
	require.Nil(t, cards[1].ApplicationName)
	require.Nil(t, cards[1].UpstreamEmail)
	require.Nil(t, cards[1].MarketStatus)
	require.JSONEq(t, `"0"`, string(cards[1].Last7d.OwnerEarning))
	// Past account: labels null, earnings still shown (may be negative).
	require.Equal(t, int64(3), cards[2].AccountID)
	require.False(t, cards[2].Current)
	require.Contains(t, string(list.Items[2]), `"application_name":null`)
	require.Contains(t, string(list.Items[2]), `"upstream_email":null`)
	require.Contains(t, string(list.Items[2]), `"market_status":null`)
	require.JSONEq(t, `"-0.5"`, string(cards[2].Last7d.OwnerEarning))
	require.JSONEq(t, `"0"`, string(cards[2].Last24h.OwnerEarning))

	body := w.Body.String()
	for _, leak := range []string{"seller@example.invalid", "admin note", "extra-leak@example.invalid", `"name":`, `"notes"`, `"extra"`,
		`"credentials"`, `"owner_user_id"`, `"settlement_event_id"`, `"reverses_entry_id"`, `"platform_cut_rate"`, `"group_ids"`, `"proxy`} {
		require.NotContains(t, body, leak)
	}
}

// ---- GET/PUT /hosted/owned-accounts/:id/market: share rate and ask rank ----

func TestOwnerMarketHandlerShareRateAndAskRank(t *testing.T) {
	plan := "max"
	group := int64(3)
	ask := decimal.RequireFromString("0.0500")
	repo := &ownerMarketRepo{owner: 7, listing: &service.MarketListing{AccountID: 11, OwnerUserID: 7, Plan: &plan, SelectedGroupID: &group,
		Status: service.MarketListingStatusListed, Version: 3, AskRate: &ask}, askRank: &service.MarketAskRank{Rank: 2, Total: 5, Version: 3}}
	get := func() json.RawMessage {
		w := httptest.NewRecorder()
		newOwnerMarketRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/owned-accounts/11/market", nil))
		return responseData(t, w)
	}
	type rankView struct {
		OwnerShareRate json.RawMessage `json:"owner_share_rate"`
		AskRank        json.RawMessage `json:"ask_rank"`
		AskRankTotal   json.RawMessage `json:"ask_rank_total"`
	}
	decode := func(data json.RawMessage) rankView {
		var v rankView
		require.NoError(t, json.Unmarshal(data, &v))
		return v
	}

	v := decode(get())
	require.JSONEq(t, `"0.8000"`, string(v.OwnerShareRate), "decimal string, 4 places")
	require.JSONEq(t, `2`, string(v.AskRank), "a JSON number")
	require.JSONEq(t, `5`, string(v.AskRankTotal))

	// A rank computed for another listing version is not shown.
	repo.askRank = &service.MarketAskRank{Rank: 1, Total: 5, Version: 4}
	v = decode(get())
	require.Equal(t, "null", string(v.AskRank))
	require.Equal(t, "null", string(v.AskRankTotal))

	// Not a candidate: both null, keys still present.
	repo.askRank = nil
	data := get()
	require.Contains(t, jsonKeys(t, data), "ask_rank")
	require.Contains(t, jsonKeys(t, data), "ask_rank_total")
	v = decode(data)
	require.Equal(t, "null", string(v.AskRank))
	require.Equal(t, "null", string(v.AskRankTotal))

	// Unlisted: null without asking the repository.
	repo.listing.Status = service.MarketListingStatusUnlisted
	repo.askRank = &service.MarketAskRank{Rank: 1, Total: 1, Version: 3}
	v = decode(get())
	require.Equal(t, "null", string(v.AskRank))
	require.Equal(t, "null", string(v.AskRankTotal))

	// The PUT success body is the same view, rank included.
	w := httptest.NewRecorder()
	newOwnerMarketRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/hosted/owned-accounts/11/market",
		bytes.NewBufferString(`{"listed":true,"group_id":3,"ask_rate":"0.05"}`)))
	v = decode(responseData(t, w))
	require.JSONEq(t, `1`, string(v.AskRank))
	require.JSONEq(t, `1`, string(v.AskRankTotal))
	require.JSONEq(t, `"0.8000"`, string(v.OwnerShareRate))
	require.NotContains(t, w.Body.String(), "platform_cut_rate")
}

// ---- GET /hosted/earnings/daily ----

type dailyRepo struct {
	service.OwnerEarningRepository
	queries []service.OwnerEarningDailyQuery
	// empty: return no rows (a nil slice, the strictest case).
	empty bool
}

func (r *dailyRepo) DailyEarnings(_ context.Context, q service.OwnerEarningDailyQuery) ([]service.OwnerEarningDailyRow, error) {
	r.queries = append(r.queries, q)
	if r.empty {
		return nil, nil
	}
	last := q.Days[len(q.Days)-1].Date
	return []service.OwnerEarningDailyRow{{Date: last, AccountID: 5, Sales: 3, StandardCost: decimal.RequireFromString("4.5000000000"),
		Amount: decimal.RequireFromString("0.1000000000"), Frozen: decimal.RequireFromString("0.1500000000"),
		Available: decimal.RequireFromString("-0.0500000000")}}, nil
}

func newDailyRouter(repo *dailyRepo, userID int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	h := NewMarketEarningsHandler(service.NewOwnerEarningService(repo, nil, nil, nil))
	r := gin.New()
	withSubject(r, userID)
	r.GET("/hosted/earnings/daily", h.Daily)
	return r
}

func TestMarketEarningsDailyHandlerJSONAndValidation(t *testing.T) {
	repo := &dailyRepo{}
	w := httptest.NewRecorder()
	newDailyRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/earnings/daily?days=3&timezone=America/New_York&owner_user_id=8", nil))
	data := responseData(t, w)
	require.Equal(t, []string{"as_of", "items"}, jsonKeys(t, data))
	var view struct {
		AsOf  string            `json:"as_of"`
		Items []json.RawMessage `json:"items"`
	}
	require.NoError(t, json.Unmarshal(data, &view))
	_, err := time.Parse(time.RFC3339Nano, view.AsOf)
	require.NoError(t, err)
	require.Len(t, view.Items, 1)
	require.Equal(t, []string{"account_id", "amount", "available_amount", "date", "frozen_amount", "sales", "standard_cost"}, jsonKeys(t, view.Items[0]))
	var item map[string]any
	require.NoError(t, json.Unmarshal(view.Items[0], &item))
	require.IsType(t, float64(0), item["account_id"])
	require.IsType(t, float64(0), item["sales"])
	require.Equal(t, "4.5", item["standard_cost"])
	require.Equal(t, "0.1", item["amount"])
	require.Equal(t, "0.15", item["frozen_amount"])
	require.Equal(t, "-0.05", item["available_amount"])
	date, ok := item["date"].(string)
	require.True(t, ok)
	_, err = time.Parse("2006-01-02", date)
	require.NoError(t, err)

	require.Len(t, repo.queries, 1)
	require.Equal(t, int64(7), repo.queries[0].OwnerUserID, "the signed-in owner, never a parameter")
	require.Len(t, repo.queries[0].Days, 3)
	ny, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	require.Equal(t, service.OwnerEarningDays(repo.queries[0].AsOf, ny, 3), repo.queries[0].Days)

	// Defaults and fallbacks: no days = 30; an unknown timezone is not an error.
	for _, q := range []string{"", "?days=", "?timezone=Mars/Olympus", "?days=1", "?days=31"} {
		w = httptest.NewRecorder()
		newDailyRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/earnings/daily"+q, nil))
		require.Equal(t, http.StatusOK, w.Code, q)
	}
	require.Len(t, repo.queries[1].Days, 30)
	require.Len(t, repo.queries[4].Days, 1)
	require.Len(t, repo.queries[5].Days, 31)

	calls := len(repo.queries)
	for _, q := range []string{"?days=0", "?days=32", "?days=1.5", "?days=abc", "?days=-3"} {
		w = httptest.NewRecorder()
		newDailyRouter(repo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/earnings/daily"+q, nil))
		require.Equal(t, http.StatusBadRequest, w.Code, q)
		require.Contains(t, w.Body.String(), "MARKET_EARNING_INVALID_DAYS", q)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	}
	require.Len(t, repo.queries, calls)

	// No rows: items is exactly [] (never null), as_of still present.
	emptyRepo := &dailyRepo{empty: true}
	w = httptest.NewRecorder()
	newDailyRouter(emptyRepo, 7).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/earnings/daily?days=7&timezone=UTC", nil))
	data = responseData(t, w)
	require.Len(t, emptyRepo.queries, 1)
	require.Equal(t, []string{"as_of", "items"}, jsonKeys(t, data))
	var emptyView map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data, &emptyView))
	require.Equal(t, "[]", string(emptyView["items"]))
	var asOf string
	require.NoError(t, json.Unmarshal(emptyView["as_of"], &asOf))
	_, err = time.Parse(time.RFC3339Nano, asOf)
	require.NoError(t, err)

	// Unauthenticated: 401 before any query.
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/hosted/earnings/daily", NewMarketEarningsHandler(service.NewOwnerEarningService(repo, nil, nil, nil)).Daily)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/hosted/earnings/daily", nil))
	require.Equal(t, http.StatusUnauthorized, w.Code)
	require.Len(t, repo.queries, calls)
}
