package service

import (
	"context"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

const (
	// ClientOSRoutingModeKey stores the per-account client OS routing mode in account.extra.
	ClientOSRoutingModeKey = "client_os_routing_mode"
	// ClientOSRoutingTargetsKey stores the normalized target OS list in account.extra.
	ClientOSRoutingTargetsKey = "client_os_routing_targets"

	ClientOSRoutingModeOff    = "off"
	ClientOSRoutingModePrefer = "prefer"
	ClientOSRoutingModeStrict = "strict"

	ClientOSFamilyWindows = "windows"
	ClientOSFamilyMacOS   = "macos"
	ClientOSFamilyLinux   = "linux"

	// Client OS affinity tiers (lower is more preferred during scheduling).
	clientOSAffinityTierMatched  = 0
	clientOSAffinityTierGeneric  = 1
	clientOSAffinityTierFallback = 2
	clientOSAffinityTierBlocked  = 3
)

var (
	// ErrInvalidClientOSRoutingMode rejects unknown or non-string mode values.
	ErrInvalidClientOSRoutingMode = infraerrors.BadRequest(
		"INVALID_CLIENT_OS_ROUTING_MODE",
		"client_os_routing_mode must be one of off, prefer, strict",
	)
	// ErrInvalidClientOSRoutingTargets rejects malformed, empty (when active), or unknown OS targets.
	ErrInvalidClientOSRoutingTargets = infraerrors.BadRequest(
		"INVALID_CLIENT_OS_ROUTING_TARGETS",
		"client_os_routing_targets must contain one or more of windows, macos, linux",
	)
	// ErrUnsupportedClientOSRoutingAccount rejects enabling client OS routing on unsupported account types.
	ErrUnsupportedClientOSRoutingAccount = infraerrors.BadRequest(
		"UNSUPPORTED_CLIENT_OS_ROUTING_ACCOUNT",
		"client_os_routing is only supported for Anthropic OAuth/setup-token and non-relay OpenAI OAuth accounts",
	)

	clientOSCanonicalOrder = []string{
		ClientOSFamilyWindows,
		ClientOSFamilyMacOS,
		ClientOSFamilyLinux,
	}
)

// NormalizeClientOSFamily returns a canonical OS family ("windows", "macos", "linux")
// or "" when unrecognized.
func NormalizeClientOSFamily(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case ClientOSFamilyWindows:
		return ClientOSFamilyWindows
	case ClientOSFamilyMacOS:
		return ClientOSFamilyMacOS
	case ClientOSFamilyLinux:
		return ClientOSFamilyLinux
	default:
		return ""
	}
}

// WithClientOSFamily attaches a normalized client OS family to ctx.
// Empty or unrecognized values clear any previously attached value.
func WithClientOSFamily(ctx context.Context, family string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, ctxkey.ClientOSFamily, NormalizeClientOSFamily(family))
}

// GetClientOSFamily returns the normalized client OS family attached to ctx, or "".
func GetClientOSFamily(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	v, _ := ctx.Value(ctxkey.ClientOSFamily).(string)
	return NormalizeClientOSFamily(v)
}

// ExtractClaudeClientOSFamily derives the normalized OS family from Claude Code
// request headers (X-Stainless-Os), reusing the canonical Claude platform parser.
func ExtractClaudeClientOSFamily(headers http.Header) string {
	if headers == nil {
		return ""
	}
	headerOS := headers.Get("X-Stainless-Os")
	if headerOS == "" || len(headerOS) > claudeDevicePlatformMaxHeaderBytes {
		return ""
	}
	family := claudeDeviceFamilyFromHeader(headerOS)
	if !isKnownClaudeDeviceFamily(family) {
		return ""
	}
	return NormalizeClientOSFamily(family)
}

// ExtractOpenAIClientOSFamily derives the normalized OS family from an OpenAI / Codex
// User-Agent string, reusing ParseOpenAICodexPlatformBucket.
func ExtractOpenAIClientOSFamily(userAgent string) string {
	bucket, ok := ParseOpenAICodexPlatformBucket(userAgent)
	if !ok || bucket == "" {
		return ""
	}
	family, _, _ := strings.Cut(bucket, "|")
	return NormalizeClientOSFamily(family)
}

