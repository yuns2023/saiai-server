package service

import (
	"regexp"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// Visitor analytics on the AOG user UI (settings analytics_ga_measurement_id
// and analytics_cf_beacon_token). Both values end up in the page (public
// settings, the injected window.__APP_CONFIG__, script attributes), so the
// strict formats below are the injection defence: a value is accepted on save
// and served on read only when it matches. Empty = off.

var (
	analyticsGAMeasurementIDPattern = regexp.MustCompile(`^G-[A-Z0-9]{4,20}$`)
	analyticsCFBeaconTokenPattern   = regexp.MustCompile(`^[a-f0-9]{32}$`)
)

// analyticsASCIISpace is the white space the normalizers trim (frontend-aog
// trims the same set before it trusts a value).
const analyticsASCIISpace = " \t\n\r\f\v"

// NormalizeAnalyticsGAMeasurementID validates an admin-entered Google
// Analytics 4 measurement ID: surrounding ASCII white space is trimmed, letters are
// upper-cased, "" clears it, anything else must be "G-" followed by 4-20
// letters or digits.
func NormalizeAnalyticsGAMeasurementID(value string) (string, error) {
	value = strings.ToUpper(strings.Trim(value, analyticsASCIISpace))
	if value == "" || analyticsGAMeasurementIDPattern.MatchString(value) {
		return value, nil
	}
	return "", infraerrors.BadRequest("INVALID_ANALYTICS_GA_MEASUREMENT_ID",
		"analytics_ga_measurement_id must look like G-XXXXXXX (G- followed by 4-20 letters or digits)")
}

// NormalizeAnalyticsCFBeaconToken validates an admin-entered Cloudflare Web
// Analytics beacon token: surrounding ASCII white space is trimmed, letters are
// lower-cased, "" clears it, anything else must be 32 hex digits.
func NormalizeAnalyticsCFBeaconToken(value string) (string, error) {
	value = strings.ToLower(strings.Trim(value, analyticsASCIISpace))
	if value == "" || analyticsCFBeaconTokenPattern.MatchString(value) {
		return value, nil
	}
	return "", infraerrors.BadRequest("INVALID_ANALYTICS_CF_BEACON_TOKEN",
		"analytics_cf_beacon_token must be the 32 hex digit token from the Cloudflare Web Analytics snippet")
}

// analyticsGAMeasurementIDFromStored returns the stored ID only if it still
// passes the admin validation (a value written outside the admin API is never
// served).
func analyticsGAMeasurementIDFromStored(raw string) string {
	v, err := NormalizeAnalyticsGAMeasurementID(raw)
	if err != nil {
		return ""
	}
	return v
}

// analyticsCFBeaconTokenFromStored: same as analyticsGAMeasurementIDFromStored.
func analyticsCFBeaconTokenFromStored(raw string) string {
	v, err := NormalizeAnalyticsCFBeaconToken(raw)
	if err != nil {
		return ""
	}
	return v
}
