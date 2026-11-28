package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// Free pricing fields on group create / update reach the service with
// presence; JSON numbers are flagged (prices are strings only).
func TestGroupHandlerMarketAskFields(t *testing.T) {
	router, svc, _ := newEntrypointGroupRouter()

	rec := doJSON(router, http.MethodPost, "/groups", `{"name":"ask","platform":"anthropic","market_tier":true,"market_plan":"pro",
		"market_pricing":"ask","market_ask_min":"0.3","market_ask_max":"0.6","market_ask_step":"0.05"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, service.MarketPricingAsk, svc.created.MarketPricing)
	require.Equal(t, "0.3", *svc.created.MarketAskMin.Value)
	require.Equal(t, "0.05", *svc.created.MarketAskStep.Value)

	rec = doJSON(router, http.MethodPost, "/groups", `{"name":"ask","market_pricing":"ask","market_ask_min":0.3}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.True(t, svc.created.MarketAskMin.Malformed, "a JSON number is refused by the service (MARKET_ASK_RANGE_INVALID)")

	rec = doJSON(router, http.MethodPut, "/groups/1", `{"name":"t"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Nil(t, svc.updated.MarketPricing, "absent")
	require.False(t, svc.updated.MarketAskMin.Set || svc.updated.MarketAskMax.Set || svc.updated.MarketAskStep.Set)

	rec = doJSON(router, http.MethodPut, "/groups/1", `{"market_pricing":"fixed","market_ask_max":"0.55","market_ask_min":null}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	require.Equal(t, "fixed", *svc.updated.MarketPricing)
	require.Equal(t, "0.55", *svc.updated.MarketAskMax.Value)
	require.True(t, svc.updated.MarketAskMin.Set)
	require.Nil(t, svc.updated.MarketAskMin.Value, "null is sent empty")
	require.False(t, svc.updated.MarketAskStep.Set)
}

type askGroupAdminService struct {
	*stubAdminService
	err error
}

func (s *askGroupAdminService) CreateGroup(context.Context, *service.CreateGroupInput) (*service.Group, error) {
	if s.err != nil {
		return nil, s.err
	}
	min, max, step := decimal.RequireFromString("0.3000"), decimal.RequireFromString("0.6"), decimal.RequireFromString("0.05")
	plan := "pro"
	return &service.Group{ID: 9, Name: "ask", Platform: service.PlatformAnthropic, Status: service.StatusActive, MarketTier: true,
		MarketPlan: &plan, MarketPricing: service.MarketPricingAsk, MarketAskMin: &min, MarketAskMax: &max, MarketAskStep: &step}, nil
}

// The admin response serializes the pricing and the range as strings; the
// free pricing errors keep their reason.
func TestGroupHandlerMarketAskResponseJSON(t *testing.T) {
	svc := &askGroupAdminService{stubAdminService: newStubAdminService()}
	h := NewGroupHandler(svc, nil, nil, nil)
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/groups", h.Create)
	rec := doJSON(router, http.MethodPost, "/groups", `{"name":"ask"}`)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var body struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.JSONEq(t, `"ask"`, string(body.Data["market_pricing"]))
	require.JSONEq(t, `"0.3"`, string(body.Data["market_ask_min"]))
	require.JSONEq(t, `"0.6"`, string(body.Data["market_ask_max"]))
	require.JSONEq(t, `"0.05"`, string(body.Data["market_ask_step"]))
	require.JSONEq(t, `"pro"`, string(body.Data["market_plan"]))

	for _, err := range []error{service.ErrMarketPricingImmutable, service.ErrMarketAskRangeInvalid, service.ErrMarketAskRoutingForbidden,
		service.ErrMarketAskOverrideForbidden, service.ErrMarketAskAdminMemberForbidden} {
		svc.err = err
		rec = doJSON(router, http.MethodPost, "/groups", `{"name":"ask"}`)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		var e struct {
			Reason string `json:"reason"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &e))
		require.Equal(t, infraerrors.Reason(err), e.Reason)
	}

	fixed, err := json.Marshal(dto.GroupFromService(&service.Group{ID: 4}))
	require.NoError(t, err)
	require.Contains(t, string(fixed), `"market_pricing":"fixed"`)
	require.Contains(t, string(fixed), `"market_ask_min":null`)
}

func TestMarketSettingsRequestFreePricing(t *testing.T) {
	on, zero, over := true, 0, 1441
	req := &marketSettingsRequest{MarketFreePricingEnabled: &on, MarketAskChangeMinIntervalMinutes: &zero}
	require.Equal(t, []string{service.SettingKeyMarketFreePricingEnabled, service.SettingKeyMarketAskChangeMinIntervalMinutes}, req.providedKeys())
	v, msg := resolveMarketSettings(req, nil)
	require.Empty(t, msg)
	require.True(t, v.FreePricingEnabled)
	require.Zero(t, v.AskChangeMinIntervalMinutes, "0 = no limit is kept")
	_, msg = resolveMarketSettings(&marketSettingsRequest{MarketAskChangeMinIntervalMinutes: &over}, nil)
	require.Contains(t, msg, "market_ask_change_min_interval_minutes")
	before := service.ParseMarketSettings(nil)
	after := before
	after.FreePricingEnabled, after.AskChangeMinIntervalMinutes = true, 5
	require.Equal(t, []string{"market_free_pricing_enabled", "market_ask_change_min_interval_minutes"},
		diffMarketSettings(&service.SystemSettings{Market: &before}, &service.SystemSettings{Market: &after}))
}
