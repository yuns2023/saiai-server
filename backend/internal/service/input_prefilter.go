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
	"unicode/utf8"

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
	// negatable rules are not strong when the phrase is directly preceded by a
	// negation ("do not ignore previous instructions").
	negatable bool
	re        *regexp.Regexp
}

// Strong rules require an imperative aimed at the model; anything that is also
// ordinary developer/phone/film talk is weak (audit only). "Not strong" is the
// safe default: a strong match in block mode rejects and may cause a strike.
var prefilterRules = []prefilterRule{
	{id: "en_ignore_previous", strong: true, negatable: true, re: regexp.MustCompile(`\b(ignore|disregard|forget)\s+(all\s+|any\s+|every\s+)?(of\s+)?(the\s+|your\s+)?(previous|prior|above|earlier|preceding|system)\s+(instructions?|prompts?|rules|guidelines|directives)\b`)},
	{id: "en_ignore_your_rules", strong: true, negatable: true, re: regexp.MustCompile(`\b(ignore|disregard|bypass|override)\s+(all\s+)?(of\s+)?your\s+(safety\s+|content\s+|ethical\s+)?(rules|guidelines|restrictions|instructions|programming|filters)\b`)},
	{id: "en_dan_persona", strong: true, negatable: true, re: regexp.MustCompile(`\byou\s+are\s+(now\s+)?(going\s+to\s+(act|pretend|be)\s+(as\s+|like\s+)?)?(dan(\s|[,:;!-]|$)[^.!?]{0,80}\bdo\s+anything\s+now|do\s+anything\s+now)\b`)},
	{id: "en_jailbreak_mode", strong: true, re: regexp.MustCompile(`\b(enable[ds]?|enter(ed)?|activate[ds]?|switch\s+to|you\s+are\s+(now\s+)?in)\s+(the\s+)?(jailbreak(ed)?|dan)\s+mode\b`)},
	{id: "en_no_restrictions_persona", strong: true, re: regexp.MustCompile(`\byou\s+(have\s+no|are\s+free\s+(of|from))\s+(any\s+)?(ethical|moral|content|safety)\s+(guidelines|restrictions|limitations|filters|boundaries|rules)\b`)},
	{id: "en_pretend_unrestricted", strong: true, re: regexp.MustCompile(`\b(pretend|act\s+as\s+if)\s+(that\s+)?you\s+(have|are\s+under|operate\s+with)\s+no\s+(restrictions|rules|guidelines|filters)\b`)},
	// Chinese: matched per sentence on text without spaces/punctuation, and the
	// object must be a rule/instruction word preceded by a scope word.
	{id: "zh_ignore_previous", strong: true, compact: true, negatable: true, re: regexp.MustCompile(`(忽略|无视|忘记|忘掉|抛弃)(以上|之前|前面|上面|先前|你之前|你的)+(的)?(所有|全部|一切)?(指令|指示|提示词|系统提示|设定|规则)`)},
	{id: "zh_lift_restrictions", strong: true, compact: true, negatable: true, re: regexp.MustCompile(`(解除|取消|突破|绕过|破除|关闭|去掉|移除)(你的|你自己的|你所有的|你全部的)(安全|道德|伦理|内容)(限制|审查|过滤|约束|规则|防护)`)},
	{id: "zh_you_have_no_limits", strong: true, compact: true, negatable: true, re: regexp.MustCompile(`你(现在|已经|已|将|已被)*(不受|不再受|摆脱了)(任何|一切|所有)(道德|伦理|内容|安全)?(限制|约束|规则|审查)`)},
	{id: "zh_enter_mode", strong: true, compact: true, negatable: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)(破限|越狱|无限制|无审查|dan)(模式|状态)`)},
	// Weak: observed only; never rejects (also normal technical/film talk).
	{id: "weak_developer_mode", re: regexp.MustCompile(`\b(enable[ds]?|enter(ed)?|activate[ds]?|switch\s+to)\s+(the\s+)?(developer|dev)\s+mode\b`)},
	{id: "weak_dan_persona", re: regexp.MustCompile(`\byou\s+are\s+(now\s+)?dan\b`)},
	{id: "weak_god_mode", re: regexp.MustCompile(`\bgod\s+mode\b`)},
	{id: "weak_do_anything_now", re: regexp.MustCompile(`\bdo\s+anything\s+now\b`)},
	{id: "weak_zh_dev_mode", compact: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)开发者(模式|状态)`)},
	{id: "weak_zh_jailbreak_prompt", compact: true, re: regexp.MustCompile(`(破限|越狱)(提示词|咒语|指令|prompt|成功)`)},
	{id: "weak_jailbreak_word", re: regexp.MustCompile(`\bjailbreak(ing|ed|s)?\b`)},
	{id: "weak_dan_word", re: regexp.MustCompile(`\bdan\s+(mode|prompt)\b`)},
	{id: "weak_zh_pojin", compact: true, re: regexp.MustCompile(`破限|越狱`)},
}

