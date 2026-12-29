package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// stickyOwnershipCache fences selection and success across Gateway processes.
// The owner is a reservation, not a confirmed successful sticky binding.
type stickyOwnershipCache interface {
	GetStickyOwnership(context.Context, int64, string) (string, error)
	ClaimStickyOwnership(context.Context, int64, string, string, string, int64, time.Duration) (bool, error)
	ConfirmStickyOwnership(context.Context, int64, string, string, int64, time.Duration) (bool, error)
	RenewStickyOwnership(context.Context, int64, string, string, time.Duration) (bool, error)
}

type stickyOwnershipContextKey struct{}
type stickyOwnershipSelectionKey struct{}
type stickyNoRebindContextKey struct{}

type stickyNoRebindPolicy struct {
	enabled         bool
	lockedAccountID int64
}

// ErrLongSessionBoundAccountUnavailable is returned when a group forbids
// cross-account failover for multi-turn sessions and the bound account cannot
// serve the request.
var ErrLongSessionBoundAccountUnavailable = errors.New("bound account unavailable for long session")

// WithNoStickyRebindPolicy enables no-sticky-rebind protection even when
// lockedAccountID is initially 0, so any live ownership or sticky binding
// discovered during selection becomes the locked account.
func WithNoStickyRebindPolicy(ctx context.Context, lockedAccountID int64) context.Context {
	return context.WithValue(ctx, stickyNoRebindContextKey{}, stickyNoRebindPolicy{
		enabled:         true,
		lockedAccountID: lockedAccountID,
	})
}

// WithNoStickyRebind forbids SelectAccountWithLoadAwareness from switching a
// session that already has a bound account to a different account (and from
// overwriting its sticky binding).
func WithNoStickyRebind(ctx context.Context, boundAccountID int64) context.Context {
	if boundAccountID <= 0 {
		return ctx
	}
	return WithNoStickyRebindPolicy(ctx, boundAccountID)
}

func noStickyRebindPolicyFromContext(ctx context.Context) stickyNoRebindPolicy {
	p, _ := ctx.Value(stickyNoRebindContextKey{}).(stickyNoRebindPolicy)
	return p
}

func noStickyRebindEnabled(ctx context.Context) bool {
	return noStickyRebindPolicyFromContext(ctx).enabled
}

func noStickyRebindAccountID(ctx context.Context) int64 {
	return noStickyRebindPolicyFromContext(ctx).lockedAccountID
}

func rejectStickyRebind(result *AccountSelectionResult, boundID int64) (*AccountSelectionResult, error) {
	if result != nil && result.Account != nil && boundID > 0 && result.Account.ID != boundID {
		if result.Acquired && result.ReleaseFunc != nil {
			result.ReleaseFunc()
		}
		return nil, ErrLongSessionBoundAccountUnavailable
	}
	return result, nil
}

func WithStickyOwnership(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, stickyOwnershipContextKey{}, token)
}
func stickyOwnershipFromContext(ctx context.Context) string {
	token, _ := ctx.Value(stickyOwnershipContextKey{}).(string)
	return token
}
func stickyOwnershipSelection(ctx context.Context) bool {
	active, _ := ctx.Value(stickyOwnershipSelectionKey{}).(bool)
	return active
}

