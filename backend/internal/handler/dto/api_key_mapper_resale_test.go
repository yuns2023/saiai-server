package dto

import (
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

// The Key DTO exposes resale_rate as a fixed 4-decimal string ("0.3000") for a
// resale key, and null for an ordinary key, in the create / update / list JSON
// (all share APIKeyFromService).
func TestAPIKeyFromService_ResaleRateRawJSON(t *testing.T) {
	rate := decimal.RequireFromString("0.3")
	out := APIKeyFromService(&service.APIKey{ID: 1, UserID: 2, Key: "sk-resale", Name: "r", Status: service.StatusActive, ResaleRate: &rate})
	require.NotNil(t, out.ResaleRate)
	require.Equal(t, "0.3000", *out.ResaleRate)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"resale_rate":"0.3000"`)
}

func TestAPIKeyFromService_ResaleRateNullForOrdinaryKey(t *testing.T) {
	out := APIKeyFromService(&service.APIKey{ID: 1, UserID: 2, Key: "sk-plain", Name: "p", Status: service.StatusActive})
	require.Nil(t, out.ResaleRate)

	raw, err := json.Marshal(out)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"resale_rate":null`)
}
