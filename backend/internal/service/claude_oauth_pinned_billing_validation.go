package service

import (
	"errors"
	"fmt"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/claudebilling"
	"github.com/tidwall/gjson"
)

var ErrClaudeOAuthPinnedBillingValidationFailed = errors.New("claude oauth pinned billing validation failed")

// pinnedBillingIssue is one reason of a failed pinned-mode check: zh is the
// original text (the unbranded message and, always, the error), en the
// customized site's message text.
type pinnedBillingIssue struct{ zh, en string }

// validatePinnedClaudeOAuthBillingWithResult returns the client message of a
// failed check (original Chinese text when brand is unbranded, English when
// customized); the returned error always carries the original reasons.
func validatePinnedClaudeOAuthBillingWithResult(brand ClientBrand, body []byte, requestedModel, userAgent string) (string, uint64, claudebilling.CCHInputMode, error) {
	clientVersion, observedSuffix := claudebilling.ExtractCCVersionFromBody(body)
	clientVersion = strings.TrimSpace(clientVersion)
	if clientVersion == "" {
		clientVersion = strings.TrimSpace(ExtractCLIVersion(userAgent))
	}
	if clientVersion == "" {
		clientVersion = "unknown"
	}

	modelID := strings.TrimSpace(requestedModel)
	if modelID == "" {
		modelID = strings.TrimSpace(gjson.GetBytes(body, "model").String())
	}
	if modelID == "" {
		modelID = "unknown"
	}

	fail := func(issues ...pinnedBillingIssue) (string, error) {
		zh := make([]string, 0, len(issues))
		en := make([]string, 0, len(issues))
		for _, issue := range issues {
			zh = append(zh, issue.zh)
			en = append(en, issue.en)
		}
		reason := strings.Join(zh, "; ")
		msg := fmt.Sprintf(
			"Claude OAuth pinned 模式要求使用原生 Claude Code 客户端（客户端版本=%s，请求模型=%s）：%s",
			clientVersion,
			modelID,
			reason,
		)
		if brand.Customized() {
			msg = fmt.Sprintf(
				"Claude OAuth pinned mode requires the official Claude Code client (client version=%s, model=%s): %s. Use the official Claude Code client; if it is already installed, %s and try again.",
				clientVersion,
				modelID,
				strings.Join(en, "; "),
				brand.setupStepEN(),
			)
		}
		return msg, fmt.Errorf("%w: %s", ErrClaudeOAuthPinnedBillingValidationFailed, reason)
	}
	failWithProfile := func(issues ...pinnedBillingIssue) (string, uint64, claudebilling.CCHInputMode, error) {
		msg, err := fail(issues...)
		return msg, 0, "", err
	}

	if observedSuffix == "" || clientVersion == "unknown" {
		return failWithProfile(pinnedBillingIssue{"x-anthropic-billing-header 中缺少或包含无效的 cc_version", "cc_version is missing or invalid in x-anthropic-billing-header"})
	}

	promptCandidates, err := claudebilling.CandidateUserTexts(body)
	if err != nil || len(promptCandidates) == 0 {
		return failWithProfile(pinnedBillingIssue{"无法提取首条用户消息文本，无法校验 cc_version", "the first user message text could not be read, so cc_version cannot be checked"})
	}
	suffixMatched, _ := claudebilling.MatchCCVersionSuffix(promptCandidates, clientVersion, observedSuffix)

	normalizedBody, cchMatch, err := claudebilling.NormalizeBodyForCCH(body)
	if err != nil {
		return failWithProfile(pinnedBillingIssue{"x-anthropic-billing-header 中缺少或包含无效的 cch", "cch is missing or invalid in x-anthropic-billing-header"})
	}
	if cchMatch.Value == "00000" {
		return failWithProfile(pinnedBillingIssue{"检测到 cch=00000；pinned 模式不接受此类请求，请使用原生 Claude Code 客户端", "cch=00000 was sent, which pinned mode does not accept"})
	}
	cchCandidates := claudebilling.ComputeCCHCandidates(normalizedBody)
	matchedCandidate, cchMatched := claudebilling.SelectCCHCandidateForMatch(cchCandidates, cchMatch.Value, clientVersion)

	issues := make([]pinnedBillingIssue, 0, 2)
	if !suffixMatched {
		issues = append(issues, pinnedBillingIssue{
			zh: fmt.Sprintf("cc_version suffix 不匹配（观测=%s.%s，无候选 prompt 能复现）", clientVersion, observedSuffix),
			en: fmt.Sprintf("cc_version suffix mismatch (observed=%s.%s, no candidate prompt reproduces it)", clientVersion, observedSuffix),
		})
	}
	if !cchMatched {
		parts := make([]string, 0, len(cchCandidates))
		for _, cand := range cchCandidates {
			parts = append(parts, fmt.Sprintf("0x%016x/%s=%s", cand.Seed, cand.Mode, cand.Value))
		}
		issues = append(issues, pinnedBillingIssue{
			zh: fmt.Sprintf("cch 不匹配（观测=%s，期望任一=%s）", cchMatch.Value, strings.Join(parts, "/")),
			en: fmt.Sprintf("cch mismatch (observed=%s, expected one of=%s)", cchMatch.Value, strings.Join(parts, "/")),
		})
	}
	if len(issues) > 0 {
		return failWithProfile(issues...)
	}

	return "", matchedCandidate.Seed, matchedCandidate.Mode, nil
}
