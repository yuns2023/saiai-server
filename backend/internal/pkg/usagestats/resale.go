package usagestats

import "time"

// Buyer-facing usage of a resale key. Every amount is the buyer amount
// (sum of usage_logs.buyer_cost over rows with a non-null resale_rate); no
// owner cost, balance or billing detail is ever included.

// APIKeyAuthoritativeUsage is a key's resale mode and limit fields read from
// the database by primary key (not the possibly stale auth snapshot), so the
// /v1/usage response is chosen authoritatively and a resale key can never fall
// back to the owner view. The quota/limit fields are the buyer-dollar counters
// for a resale key (the key counters increment by buyer_cost).
type APIKeyAuthoritativeUsage struct {
	Found       bool
	ResaleRate  *float64
	Quota       float64
	QuotaUsed   float64
	RateLimit5h float64
	RateLimit1d float64
	RateLimit7d float64
	Status      string
	ExpiresAt   *time.Time
}

// ResaleBuyerSummary is one period's buyer-facing totals.
type ResaleBuyerSummary struct {
	Requests            int64 `json:"requests"`
	InputTokens         int64 `json:"input_tokens"`
	OutputTokens        int64 `json:"output_tokens"`
	CacheCreationTokens int64 `json:"cache_creation_tokens"`
	CacheReadTokens     int64 `json:"cache_read_tokens"`
	TotalTokens         int64 `json:"total_tokens"`
	// ActualCost is the sum of buyer_cost over the period.
	ActualCost float64 `json:"actual_cost"`
	// Partial is true when at least one counted row had a null buyer_cost
	// (its requests and tokens count, but its amount is unknown).
	Partial bool `json:"partial"`
}

// ResaleBuyerModelStat is one model's buyer-facing totals in the range.
type ResaleBuyerModelStat struct {
	Model               string  `json:"model"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	ActualCost          float64 `json:"actual_cost"`
}

// ResaleBuyerUsage bundles the buyer-facing summaries and model stats.
type ResaleBuyerUsage struct {
	Today      ResaleBuyerSummary
	Total      ResaleBuyerSummary
	Range      ResaleBuyerSummary
	ModelStats []ResaleBuyerModelStat
}