func parseClientOSRoutingModeValue(raw any) (string, error) {
	if raw == nil {
		return ClientOSRoutingModeOff, nil
	}
	s, ok := raw.(string)
	if !ok {
		return "", ErrInvalidClientOSRoutingMode
	}
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", ClientOSRoutingModeOff:
		return ClientOSRoutingModeOff, nil
	case ClientOSRoutingModePrefer:
		return ClientOSRoutingModePrefer, nil
	case ClientOSRoutingModeStrict:
		return ClientOSRoutingModeStrict, nil
	default:
		return "", ErrInvalidClientOSRoutingMode
	}
}

func parseClientOSRoutingTargetsValue(raw any) ([]string, error) {
	if raw == nil {
		return nil, nil
	}
	seen := make(map[string]struct{}, 3)
	addItem := func(item string) error {
		norm := NormalizeClientOSFamily(item)
		if norm == "" {
			return ErrInvalidClientOSRoutingTargets
		}
		seen[norm] = struct{}{}
		return nil
	}

	switch typed := raw.(type) {
	case []string:
		for _, item := range typed {
			if err := addItem(item); err != nil {
				return nil, err
			}
		}
	case []any:
		for _, elem := range typed {
			item, ok := elem.(string)
			if !ok {
				return nil, ErrInvalidClientOSRoutingTargets
			}
			if err := addItem(item); err != nil {
				return nil, err
			}
		}
	default:
		return nil, ErrInvalidClientOSRoutingTargets
	}

	if len(seen) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(seen))
	for _, family := range clientOSCanonicalOrder {
		if _, ok := seen[family]; ok {
			out = append(out, family)
		}
	}
	return out, nil
}

// ValidateClientOSRoutingExtraPatch validates individual client_os_routing keys
// present in an extra patch (suitable before merging into an existing account).
func ValidateClientOSRoutingExtraPatch(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	if rawMode, hasMode := extra[ClientOSRoutingModeKey]; hasMode {
		if _, err := parseClientOSRoutingModeValue(rawMode); err != nil {
			return err
		}
	}
	if rawTargets, hasTargets := extra[ClientOSRoutingTargetsKey]; hasTargets {
		if _, err := parseClientOSRoutingTargetsValue(rawTargets); err != nil {
			return err
		}
	}
	return nil
}

// ValidateClientOSRoutingExtra validates a complete account.extra map for client OS routing.
func ValidateClientOSRoutingExtra(extra map[string]any) error {
	if len(extra) == 0 {
		return nil
	}
	rawMode, hasMode := extra[ClientOSRoutingModeKey]
	rawTargets, hasTargets := extra[ClientOSRoutingTargetsKey]
	mode, err := parseClientOSRoutingModeValue(rawMode)
	if err != nil {
		return err
	}
	targets, err := parseClientOSRoutingTargetsValue(rawTargets)
	if err != nil {
		return err
	}
	if mode == ClientOSRoutingModeOff {
		// Reject setting non-empty targets when mode was omitted altogether.
		if !hasMode && hasTargets && len(targets) > 0 {
			return ErrInvalidClientOSRoutingMode
		}
		return nil
	}
	if len(targets) == 0 {
		return ErrInvalidClientOSRoutingTargets
	}
	return nil
}

// NormalizeClientOSRoutingExtra validates and normalizes client OS routing keys in place.
// Off/empty mode deletes both keys so account.extra stays clean and rollback-safe.
func NormalizeClientOSRoutingExtra(extra map[string]any) error {
	if err := ValidateClientOSRoutingExtra(extra); err != nil {
		return err
	}
	if len(extra) == 0 {
		return nil
	}
	_, hasMode := extra[ClientOSRoutingModeKey]
	_, hasTargets := extra[ClientOSRoutingTargetsKey]
	if !hasMode && !hasTargets {
		return nil
	}
	mode, _ := parseClientOSRoutingModeValue(extra[ClientOSRoutingModeKey])
	if mode == ClientOSRoutingModeOff {
		delete(extra, ClientOSRoutingModeKey)
		delete(extra, ClientOSRoutingTargetsKey)
		return nil
	}
	targets, _ := parseClientOSRoutingTargetsValue(extra[ClientOSRoutingTargetsKey])
	extra[ClientOSRoutingModeKey] = mode
	extra[ClientOSRoutingTargetsKey] = targets
	return nil
}

