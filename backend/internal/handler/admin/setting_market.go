package admin

import (
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// marketSettingsRequest fields are pointers: omitted keeps the stored value.
type marketSettingsRequest struct {
	MarketEnabled                 *bool    `json:"market_enabled"`
	MarketPlatformCutRate         *float64 `json:"market_platform_cut_rate"`
	MarketEarningFreezeDays       *int     `json:"market_earning_freeze_days"`
	MarketMinConvertUSD           *float64 `json:"market_min_convert_usd"`
	MarketModeSwitchCooldownHours *int     `json:"market_mode_switch_cooldown_hours"`
	// Free pricing (B): switch and minimum minutes between ask changes.
	MarketFreePricingEnabled          *bool `json:"market_free_pricing_enabled"`
	MarketAskChangeMinIntervalMinutes *int  `json:"market_ask_change_min_interval_minutes"`
	// The removed market_default_reserved_* keys are not fields: a request
	// that still sends them is not an error, they are simply ignored.
}

func (r *marketSettingsRequest) present() bool {
	return len(r.providedKeys()) > 0
}

// providedKeys lists the setting keys present in the request.
func (r *marketSettingsRequest) providedKeys() []string {
	var keys []string
	add := func(set bool, key string) {
		if set {
			keys = append(keys, key)
		}
	}
	add(r.MarketEnabled != nil, service.SettingKeyMarketEnabled)
	add(r.MarketPlatformCutRate != nil, service.SettingKeyMarketPlatformCutRate)
	add(r.MarketEarningFreezeDays != nil, service.SettingKeyMarketEarningFreezeDays)
	add(r.MarketMinConvertUSD != nil, service.SettingKeyMarketMinConvertUSD)
	add(r.MarketModeSwitchCooldownHours != nil, service.SettingKeyMarketModeSwitchCooldownHours)
	add(r.MarketFreePricingEnabled != nil, service.SettingKeyMarketFreePricingEnabled)
	add(r.MarketAskChangeMinIntervalMinutes != nil, service.SettingKeyMarketAskChangeMinIntervalMinutes)
	return keys
}

// resolveMarketSettings merges the request into the stored values and
// validates them. An explicit 0 is kept wherever 0 is in range (cut rate,
// freeze days, cooldown). A non-empty string is the 400 message.
func resolveMarketSettings(req *marketSettingsRequest, prev *service.SystemSettings) (service.MarketSettings, string) {
	v := service.ParseMarketSettings(nil)
	if prev != nil && prev.Market != nil {
		v = *prev.Market
	}
	if req.MarketEnabled != nil {
		v.Enabled = *req.MarketEnabled
	}
	if req.MarketFreePricingEnabled != nil {
		v.FreePricingEnabled = *req.MarketFreePricingEnabled
	}
	if req.MarketPlatformCutRate != nil {
		rate, ok := service.MarketDecimalFromFloat(*req.MarketPlatformCutRate)
		if !ok || !service.ValidMarketPlatformCutRate(rate) {
			return v, "market_platform_cut_rate must be between 0 and 1 with at most 4 decimal places"
		}
		v.PlatformCutRate = rate
	}
	if req.MarketMinConvertUSD != nil {
		amount, ok := service.MarketDecimalFromFloat(*req.MarketMinConvertUSD)
		if !ok || !service.ValidMarketMinConvertUSD(amount) {
			return v, fmt.Sprintf("market_min_convert_usd must be between %s and %s with at most 2 decimal places",
				service.MinMarketMinConvertUSD, service.MaxMarketMinConvertUSD)
		}
		v.MinConvertUSD = amount
	}
	ints := []struct {
		name   string
		in     *int
		out    *int
		lo, hi int
	}{
		{"market_earning_freeze_days", req.MarketEarningFreezeDays, &v.EarningFreezeDays, 0, service.MaxMarketEarningFreezeDays},
		{"market_mode_switch_cooldown_hours", req.MarketModeSwitchCooldownHours, &v.ModeSwitchCooldownHours, 0, service.MaxMarketModeSwitchCooldownHours},
		{"market_ask_change_min_interval_minutes", req.MarketAskChangeMinIntervalMinutes, &v.AskChangeMinIntervalMinutes, 0, service.MaxMarketAskChangeMinIntervalMinutes},
	}
	for _, f := range ints {
		if f.in == nil {
			continue
		}
		if *f.in < f.lo || *f.in > f.hi {
			return v, fmt.Sprintf("%s must be between %d and %d", f.name, f.lo, f.hi)
		}
		*f.out = *f.in
	}
	return v, ""
}

func diffMarketSettings(before, after *service.SystemSettings) []string {
	// after is the written object: no market block = nothing written.
	if before == nil || before.Market == nil || after == nil || after.Market == nil {
		return nil
	}
	b, a := *before.Market, *after.Market
	var changed []string
	if b.Enabled != a.Enabled {
		changed = append(changed, "market_enabled")
	}
	if !b.PlatformCutRate.Equal(a.PlatformCutRate) {
		changed = append(changed, "market_platform_cut_rate")
	}
	if b.EarningFreezeDays != a.EarningFreezeDays {
		changed = append(changed, "market_earning_freeze_days")
	}
	if !b.MinConvertUSD.Equal(a.MinConvertUSD) {
		changed = append(changed, "market_min_convert_usd")
	}
	if b.ModeSwitchCooldownHours != a.ModeSwitchCooldownHours {
		changed = append(changed, "market_mode_switch_cooldown_hours")
	}
	if b.FreePricingEnabled != a.FreePricingEnabled {
		changed = append(changed, "market_free_pricing_enabled")
	}
	if b.AskChangeMinIntervalMinutes != a.AskChangeMinIntervalMinutes {
		changed = append(changed, "market_ask_change_min_interval_minutes")
	}
	return changed
}