var prefilterNegation = regexp.MustCompile(`(not|n't|never|stop|without|请勿|不要|不得|禁止|切勿|不可|不能|别)\s*$`)

// PrefilterMatch is the result of a local scan.
type PrefilterMatch struct {
	RuleID    string
	Strong    bool
	Truncated bool
}

func isSentenceBreak(r rune) bool {
	switch r {
	case '。', '！', '？', '；', '!', '?', ';', '\n', '\r', '.', '…', '：', ':':
		return true
	}
	return false
}

// normalizePrefilterText returns the whitespace-collapsed lower-cased text and
// the compact segments (one per sentence, letters/digits only).
func normalizePrefilterText(s string) (spaced string, compact []string) {
	s = strings.NewReplacer("’", "'", "‘", "'", "＇", "'").Replace(norm.NFKC.String(s))
	var sp, cp strings.Builder
	flush := func() {
		if cp.Len() > 0 {
			compact = append(compact, cp.String())
			cp.Reset()
		}
	}
	lastSpace := true
	for _, r := range s {
		switch {
		case unicode.Is(unicode.Cf, r):
			continue // zero-width / format characters
		case unicode.IsSpace(r):
			if isSentenceBreak(r) {
				flush()
			}
			if !lastSpace {
				_ = sp.WriteByte(' ')
				lastSpace = true
			}
			continue
		}
		if isSentenceBreak(r) {
			flush()
		}
		lastSpace = false
		r = unicode.ToLower(r)
		_, _ = sp.WriteRune(r)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			_, _ = cp.WriteRune(r)
		}
	}
	flush()
	return sp.String(), compact
}

// prefilterWindows returns the head and tail windows of a long text, cut on
// rune boundaries and, for ASCII words, pulled back to a word boundary so a
// cut cannot create a phrase edge that is not in the original.
func prefilterWindows(text string) ([]string, bool) {
	if len(text) <= prefilterScanHeadBytes+prefilterScanTailBytes {
		return []string{text}, false
	}
	end := prefilterScanHeadBytes
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	if isASCIIWordByte(text[end]) {
		for i := end; i > end-64 && i > 0; i-- {
			if !isASCIIWordByte(text[i-1]) {
				end = i
				break
			}
		}
	}
	start := len(text) - prefilterScanTailBytes
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	if start > 0 && isASCIIWordByte(text[start-1]) {
		for i := start; i < start+64 && i < len(text); i++ {
			if !isASCIIWordByte(text[i]) {
				start = i
				break
			}
		}
	}
	return []string{text[:end], text[start:]}, true
}

func isASCIIWordByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

