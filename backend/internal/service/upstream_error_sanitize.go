package service

import "regexp"

// sensitiveQueryParamRegex matches credential-bearing query parameters
// (key, client_secret, access_token, refresh_token) inside upstream error text.
var sensitiveQueryParamRegex = regexp.MustCompile(`(?i)([?&](?:key|client_secret|access_token|refresh_token)=)[^&"\s]+`)

// sanitizeUpstreamErrorMessage masks credential query parameter values in an
// upstream error message before it is logged or returned to clients.
func sanitizeUpstreamErrorMessage(msg string) string {
	if msg == "" {
		return msg
	}
	return sensitiveQueryParamRegex.ReplaceAllString(msg, `$1***`)
}
