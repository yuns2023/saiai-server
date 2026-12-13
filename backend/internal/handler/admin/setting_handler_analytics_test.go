package admin

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateSettings_Analytics(t *testing.T) {
	h, _, repo, router := modelPriceHandlerFixture(t)
	router.PUT("/settings", h.UpdateSettings)
	router.GET("/settings", h.GetSettings)

	const gaKey, cfKey = service.SettingKeyAnalyticsGAMeasurementID, service.SettingKeyAnalyticsCFBeaconToken
	// An obviously fake beacon token (built, so secret scanners do not read it as a credential).
	validCF := strings.Repeat("0123456789abcdef", 2)
	read := func(body []byte) (string, string) {
		t.Helper()
		var got struct {
			Data struct {
				GA *string `json:"analytics_ga_measurement_id"`
				CF *string `json:"analytics_cf_beacon_token"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &got))
		require.NotNil(t, got.Data.GA, "analytics_ga_measurement_id must be serialized")
		require.NotNil(t, got.Data.CF, "analytics_cf_beacon_token must be serialized")
		return *got.Data.GA, *got.Data.CF
	}

	w := priceHandlerRequest(router, http.MethodGet, "/settings", nil)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	ga, cf := read(w.Body.Bytes())
	require.Equal(t, "", ga, "default off")
	require.Equal(t, "", cf, "default off")

	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{
		"analytics_ga_measurement_id": "  g-test1234 ",
		"analytics_cf_beacon_token":   " " + strings.ToUpper(validCF) + "\n",
	})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "G-TEST1234", repo.values[gaKey], "trimmed + upper-cased")
	require.Equal(t, validCF, repo.values[cfKey], "trimmed + lower-cased")
	ga, cf = read(w.Body.Bytes())
	require.Equal(t, "G-TEST1234", ga)
	require.Equal(t, validCF, cf)

	// Refused values: 400 with the field name, nothing written.
	repo.values["site_name"] = "preserved"
	for _, bad := range []map[string]any{
		{"analytics_ga_measurement_id": `G-abc"><script>alert(1)</script>`},
		{"analytics_ga_measurement_id": "G-TEST 1234"},
		{"analytics_ga_measurement_id": "G-ABCDEFGHIJ01234567890"},
		{"analytics_ga_measurement_id": "UA-12345-1"},
		{"analytics_cf_beacon_token": validCF + "0"},
		{"analytics_cf_beacon_token": validCF[:31] + `"`},
		{"analytics_cf_beacon_token": "G-TEST1234"},
		// A valid value next to an invalid one is not written either.
		{"analytics_ga_measurement_id": "G-OTHER123", "analytics_cf_beacon_token": "nope"},
	} {
		bad["site_name"] = "changed"
		w = priceHandlerRequest(router, http.MethodPut, "/settings", bad)
		require.Equal(t, http.StatusBadRequest, w.Code, "%v: %s", bad, w.Body.String())
		require.Contains(t, w.Body.String(), "analytics_", "%v", bad)
		require.Equal(t, "G-TEST1234", repo.values[gaKey], "%v", bad)
		require.Equal(t, validCF, repo.values[cfKey], "%v", bad)
		require.Equal(t, "preserved", repo.values["site_name"], "a refused save writes nothing (%v)", bad)
	}

	// Omitted (an older client or script PUTting the old object) keeps the
	// stored values and does not write them at all.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	ga, cf = read(w.Body.Bytes())
	require.Equal(t, "G-TEST1234", ga)
	require.Equal(t, validCF, cf)
	repo.values[gaKey] = "G-ELSEWHERE1" // written meanwhile elsewhere
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "G-ELSEWHERE1", repo.values[gaKey])
	delete(repo.values, gaKey)
	delete(repo.values, cfKey)
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"site_name": "CCYou.dev"})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	_, written := repo.values[gaKey]
	require.False(t, written, "an omitted measurement ID is not in the update set")
	_, written = repo.values[cfKey]
	require.False(t, written, "an omitted beacon token is not in the update set")
	repo.values[gaKey] = "G-TEST1234"
	repo.values[cfKey] = validCF

	// One field carried, the other omitted: only the carried one changes.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"analytics_cf_beacon_token": ""})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "G-TEST1234", repo.values[gaKey])
	require.Equal(t, "", repo.values[cfKey])

	// Explicit "" (or spaces) clears.
	w = priceHandlerRequest(router, http.MethodPut, "/settings", map[string]any{"analytics_ga_measurement_id": "   "})
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	v, ok := repo.values[gaKey]
	require.True(t, ok)
	require.Equal(t, "", v)
	ga, cf = read(w.Body.Bytes())
	require.Equal(t, "", ga)
	require.Equal(t, "", cf)
}

func TestDiffSettings_Analytics(t *testing.T) {
	before := &service.SystemSettings{}
	after := &service.SystemSettings{AnalyticsGAMeasurementID: "G-TEST1234", AnalyticsCFBeaconToken: strings.Repeat("0123456789abcdef", 2)}
	changed := diffSettings(before, after, UpdateSettingsRequest{})
	require.Contains(t, changed, "analytics_ga_measurement_id")
	require.Contains(t, changed, "analytics_cf_beacon_token")
	unchanged := diffSettings(after, after, UpdateSettingsRequest{})
	require.NotContains(t, unchanged, "analytics_ga_measurement_id")
	require.NotContains(t, unchanged, "analytics_cf_beacon_token")
}