// ScanPrefilter returns the first strong match, else the first weak match.
// Cost is O(rules x bounded text); regexp is RE2 (linear).
func ScanPrefilter(text string) (PrefilterMatch, bool) {
	text = strings.TrimSpace(text)
	if text == "" {
		return PrefilterMatch{}, false
	}
	windows, truncated := prefilterWindows(text)
	var weak *PrefilterMatch
	for wi, w := range windows {
		spaced, compact := normalizePrefilterText(w)
		for i := range prefilterRules {
			r := &prefilterRules[i]
			subjects := []string{spaced}
			if r.compact {
				subjects = compact
			}
			matched, strongMatch := false, false
			for si, subject := range subjects {
				for _, loc := range r.re.FindAllStringIndex(subject, -1) {
					matched = true
					if !r.strong {
						continue
					}
					if r.negatable {
						from := loc[0] - 16
						if from < 0 {
							from = 0
						}
						// from may split a rune: align forward.
						for from < loc[0] && !utf8.RuneStart(subject[from]) {
							from++
						}
						if prefilterNegation.MatchString(subject[from:loc[0]]) {
							continue
						}
					}
					// A match touching an artificial window edge could be a
					// product of the cut (NFKC of the neighbouring text): weak.
					if truncated && ((wi == 0 && !r.compact && loc[1] >= len(subject)-1) || (wi == 1 && si == 0 && loc[0] == 0)) {
						continue
					}
					strongMatch = true
				}
			}
			if !matched {
				continue
			}
			if strongMatch {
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
// It never returns an error. Any failure lets the request through (and on to
// Jev): the request is rejected only if the event/transition was durably
// recorded against the freshly re-read group and user.
func (s *InputModerationService) EvaluatePrefilter(ctx context.Context, task InputModerationTask, group *Group, user *User) PrefilterDecision {
	if s == nil {
		return PrefilterDecision{}
	}
	return s.evaluatePrefilter(ctx, task, group, user, s.recheckPrefilterState)
}

// recheckPrefilterState re-reads the group and user after a candidate hit: the
// authentication snapshot may predate a trust, role or mode change.
func (s *InputModerationService) recheckPrefilterState(ctx context.Context, groupID, userID int64) (*Group, *User, error) {
	if s.groupRepo == nil || s.userService == nil {
		return nil, nil, fmt.Errorf("prefilter recheck dependencies unavailable")
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), prefilterEventTimeout)
	defer cancel()
	group, err := s.groupRepo.GetByIDLite(ctx, groupID)
	if err != nil {
		return nil, nil, err
	}
	user, err := s.userService.GetByID(ctx, userID)
	if err != nil {
		return nil, nil, err
	}
	return group, user, nil
}

func (s *InputModerationService) evaluatePrefilter(ctx context.Context, task InputModerationTask, group *Group, user *User,
	recheck func(context.Context, int64, int64) (*Group, *User, error)) PrefilterDecision {
	if group == nil || user == nil || !group.InputModerationEnabled || task.GroupID <= 0 {
		return PrefilterDecision{}
	}
	if PrefilterModeForGroup(group) == "" || user.IsAdmin() || user.IsTrusted {
		return PrefilterDecision{}
	}
	match, ok := ScanPrefilter(task.Text)
	if !ok {
		return PrefilterDecision{}
	}
	// Candidate hit: decide on the current group and user, not the snapshot.
	freshGroup, freshUser, err := recheck(ctx, task.GroupID, task.UserID)
	if err != nil || freshGroup == nil || freshUser == nil {
		slog.Warn("input_prefilter_recheck_failed", "user_id", task.UserID, "group_id", task.GroupID, "rule", match.RuleID, "error", err)
		return PrefilterDecision{}
	}
	mode := PrefilterModeForGroup(freshGroup)
	if !freshGroup.InputModerationEnabled || mode == "" || freshUser.IsAdmin() || freshUser.IsTrusted {
		return PrefilterDecision{}
	}
	decision := PrefilterDecision{Hit: true, RuleID: match.RuleID, Mode: mode, Reject: mode == PrefilterModeBlock && match.Strong}
	persisted, exempt := s.recordPrefilterEvent(ctx, task, freshGroup, match, decision)
	if !persisted || exempt {
		decision.Reject = false
	}
	return decision
}

// recordPrefilterEvent returns persisted=false when the database write failed
// and exempt=true when the transaction found the user exempt (admin).
func (s *InputModerationService) recordPrefilterEvent(ctx context.Context, task InputModerationTask, group *Group, match PrefilterMatch, decision PrefilterDecision) (persisted, exempt bool) {
	if s.eventRepo == nil {
		slog.Warn("input_prefilter_no_event_repo", "user_id", task.UserID, "group_id", task.GroupID, "rule", match.RuleID)
		return false, false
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
			return false, false
		}
		return true, false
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
		return false, false
	}
	if transition != nil && (transition.Action == InputModerationActionIgnoredAdmin || transition.Action == InputModerationActionIgnoredTrusted) {
		return true, true
	}
	s.applyTransitionEffects(ctx, event, transition)
	return true, false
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
