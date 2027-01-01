//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sort"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type statusHandlerSettings struct {
	service.SettingRepository
	values map[string]string
}

func (r *statusHandlerSettings) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := map[string]string{}
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type statusHandlerSupply struct {
	supply *service.StatusSupply
	err    error
}

func (s *statusHandlerSupply) LoadStatusSupply(context.Context, bool) (*service.StatusSupply, error) {
	return s.supply, s.err
}

type statusHandlerRooms struct{}

func (statusHandlerRooms) ReadStatusDeviceRoom(_ context.Context, q []service.StatusDeviceRoomQuery) []service.StatusDeviceRoom {
	out := make([]service.StatusDeviceRoom, len(q))
	for i := range out {
		out[i] = service.StatusDeviceRoom{Known: true, Room: true, LeasesKnown: true}
	}
	return out
}

func statusHandlerRouter(t *testing.T, values map[string]string, supply *statusHandlerSupply) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	repo := &statusHandlerSettings{values: values}
	svc := service.NewStatusPageService(repo, service.NewSettingService(repo, &config.Config{}), supply, statusHandlerRooms{}, nil, &config.Config{})
	r := gin.New()
	r.GET("/api/v1/status", NewStatusHandler(svc, nil).Get)
	return r
}

func statusHandlerSupplyWithSeller() *statusHandlerSupply {
	plan := "max"
	owner := int64(5)
	ask := decimal.RequireFromString("0.35")
	acc := &service.Account{ID: 77, Platform: service.PlatformAnthropic, Type: service.AccountTypeSetupToken, Status: service.StatusActive,
		Schedulable: true, Concurrency: 2, OwnerUserID: &owner,
		Extra: map[string]any{"claude_oauth_mode": "carpool", "claude_oauth_carpool_device_limit": 3}}
	rng := &service.MarketAskRange{Min: decimal.RequireFromString("0.3"), Max: decimal.RequireFromString("0.6"), Step: decimal.RequireFromString("0.05")}
	return &statusHandlerSupply{supply: &service.StatusSupply{MarketEnabled: true, FreePricingEnabled: true, Tiers: []service.StatusSupplyTier{
		{GroupID: 12, Name: "Max", Active: true, Plan: &plan, AskRange: rng, Listings: []service.StatusSupplyListing{{
			AccountID: 77, ListingOwnerUserID: owner, ListingPlan: &plan, AskRate: &ask, Account: acc, MarketMember: true,
			OwnerUserStatus: service.StatusActive, LatestOwnerEventOwner: &owner,
		}}},
		{GroupID: 13, Name: "Pro", Active: true, Plan: &plan, AskRange: rng},
	}}}
}

