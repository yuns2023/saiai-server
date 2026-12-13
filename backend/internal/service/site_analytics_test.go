//go:build unit

package service

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

// analyticsTestCFToken is an obviously fake beacon token (built, so secret
// scanners do not read it as a credential).
var analyticsTestCFToken = strings.Repeat("0123456789abcdef", 2)

// analyticsIDCasesFile is the case list shared with frontend-aog's analytics
// test: both sides must give the same answer for each input.
const analyticsIDCasesFile = "../../../frontend-aog/src/lib/__tests__/analyticsIdCases.json"

type analyticsIDCaseList struct {
	Accept []struct {
		In   string `json:"in"`
		Want string `json:"want"`
	} `json:"accept"`
	Reject []string `json:"reject"`
}

func loadAnalyticsIDCases(t *testing.T) (ga, cf analyticsIDCaseList) {
	t.Helper()
	raw, err := os.ReadFile(analyticsIDCasesFile)
	require.NoError(t, err)
	var cases struct {
		GA analyticsIDCaseList `json:"ga"`
		CF analyticsIDCaseList `json:"cf"`
	}
	require.NoError(t, json.Unmarshal(raw, &cases))
	require.NotEmpty(t, cases.GA.Accept)
	require.NotEmpty(t, cases.GA.Reject)
	require.NotEmpty(t, cases.CF.Accept)
	require.NotEmpty(t, cases.CF.Reject)
	return cases.GA, cases.CF
}

func TestNormalizeAnalyticsSettings(t *testing.T) {
	ga, cf := loadAnalyticsIDCases(t)
	check := func(name, reason string, cases analyticsIDCaseList, normalize func(string) (string, error), extraReject ...string) {
		for _, c := range cases.Accept {
			got, err := normalize(c.In)
			require.NoError(t, err, "%s %q", name, c.In)
			require.Equal(t, c.Want, got, "%s %q", name, c.In)
		}
		for _, in := range append(extraReject, cases.Reject...) {
			got, err := normalize(in)
			require.Error(t, err, "%s %q must be rejected", name, in)
			require.Empty(t, got)
			require.Equal(t, 400, infraerrors.Code(err), "%s %q", name, in)
			require.Equal(t, reason, infraerrors.Reason(err), "%s %q", name, in)
		}
	}
	check("ga", "INVALID_ANALYTICS_GA_MEASUREMENT_ID", ga, NormalizeAnalyticsGAMeasurementID, "G-TEST1234\xff")
	check("cf", "INVALID_ANALYTICS_CF_BEACON_TOKEN", cf, NormalizeAnalyticsCFBeaconToken, analyticsTestCFToken[:31]+"\xff")
}

func TestAnalyticsSettingsArePublicAndInjected(t *testing.T) {
	const validGA = "G-TEST1234"
	validCF := analyticsTestCFToken
	cases := []struct {
		rawGA, rawCF   string
		wantGA, wantCF string
	}{
		{"", "", "", ""},
		{validGA, validCF, validGA, validCF},
		{" g-test1234 ", " " + strings.ToUpper(validCF) + " ", validGA, validCF},
		// Written outside the admin API: never served.
		{`G-abc"><script>alert(1)</script>`, validCF + `"}`, "", ""},
		{"UA-12345-1", "not-a-token", "", ""},
	}
	for _, c := range cases {
		repo := &communitySettingsRepo{values: map[string]string{}}
		if c.rawGA != "" {
			repo.values[SettingKeyAnalyticsGAMeasurementID] = c.rawGA
		}
		if c.rawCF != "" {
			repo.values[SettingKeyAnalyticsCFBeaconToken] = c.rawCF
		}
		svc := NewSettingService(repo, &config.Config{})
		pub, err := svc.GetPublicSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, c.wantGA, pub.AnalyticsGAMeasurementID, "%q", c.rawGA)
		require.Equal(t, c.wantCF, pub.AnalyticsCFBeaconToken, "%q", c.rawCF)

		all, err := svc.GetAllSettings(context.Background())
		require.NoError(t, err)
		require.Equal(t, c.wantGA, all.AnalyticsGAMeasurementID, "%q", c.rawGA)
		require.Equal(t, c.wantCF, all.AnalyticsCFBeaconToken, "%q", c.rawCF)

		injected, err := svc.GetPublicSettingsForInjection(context.Background())
		require.NoError(t, err)
		data, err := json.Marshal(injected)
		require.NoError(t, err)
		var got map[string]any
		require.NoError(t, json.Unmarshal(data, &got))
		v, present := got["analytics_ga_measurement_id"]
		require.True(t, present, "window.__APP_CONFIG__ always carries analytics_ga_measurement_id")
		require.Equal(t, c.wantGA, v, "%q", c.rawGA)
		v, present = got["analytics_cf_beacon_token"]
		require.True(t, present, "window.__APP_CONFIG__ always carries analytics_cf_beacon_token")
		require.Equal(t, c.wantCF, v, "%q", c.rawCF)
	}
}

func TestUpdateSettingsAnalyticsWrite(t *testing.T) {
	repo := &communitySettingsRepo{values: map[string]string{
		SettingKeyAnalyticsGAMeasurementID: "G-OLD1234",
		SettingKeyAnalyticsCFBeaconToken:   "00000000000000000000000000000000",
	}}
	svc := NewSettingService(repo, &config.Config{})
	ctx := context.Background()

	// Not carried: the stored values are not in the update set.
	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{}))
	require.Equal(t, "G-OLD1234", repo.values[SettingKeyAnalyticsGAMeasurementID])
	require.Equal(t, "00000000000000000000000000000000", repo.values[SettingKeyAnalyticsCFBeaconToken])

	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{
		AnalyticsGAMeasurementID: " g-new1234 ", AnalyticsGAMeasurementIDWrite: true,
		AnalyticsCFBeaconToken: strings.ToUpper(analyticsTestCFToken), AnalyticsCFBeaconTokenWrite: true,
	}))
	require.Equal(t, "G-NEW1234", repo.values[SettingKeyAnalyticsGAMeasurementID])
	require.Equal(t, analyticsTestCFToken, repo.values[SettingKeyAnalyticsCFBeaconToken])

	// Defense in depth: the service refuses what the handler would refuse.
	err := svc.UpdateSettings(ctx, &SystemSettings{AnalyticsGAMeasurementID: `G-abc"><script>`, AnalyticsGAMeasurementIDWrite: true})
	require.Error(t, err)
	err = svc.UpdateSettings(ctx, &SystemSettings{AnalyticsCFBeaconToken: "xyz", AnalyticsCFBeaconTokenWrite: true})
	require.Error(t, err)
	require.Equal(t, "G-NEW1234", repo.values[SettingKeyAnalyticsGAMeasurementID])
	require.Equal(t, analyticsTestCFToken, repo.values[SettingKeyAnalyticsCFBeaconToken])

	require.NoError(t, svc.UpdateSettings(ctx, &SystemSettings{AnalyticsGAMeasurementIDWrite: true, AnalyticsCFBeaconTokenWrite: true}))
	require.Equal(t, "", repo.values[SettingKeyAnalyticsGAMeasurementID])
	require.Equal(t, "", repo.values[SettingKeyAnalyticsCFBeaconToken])
}
