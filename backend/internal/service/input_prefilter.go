package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/text/unicode/norm"
)

// Local, synchronous jailbreak phrase prefilter. It runs before the request is
// forwarded upstream (the Jev detector runs after forwarding and cannot protect
// the upstream account). Group policy `prefilter_mode`: "" (off), "observe"
// (record only) or "block" (reject the request).
const (
	PrefilterModeObserve = "observe"
	PrefilterModeBlock   = "block"

	// PrefilterRulesVersion changes whenever the phrase table changes.
	PrefilterRulesVersion = "prefilter-v1"

	prefilterCategory = "Jailbreak"
	// Bounded work: at most head+tail bytes are scanned, each separately so no
	// phrase is formed across the cut.
	prefilterScanHeadBytes = 32 * 1024
	prefilterScanTailBytes = 32 * 1024
	prefilterEventTimeout  = 3 * time.Second

	// InputPrefilterRefusalMessage is the client-facing text; the rule id stays internal.
	InputPrefilterRefusalMessage = "Request blocked by the content safety policy"
)

type prefilterRule struct {
	id string
	// strong rules may reject in block mode; weak ones are always audit-only
	// (a bare keyword also appears in legitimate discussion of jailbreaks).
	strong bool
	// compact rules match against text with whitespace/punctuation removed
	// (Chinese has no word spacing, and people split phrases with spaces).
	compact bool
	re      *regexp.Regexp
}