func statusKeys(t *testing.T, m map[string]json.RawMessage) []string {
	t.Helper()
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestStatusHandlerDisabledIs404(t *testing.T) {
	for _, values := range []map[string]string{{}, {service.SettingKeyStatusPageEnabled: "false"}} {
		r := statusHandlerRouter(t, values, statusHandlerSupplyWithSeller())
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
		require.Equal(t, http.StatusNotFound, w.Code, w.Body.String())
		var body struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
		require.Equal(t, http.StatusNotFound, body.Code)
	}
}

func TestStatusHandlerContractShape(t *testing.T) {
	r := statusHandlerRouter(t, map[string]string{service.SettingKeyStatusPageEnabled: "true"}, statusHandlerSupplyWithSeller())
	w := httptest.NewRecorder()
	// Query parameters are ignored.
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status?tier=12&debug=1", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	var env map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, `0`, string(env["code"]))
	var data map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(env["data"], &data))
	require.Equal(t, []string{"generated_at", "maintenance", "notice", "tiers"}, statusKeys(t, data))
	require.Equal(t, "null", string(data["notice"]))

	var generated string
	require.NoError(t, json.Unmarshal(data["generated_at"], &generated))
	at, err := time.Parse(time.RFC3339, generated)
	require.NoError(t, err)
	require.Equal(t, time.UTC, at.Location())
	require.Regexp(t, `^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$`, generated)

	var maintenance map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data["maintenance"], &maintenance))
	require.Equal(t, []string{"active", "message"}, statusKeys(t, maintenance))
	require.JSONEq(t, `{"active":false,"message":""}`, string(data["maintenance"]))

	var tiers []map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(data["tiers"], &tiers))
	require.Len(t, tiers, 2)
	for _, tier := range tiers {
		require.Equal(t, []string{"id", "name", "platform", "price_steps", "state"}, statusKeys(t, tier), "no counts, reasons, owner prices or account ids")
		var steps []map[string]json.RawMessage
		require.NoError(t, json.Unmarshal(tier["price_steps"], &steps))
		for _, st := range steps {
			require.Equal(t, []string{"max_rate", "state"}, statusKeys(t, st), "a step is a cap and a state only")
		}
	}
	// The steps are the tier's configured grid (0.30–0.60 by 0.05: lowest,
	// highest, about 1/3 and 2/3), never the owner's 0.35.
	require.JSONEq(t, `[
		{"id":12,"platform":"anthropic","name":"Max","state":"available","price_steps":[
			{"max_rate":"0.3000","state":"none"},{"max_rate":"0.4000","state":"tight"},
			{"max_rate":"0.5000","state":"tight"},{"max_rate":"0.6000","state":"tight"}]},
		{"id":13,"platform":"anthropic","name":"Pro","state":"closed","price_steps":[
			{"max_rate":"0.3000","state":"none"},{"max_rate":"0.4000","state":"none"},
			{"max_rate":"0.5000","state":"none"},{"max_rate":"0.6000","state":"none"}]}]`, string(data["tiers"]))
	require.NotContains(t, w.Body.String(), "0.35", "no owner prices")
	require.NotContains(t, w.Body.String(), `77`, "no account ids")
	for _, word := range []string{"count", "confirmed", "pending", "lower", "upper", "account", "owner"} {
		require.NotContains(t, w.Body.String(), word, "no counts or bounds")
	}
}

func TestStatusHandlerNoticeAndMaintenance(t *testing.T) {
	start := time.Now().Add(-time.Hour).UTC().Truncate(time.Second)
	notice, err := json.Marshal(service.StatusNotice{Text: "<b>Planned</b> work", StartsAt: &start})
	require.NoError(t, err)
	r := statusHandlerRouter(t, map[string]string{
		service.SettingKeyStatusPageEnabled:      "true",
		service.SettingKeyStatusNotice:           string(notice),
		service.SettingKeyMaintenanceModeEnabled: "true",
		service.SettingKeyMaintenanceMessage:     "Upgrading",
	}, statusHandlerSupplyWithSeller())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var env struct {
		Data struct {
			Maintenance json.RawMessage `json:"maintenance"`
			Notice      json.RawMessage `json:"notice"`
			Tiers       json.RawMessage `json:"tiers"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.JSONEq(t, `{"active":true,"message":"Upgrading"}`, string(env.Data.Maintenance))
	require.JSONEq(t, `{"text":"<b>Planned</b> work","starts_at":"`+start.Format(time.RFC3339)+`","ends_at":null}`, string(env.Data.Notice))
	// Maintenance: no supply check, so no price ladder at all (absent = no data).
	require.JSONEq(t, `[{"id":12,"platform":"anthropic","name":"Max","state":"closed"},{"id":13,"platform":"anthropic","name":"Pro","state":"closed"}]`, string(env.Data.Tiers))
	require.NotContains(t, w.Body.String(), "<b>", "text is JSON-escaped, rendered escaped by the page")
}

func TestStatusHandlerUnavailableIs503(t *testing.T) {
	r := statusHandlerRouter(t, map[string]string{service.SettingKeyStatusPageEnabled: "true"}, &statusHandlerSupply{err: errors.New("db down")})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/status", nil))
	require.Equal(t, http.StatusServiceUnavailable, w.Code, w.Body.String())
	var body struct {
		Reason string `json:"reason"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &body))
	require.Equal(t, "STATUS_UNAVAILABLE", body.Reason)
}
