package service

import (
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
)

// SelectAccountForNativeCodexRequest routes a provider-issued turn token to
// its owner before ordinary session stickiness can pick a different account.
// It does not edit headers or payloads. Unknown state is still checked by the
// selected OAuth forwarder; API-key traffic keeps its existing behavior.
func (s *OpenAIGatewayService) SelectAccountForNativeCodexRequest(
	c *gin.Context, groupID *int64, userID int64, previousResponseID, sessionHash, requestedModel string,
	excludedIDs map[int64]struct{}, requiredTransport OpenAIUpstreamTransport, payload []byte,
) (*AccountSelectionResult, OpenAIAccountScheduleDecision, error) {
	ctx := c.Request.Context()
	state := c.GetHeader(openAIWSTurnStateHeader)
	if state == "" {
		value := gjson.GetBytes(payload, "client_metadata.x-codex-turn-state")
		if value.Type == gjson.String {
			state = value.String()
		}
	}
	if state == "" {
		return s.SelectAccountWithSchedulerForUser(ctx, groupID, userID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport)
	}
	owner, source, err := lookupOpenAINativeTurnState(ctx, s.getOpenAIWSStateStore(), userID, state)
	if err != nil {
		return nil, OpenAIAccountScheduleDecision{}, err
	}
	if owner <= 0 {
		return s.SelectAccountWithSchedulerForUser(ctx, groupID, userID, previousResponseID, sessionHash, requestedModel, excludedIDs, requiredTransport)
	}
	decision := OpenAIAccountScheduleDecision{Layer: "turn_state", SelectedAccountID: owner}
	if previousResponseID != "" {
		previousOwner, lookupErr := s.OpenAIContinuationAccountID(ctx, userID, previousResponseID)
		if lookupErr != nil {
			return nil, decision, lookupErr
		}
		if previousOwner > 0 && previousOwner != owner {
			return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "response_owner_conflict", source)
		}
	}
	if _, excluded := excludedIDs[owner]; excluded || !s.isOpenAIAccountCurrentlyInGroup(ctx, owner, groupID) {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "owner_excluded_or_outside_group", source)
	}
	account, err := s.getSchedulableAccount(ctx, owner)
	if err != nil || account == nil || !account.IsOpenAIOAuth() || !account.IsSchedulable() || shouldClearStickySession(account, requestedModel) {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "owner_unavailable", source)
	}
	if !account.AllowsClientOS(GetClientOSFamily(ctx)) {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "client_os_incompatible", source)
	}
	if !(&defaultOpenAIAccountScheduler{service: s}).isAccountTransportCompatible(account, requiredTransport) {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "transport_incompatible", source)
	}
	group := s.openAIMarketGroupFor(ctx, groupID)
	class, marketSel := s.classifyOpenAIMarketCandidate(ctx, account, group, requestedModel, true)
	if class == MarketClassExcluded {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "market_excluded", source)
	}
	if group != nil && group.IsMarketAsk() {
		capRate := marketAskCap(ctx)
		if capRate == nil || marketSel == nil || marketSel.Ask == nil || marketSel.Ask.GreaterThan(*capRate) {
			return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "market_ask_exceeds_cap", source)
		}
	}
	decision.SelectedAccountType = account.Type
	result, acquireErr := s.tryAcquireOpenAIAccountSlot(ctx, account, marketSel)
	if acquireErr == nil && result.Acquired {
		if strings.TrimSpace(sessionHash) != "" {
			_ = s.BindStickySessionForUser(ctx, groupID, userID, sessionHash, owner)
			s.TouchOpenAISession(ctx, account, sessionHash)
		}
		return &AccountSelectionResult{Account: account, Acquired: true, ReleaseFunc: result.ReleaseFunc, Market: marketSel}, decision, nil
	}
	if s.concurrencyService == nil {
		return nil, decision, rejectOpenAINativeTurnState(ctx, userID, owner, owner, state, "concurrency_service_missing", source)
	}
	cfg := s.schedulingConfig()
	maxConc := account.Concurrency
	if marketSel != nil {
		maxConc = marketSel.Concurrency
	}
	return &AccountSelectionResult{
		Account:                 account,
		SessionLimitSessionHash: strings.TrimSpace(sessionHash),
		Market:                  marketSel,
		WaitPlan: &AccountWaitPlan{
			AccountID: owner, MaxConcurrency: maxConc, Timeout: cfg.StickySessionWaitTimeout, MaxWaiting: cfg.StickySessionMaxWaiting, Market: marketSel,
		},
	}, decision, nil
}
