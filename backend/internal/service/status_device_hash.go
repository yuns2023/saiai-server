package service

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// Device identity of a Messages request for the public availability
// statistics (status_availability_service.go). The hash is the same value as
// claude_user_devices.device_hash (ClaudeDeviceService.CheckAndRegister):
// lowercase hex SHA-256 of the trimmed metadata.user_id device_id, full
// length (ClaudeDeviceLogRef keeps only 12 characters and is not used here).
// It is computed for every parsed Messages request, whether or not the device
// registry is enabled, and is never returned by any API.

const (
	// OpsDeviceHashKey holds the request's *string device hash on the gin
	// context (set right after the body is parsed; nil = no device id). The
	// Ops error logger reads it after c.Next().
	OpsDeviceHashKey = "ops_device_hash"

	// OpsDependencyFailureKey marks a response the gateway wrote because one
	// of its own dependencies failed (a slot store, a billing read) while the
	// client-facing answer looks like a limit (a 429 "concurrency limit" or a
	// 403 billing_error). Ops logs it as an internal platform failure (never
	// a business limit), and the public availability counts it as a failure,
	// not as a capacity rejection.
	OpsDependencyFailureKey = "ops_dependency_failure"

	// OpsErrorSourceGatewayDependency is ops_error_logs.error_source of a row
	// marked with OpsDependencyFailureKey: the only value the public
	// availability reads to count a 429 / 403 as a failure (never derived
	// from the response body).
	OpsErrorSourceGatewayDependency = "gateway_dependency"
)

// StatusDeviceHash returns the device hash of an inbound metadata.user_id,
// nil when it carries no device id (stored as SQL NULL, never "").
func StatusDeviceHash(metadataUserID string) *string {
	parsed := ParseMetadataUserID(metadataUserID)
	if parsed == nil {
		return nil
	}
	deviceID := strings.TrimSpace(parsed.DeviceID)
	if deviceID == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(deviceID))
	v := hex.EncodeToString(sum[:])
	return &v
}

// OpenAICodexDeviceHash returns the lowercase hex SHA-256 of the trimmed
// Codex installation ID for read-only observation (usage_logs.device_hash and
// ops error logs). It prefers the x-codex-installation-id header and falls
// back to client_metadata.x-codex-installation-id in the JSON body; nil when
// neither is present. Never stores or exposes the raw UUID.
func OpenAICodexDeviceHash(headerVal string, body []byte) *string {
	deviceID := strings.TrimSpace(headerVal)
	if deviceID == "" && len(body) > 0 {
		if val := gjson.GetBytes(body, "client_metadata.x-codex-installation-id"); val.Type == gjson.String {
			deviceID = strings.TrimSpace(val.String())
		}
	}
	if deviceID == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(deviceID))
	v := hex.EncodeToString(sum[:])
	return &v
}

// SetOpsDeviceHash records the request's device hash on c (nil clears it).
func SetOpsDeviceHash(c *gin.Context, hash *string) {
	if c == nil {
		return
	}
	c.Set(OpsDeviceHashKey, cloneStringPtr(hash))
}

// OpsDeviceHash returns a copy of the device hash recorded on c (nil = none).
func OpsDeviceHash(c *gin.Context) *string {
	if c == nil {
		return nil
	}
	v, ok := c.Get(OpsDeviceHashKey)
	if !ok {
		return nil
	}
	hash, _ := v.(*string)
	if hash == nil || *hash == "" {
		return nil
	}
	return cloneStringPtr(hash)
}

// MarkOpsDependencyFailure sets OpsDependencyFailureKey on c (see there).
func MarkOpsDependencyFailure(c *gin.Context) {
	if c != nil {
		c.Set(OpsDependencyFailureKey, true)
	}
}

// IsOpsDependencyFailure reports whether MarkOpsDependencyFailure was called
// on c.
func IsOpsDependencyFailure(c *gin.Context) bool {
	if c == nil {
		return false
	}
	v, ok := c.Get(OpsDependencyFailureKey)
	marked, _ := v.(bool)
	return ok && marked
}

// FormatStatusAvailabilitySince formats a collection start for
// SettingKeyStatusAvailabilitySince (RFC 3339, UTC, whole seconds rounded
// up: a start is never earlier than the moment it was taken).
func FormatStatusAvailabilitySince(t time.Time) string {
	u := t.UTC()
	if r := u.Truncate(time.Second); !r.Equal(u) {
		u = r.Add(time.Second)
	}
	return u.Format(time.RFC3339)
}

func cloneStringPtr(v *string) *string {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}