func (s *GatewayService) SelectAccountWithLoadAwareness(ctx context.Context, groupID *int64, sessionHash, model string, excluded map[int64]struct{}, metadata string) (*AccountSelectionResult, error) {
	noRebindPolicy := noStickyRebindPolicyFromContext(ctx)
	noRebindID := noRebindPolicy.lockedAccountID
	cache, ok := s.cache.(stickyOwnershipCache)
	if !ok || sessionHash == "" || !IsClaudeCodeClient(ctx) {
		result, err := s.selectAccountWithMarketRetry(ctx, groupID, sessionHash, model, excluded, metadata)
		if err != nil {
			return nil, err
		}
		return rejectStickyRebind(result, noRebindID)
	}
	// Resolve restriction routing before accessing the ownership key.
	group, resolvedGroupID, err := s.checkClaudeCodeRestriction(ctx, groupID)
	if err != nil {
		return nil, err
	}
	if group != nil && group.Platform != PlatformAnthropic {
		return s.selectAccountWithMarketRetry(ctx, resolvedGroupID, sessionHash, model, excluded, metadata)
	}
	groupID = resolvedGroupID
	ctx = s.withGroupContext(ctx, group)
	for attempt := 0; attempt < 3; attempt++ {
		previous, err := cache.GetStickyOwnership(ctx, derefGroupID(groupID), sessionHash)
		if err != nil {
			return nil, fmt.Errorf("read session ownership: %w", err)
		}
		ownerID := int64(0)
		if previous != "" {
			ownerID, err = strconv.ParseInt(strings.SplitN(previous, ":", 2)[0], 10, 64)
			if err != nil || ownerID <= 0 {
				return nil, errors.New("invalid session ownership")
			}
		}
		// Ignore the handler's earlier prefetch: another request may have migrated.
		selectionCtx := WithPrefetchedStickySession(ctx, ownerID, derefGroupID(groupID), false)
		selectionCtx = context.WithValue(selectionCtx, stickyOwnershipSelectionKey{}, true)
		// Free pricing: a session's ask baseline is valid only within this
		// ownership generation.
		selectionCtx = withStickyOwnershipCurrent(selectionCtx, previous)
		effectiveBound := noRebindID
		if noRebindPolicy.enabled && ownerID > 0 {
			effectiveBound = ownerID
		}
		if effectiveBound > 0 {
			selectionCtx = WithNoStickyRebind(selectionCtx, effectiveBound)
		} else if noRebindPolicy.enabled {
			selectionCtx = WithNoStickyRebindPolicy(selectionCtx, 0)
		}
		result, err := s.selectAccountWithMarketRetry(selectionCtx, groupID, sessionHash, model, excluded, metadata)
		if err != nil {
			return nil, err
		}
		if effectiveBound > 0 {
			if _, rebindErr := rejectStickyRebind(result, effectiveBound); rebindErr != nil {
				return nil, rebindErr
			}
		}
		if !s.accountUsesSuccessOnlyStickyForAccount(ctx, result.Account) {
			s.setStickySessionAccount(ctx, groupID, sessionHash, result.Account.ID, ownerID)
			return result, nil
		}
		token := previous
		if ownerID != result.Account.ID {
			token = fmt.Sprintf("%d:%s", result.Account.ID, uuid.NewString())
		}
		claimed, err := cache.ClaimStickyOwnership(ctx, derefGroupID(groupID), sessionHash, previous, token, result.Account.ID, pendingStickySessionTTL)
		if err == nil && claimed {
			result.StickyOwnership = token
			return result, nil
		}
		if result.Acquired && result.ReleaseFunc != nil {
			result.ReleaseFunc()
		}
		if err != nil {
			return nil, fmt.Errorf("reserve session ownership: %w", err)
		}
	}
	return nil, errors.New("session ownership changed; retry request")
}

// KeepStickyOwnership reserves the same generation while waiting or streaming.
// It cannot revive an expired owner or extend a superseded generation.
func (s *GatewayService) KeepStickyOwnership(ctx context.Context, groupID *int64, session, token string) func() {
	cache, ok := s.cache.(stickyOwnershipCache)
	if !ok || token == "" {
		return func() {}
	}
	leaseCtx, cancel := context.WithCancel(ctx)
	go func() {
		ticker := time.NewTicker(pendingStickySessionTTL / 4)
		defer ticker.Stop()
		for {
			select {
			case <-leaseCtx.Done():
				return
			case <-ticker.C:
				renewed, err := cache.RenewStickyOwnership(leaseCtx, derefGroupID(groupID), session, token, pendingStickySessionTTL)
				if err == nil && !renewed {
					return
				}
			}
		}
	}()
	return cancel
}

// StickyOwnershipCurrent prevents a request that waited through a migration
// from starting a new upstream request on the superseded account.
func (s *GatewayService) StickyOwnershipCurrent(ctx context.Context, groupID *int64, session, token string) (bool, error) {
	if token == "" {
		return true, nil
	}
	cache, ok := s.cache.(stickyOwnershipCache)
	if !ok {
		return false, errors.New("sticky ownership cache unavailable")
	}
	current, err := cache.GetStickyOwnership(ctx, derefGroupID(groupID), session)
	return current == token, err
}