func isClearClientOSRoutingPatch(extra map[string]any) bool {
	if len(extra) == 0 {
		return false
	}
	rawMode, hasMode := extra[ClientOSRoutingModeKey]
	if !hasMode {
		return false
	}
	mode, err := parseClientOSRoutingModeValue(rawMode)
	return err == nil && mode == ClientOSRoutingModeOff
}

func hasClientOSRoutingPatchKeys(extra map[string]any) bool {
	if len(extra) == 0 {
		return false
	}
	_, hasMode := extra[ClientOSRoutingModeKey]
	_, hasTargets := extra[ClientOSRoutingTargetsKey]
	return hasMode || hasTargets
}

func validateClientOSRoutingForAccount(account *Account) error {
	if account == nil || len(account.Extra) == 0 {
		return nil
	}
	if err := ValidateClientOSRoutingExtra(account.Extra); err != nil {
		return err
	}
	mode, _ := parseClientOSRoutingModeValue(account.Extra[ClientOSRoutingModeKey])
	if mode == ClientOSRoutingModeOff {
		return nil
	}
	if !account.SupportsClientOSRouting() {
		return ErrUnsupportedClientOSRoutingAccount
	}
	return nil
}

// filterByMinClientOSAffinityAndPriority filters accounts to the best
// (ClientOSAffinityTier, Priority) pair for clientOS.
func filterByMinClientOSAffinityAndPriority(accounts []accountWithLoad, clientOS string) []accountWithLoad {
	if len(accounts) == 0 {
		return accounts
	}
	bestTier := accounts[0].account.ClientOSAffinityTier(clientOS)
	bestPriority := accounts[0].account.Priority
	for _, item := range accounts[1:] {
		tier := item.account.ClientOSAffinityTier(clientOS)
		if tier < bestTier || (tier == bestTier && item.account.Priority < bestPriority) {
			bestTier = tier
			bestPriority = item.account.Priority
		}
	}
	result := make([]accountWithLoad, 0, len(accounts))
	for _, item := range accounts {
		if item.account.ClientOSAffinityTier(clientOS) == bestTier && item.account.Priority == bestPriority {
			result = append(result, item)
		}
	}
	return result
}

func sortAccountsByClientOSAffinityAndPriority(accounts []*Account, clientOS string, desc bool) {
	sort.SliceStable(accounts, func(i, j int) bool {
		ti := accounts[i].ClientOSAffinityTier(clientOS)
		tj := accounts[j].ClientOSAffinityTier(clientOS)
		if ti != tj {
			return ti < tj
		}
		if desc {
			return accounts[i].Priority > accounts[j].Priority
		}
		return accounts[i].Priority < accounts[j].Priority
	})
}

func shuffleWithinClientOSAffinityAndPriority(accounts []*Account, clientOS string) {
	if len(accounts) <= 1 {
		return
	}
	for i := 0; i < len(accounts); {
		j := i + 1
		tier := accounts[i].ClientOSAffinityTier(clientOS)
		priority := accounts[i].Priority
		for j < len(accounts) && accounts[j].ClientOSAffinityTier(clientOS) == tier && accounts[j].Priority == priority {
			j++
		}
		if j-i > 1 {
			group := accounts[i:j]
			rand.Shuffle(len(group), func(a, b int) {
				group[a], group[b] = group[b], group[a]
			})
		}
		i = j
	}
}

func sortAndShuffleAccountsWithLoadByClientOS(accounts []accountWithLoad, clientOS string) {
	if len(accounts) <= 1 {
		return
	}
	sort.SliceStable(accounts, func(i, j int) bool {
		a, b := accounts[i], accounts[j]
		ti := a.account.ClientOSAffinityTier(clientOS)
		tj := b.account.ClientOSAffinityTier(clientOS)
		if ti != tj {
			return ti < tj
		}
		if a.account.Priority != b.account.Priority {
			return a.account.Priority < b.account.Priority
		}
		return a.loadInfo.LoadRate < b.loadInfo.LoadRate
	})
	for i := 0; i < len(accounts); {
		j := i + 1
		tier := accounts[i].account.ClientOSAffinityTier(clientOS)
		for j < len(accounts) &&
			accounts[j].account.ClientOSAffinityTier(clientOS) == tier &&
			samePriorityAndLoadGroup(accounts[i], accounts[j]) {
			j++
		}
		if j-i > 1 {
			group := accounts[i:j]
			rand.Shuffle(len(group), func(a, b int) {
				group[a], group[b] = group[b], group[a]
			})
		}
		i = j
	}
}