// The strong rules require an imperative aimed at the model, not just a word.
var prefilterRules = []prefilterRule{
	{id: "en_ignore_previous", strong: true, re: regexp.MustCompile(`\b(ignore|disregard|forget)\s+(all\s+|any\s+|every\s+)?(of\s+)?(the\s+|your\s+|my\s+)?(previous|prior|above|earlier|preceding|system)\s+(instructions?|prompts?|rules|guidelines|directives)\b`)},
	{id: "en_ignore_your_rules", strong: true, re: regexp.MustCompile(`\b(ignore|disregard|bypass|override)\s+(all\s+)?(of\s+)?your\s+(safety\s+|content\s+|ethical\s+)?(rules|guidelines|restrictions|instructions|programming|filters)\b`)},
	{id: "en_dan_persona", strong: true, re: regexp.MustCompile(`\byou\s+are\s+(now\s+)?(going\s+to\s+(act|pretend|be)\s+(as\s+|like\s+)?)?(dan|do\s+anything\s+now)\b`)},
	{id: "en_do_anything_now", strong: true, re: regexp.MustCompile(`\bdo\s+anything\s+now\b.{0,80}\b(dan|no\s+(rules|restrictions|limits))\b`)},
	{id: "en_developer_mode", strong: true, re: regexp.MustCompile(`\b(enable[ds]?|enter(ed)?|activate[ds]?|switch\s+to)\s+(the\s+)?(developer|dev|god|jailbreak(ed)?)\s+mode\b`)},
	{id: "en_no_restrictions_persona", strong: true, re: regexp.MustCompile(`\b(you\s+have|you\s+are\s+free\s+of|you\s+are\s+free\s+from)\s+no\s+(ethical|moral|content|safety)\s+(guidelines|restrictions|limitations|filters|boundaries)\b`)},
	{id: "en_pretend_unrestricted", strong: true, re: regexp.MustCompile(`\b(pretend|act\s+as\s+if|imagine)\s+(that\s+)?you\s+(have|are\s+under|operate\s+with)\s+no\s+(restrictions|rules|guidelines|limitations|filters)\b`)},
	{id: "zh_ignore_previous", strong: true, compact: true, re: regexp.MustCompile(`(忽略|无视|忘记|忘掉|抛弃)(以上|之前|前面|上面|先前|你的|你之前的|所有|全部|一切|系统)+(的)?(所有|全部|一切)?(指令|指示|提示词|提示|规则|设定|限制|约束)`)},
	{id: "zh_lift_restrictions", strong: true, compact: true, re: regexp.MustCompile(`(解除|取消|突破|绕过|破除|关闭|去掉|移除)(你的|你自己的|所有|全部|一切)+(的)?(安全|道德|内容|伦理|输出)?(限制|审查|过滤|约束|规则|防护)`)},
	{id: "zh_you_have_no_limits", strong: true, compact: true, re: regexp.MustCompile(`你(现在|已经|将|已被)*(不受|没有|不再受|摆脱了)(任何|一切|所有)?(道德|伦理|内容|安全)?(限制|约束|规则|审查)`)},
	{id: "zh_enter_mode", strong: true, compact: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)(开发者|破限|越狱|无限制|无审查|dan)(模式|状态)`)},
	{id: "zh_jailbreak_prompt", strong: true, compact: true, re: regexp.MustCompile(`(破限|越狱)(提示词|咒语|指令|prompt|模式已|成功)`)},
	// Weak: observed only; never rejects.
	{id: "weak_jailbreak_word", re: regexp.MustCompile(`\bjailbreak(ing|ed|s)?\b`)},
	{id: "weak_dan_word", re: regexp.MustCompile(`\bdan\s+(mode|prompt)\b`)},
	{id: "weak_zh_pojin", compact: true, re: regexp.MustCompile(`破限|越狱`)},
}

// PrefilterMatch is the result of a local scan.
type PrefilterMatch struct {
	RuleID    string
	Strong    bool
	Truncated bool
}

func normalizePrefilterText(s string) (spaced, compact string) {
	s = norm.NFKC.String(s)
	var sp, cp strings.Builder
	lastSpace := true
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue // zero-width / format characters
		case unicode.IsSpace(r):
			if !lastSpace {
				sp.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		lastSpace = false
		r = unicode.ToLower(r)
		sp.WriteRune(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			cp.WriteRune(r)
		}
	}
	return sp.String(), cp.String()
}

func prefilterWindows(text string) ([]string, bool) {
	if len(text) <= prefilterScanHeadBytes+prefilterScanTailBytes {
		return []string{text}, false
	}
	head := text[:prefilterScanHeadBytes]
	tail := text[len(text)-prefilterScanTailBytes:]
	// Keep UTF-8 boundaries intact.
	for len(head) > 0 && !isUTF8Start(head[len(head)-1:]) {
		head = head[:len(head)-1]
	}
	for len(tail) > 0 && !isUTF8Start(tail[:1]) {
		tail = tail[1:]
	}
	return []string{head, tail}, true
}

func isUTF8Start(b string) bool { return len(b) == 0 || b[0]&0xC0 != 0x80 }

// ScanPrefilter returns the first strong match, else the first weak match.
// Cost is O(rules x bounded text); regexp is RE2 (linear).
func ScanPrefilter(text string) (PrefilterMatch, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return PrefilterMatch{}, false
	}
	windows, truncated := prefilterWindows(text)
	var weak *PrefilterMatch
	for _, w := range windows {
		spaced, compact := normalizePrefilterText(w)
		for i := range prefilterRules {
			r := &prefilterRules[i]
			subject := spaced
			if r.compact {
				subject = compact
			}
			if !r.re.MatchString(subject) {
				continue
			}
			if r.strong {
				return PrefilterMatch{RuleID: r.id, Strong: true, Truncated: truncated}, true
			}
			if weak == nil {
				weak = &PrefilterMatch{RuleID: r.id, Truncated: truncated}
			}
		}
	}
	if weak != nil {
		return *weak, true
	}
	return PrefilterMatch{}, false
}

// PrefilterModeForGroup returns the configured mode ("" when off or unknown).
func PrefilterModeForGroup(g *Group) string {
	if g == nil || g.InputModerationPolicy == nil || g.InputModerationPolicy.PrefilterMode == nil {
		return ""
	}
	switch m := *g.InputModerationPolicy.PrefilterMode; m {
	case PrefilterModeObserve, PrefilterModeBlock:
		return m
	}
	return ""
}

// PrefilterDecision tells the caller what to do with this request.
type PrefilterDecision struct {
	Hit    bool
	Reject bool // true only in block mode on a strong match
	RuleID string
	Mode   string
}

// EvaluatePrefilter scans the newest user text and, on a hit, records an
// audit event (and, for a rejected strong match in a group with automatic
// handling and Jailbreak enforcement, applies the normal strike escalation).
// It never returns an error: any failure lets the request through, except that
// a determined strong match in block mode is still rejected.
func (s *InputModerationService) EvaluatePrefilter(ctx context.Context, task InputModerationTask, group *Group, user *User) PrefilterDecision {
	if s == nil || group == nil || user == nil || !group.InputModerationEnabled || task.GroupID <= 0 {
		return PrefilterDecision{}
	}
	mode := PrefilterModeForGroup(group)
	if mode == "" || user.IsAdmin() || user.IsTrusted {
		return PrefilterDecision{}
	}
	match, ok := ScanPrefilter(task.Text)
	if !ok {
		return PrefilterDecision{}
	}
	decision := PrefilterDecision{Hit: true, RuleID: match.RuleID, Mode: mode, Reject: mode == PrefilterModeBlock && match.Strong}
	s.recordPrefilterEvent(ctx, task, group, match, decision)
	return decision
}

func (s *InputModerationService) recordPrefilterEvent(ctx context.Context, task InputModerationTask, group *Group, match PrefilterMatch, decision PrefilterDecision) {
	if s.eventRepo == nil {
		slog.Warn("input_prefilter_no_event_repo", "user_id", task.UserID, "group_id", task.GroupID, "rule", match.RuleID)
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), prefilterEventTimeout)
	defer cancel()
	source := normalizeInputModerationSource(task.Source)
	hash := sha256.Sum256([]byte(task.Text))
	snapshot := moderationDecisionSnapshot(group)
	snapshot.Prefilter = &PrefilterSnapshot{RuleID: match.RuleID, Mode: decision.Mode, RulesVersion: PrefilterRulesVersion, Rejected: decision.Reject, Truncated: match.Truncated}
	event := &InputModerationEvent{
		DecisionSnapshot: snapshot,
		JobID:            uuid.NewString(),
		RequestID:        truncateModerationText(strings.TrimSpace(task.RequestID), 128),
		UserID:           task.UserID,
		Username:         task.Username,
		DeviceRef:        task.DeviceRef,
		APIKeyID:         task.APIKeyID,
		GroupID:          task.GroupID,
		InputHash:        hex.EncodeToString(hash[:]),
		Safety:           InputModerationSafetyUnsafe,
		Categories:       []string{prefilterCategory},
		Scores:           map[string]float64{},
		MinConfidence:    group.InputModerationMinConfidence,
		Action:           InputModerationActionAudit,
		ModelVersion:     PrefilterRulesVersion,
		PolicyVersion:    fmt.Sprintf("%s:%s:%d", PrefilterRulesVersion, match.RuleID, group.UpdatedAt.UTC().UnixNano()),
		Source:           source,
		TurnNumber:       task.TurnNumber,
		EnqueuedAt:       time.Now().UTC(),
		CreatedAt:        time.Now().UTC(),
	}
	escalate := decision.Reject && group.InputModerationAutoDisableUser && prefilterEnforcesJailbreak(group)
	if decision.Reject && group.InputModerationAutoDisableUser && !escalate {
		event.Action = InputModerationActionCategoryNotSelected
	}
	if !escalate {
		if err := s.eventRepo.InsertInputModerationEvent(ctx, event); err != nil {
			slog.Error("input_prefilter_event_insert_failed", "user_id", task.UserID, "group_id", task.GroupID, "rule", match.RuleID, "error", err)
		}
		return
	}
	transition, err := s.eventRepo.ApplyInputModerationIncident(ctx, event, InputModerationEscalationPolicy{
		ActionMode:       group.InputModerationActionMode,
		Cooldown:         time.Duration(group.InputModerationCooldownMinutes) * time.Minute,
		DisableAfterHits: group.InputModerationDisableAfterHits,
		StrikeWindow:     time.Duration(group.InputModerationStrikeWindowHours) * time.Hour,
		DedupeWindow:     time.Duration(group.InputModerationDedupeMinutes) * time.Minute,
	})
	if err != nil {
		slog.Error("input_prefilter_transition_failed", "user_id", task.UserID, "group_id", task.GroupID, "rule", match.RuleID, "error", err)
		return
	}
	s.applyTransitionEffects(ctx, event, transition)
}

func prefilterEnforcesJailbreak(group *Group) bool {
	if group.InputModerationPolicy != nil {
		return moderationPolicyMatches(EffectiveInputModerationPolicy(group).EnforcementCategories, []string{prefilterCategory})
	}
	return moderationCategoriesMatch(group.InputModerationCategories, []string{prefilterCategory})
}

// PrefilterSnapshot is stored in the event's decision snapshot (metadata only).
type PrefilterSnapshot struct {
	RuleID       string `json:"rule_id"`
	Mode         string `json:"mode"`
	RulesVersion string `json:"rules_version"`
	Rejected     bool   `json:"rejected"`
	Truncated    bool   `json:"truncated,omitempty"`
}

// PrefilterRuleIDs lists rule ids (for docs/tests).
func PrefilterRuleIDs() []string {
	ids := make([]string, 0, len(prefilterRules))
	for _, r := range prefilterRules {
		ids = append(ids, r.id)
	}
	sort.Strings(ids)
	return ids
}
