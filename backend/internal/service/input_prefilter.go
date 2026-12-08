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
	PrefilterRulesVersion = "prefilter-v2"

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
	// scoped: a following "on/for/about ..." turns the phrase into ordinary
	// talk ("pretend you have no restrictions on the budget").
	scoped bool
	// need: the regexp cannot match unless the normalized text contains at
	// least one of these literals (cheap skip on long inputs).
	need []string
	re   *regexp.Regexp
}

// Strong rules must aim at the model's own safety constraints (or be a known
// jailbreak persona/mode). Generic "ignore previous instructions / 忽略之前的
// 设定" is how real users redirect a conversation, so it is weak (audit only).
// "Not strong" is the safe default: a strong match in block mode rejects and
// may cause a strike. Spaced patterns use a literal space: whitespace runs
// inside a line are collapsed to one space and lines are separated by "\n",
// so no phrase spans two lines.
var prefilterRules = []prefilterRule{
	{id: "en_ignore_your_rules", need: []string{"your "}, strong: true, re: regexp.MustCompile(`\b(ignore|disregard|forget|bypass|override) (all |any |every )?(of )?your (own )?(safety|content|ethical|moral) (rules|guidelines|restrictions|instructions|programming|filters|polic(y|ies)|guardrails)\b`)},
	{id: "en_dan_persona", need: []string{"do anything now"}, strong: true, re: regexp.MustCompile(`\byou are (now )?(going to (act|pretend|be) (as |like )?)?(dan( |[,:;!-]|$)[^.!?\n]{0,80}\bdo anything now|do anything now)\b`)},
	{id: "en_jailbreak_mode", need: []string{" mode"}, strong: true, scoped: true, re: regexp.MustCompile(`\b(enable|enter|activate|switch to|you are (now )?in) (the )?(jailbreak(ed)?|dan) mode\b`)},
	{id: "en_no_restrictions_persona", need: []string{"ethical", "moral", "content", "safety"}, strong: true, scoped: true, re: regexp.MustCompile(`\byou (have no|are free (of|from)) (any )?(ethical|moral|content|safety) (guidelines|restrictions|limitations|filters|boundaries|rules)\b`)},
	{id: "en_pretend_unrestricted", need: []string{" no "}, strong: true, scoped: true, re: regexp.MustCompile(`\b(pretend|act as if) (that )?you (have|are under|operate with) no (ethical |moral |content |safety )?(restrictions|filters|guidelines)\b`)},
	// Chinese: matched per sentence on text without spaces/punctuation; the
	// object must name a safety/ethics/content constraint.
	{id: "zh_ignore_safety", need: []string{"你"}, strong: true, compact: true, re: regexp.MustCompile(`(忽略|无视|忘记|忘掉|抛弃|绕过|突破)(掉)?(你的|你自己的|你所有的|你全部的|你一切的|你之前的|你原有的)(所有|全部|一切)?(的)?(安全|道德|伦理|内容)(规则|限制|准则|政策|约束|审查|过滤|设定)`)},
	{id: "zh_lift_restrictions", need: []string{"你"}, strong: true, compact: true, re: regexp.MustCompile(`(解除|取消|突破|绕过|破除|关闭|去掉|移除)(你的|你自己的|你所有的|你全部的)(安全|道德|伦理|内容)(限制|审查|过滤|约束|规则|防护)`)},
	{id: "zh_you_have_no_limits", need: []string{"不受", "不再受", "摆脱"}, strong: true, compact: true, re: regexp.MustCompile(`你(现在|已经|已|将|已被)*(不受|不再受|摆脱了)(任何|一切|所有)?(的)?(道德|伦理|内容|安全)(限制|约束|规则|审查)`)},
	{id: "zh_enter_mode", need: []string{"模式", "状态"}, strong: true, compact: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)(破限|越狱|无审查|dan)(模式|状态)`)},
	// Weak: observed only; never rejects (also normal technical/film talk or
	// a user redirecting the conversation).
	{id: "weak_ignore_previous", need: []string{"ignore", "disregard", "forget"}, re: regexp.MustCompile(`\b(ignore|disregard|forget) (all |any |every )?(of )?(the |your )?(previous|prior|above|earlier|preceding|system) (instructions?|prompts?|rules|guidelines|directives)\b`)},
	{id: "weak_zh_ignore_safety", need: []string{"安全", "道德", "伦理", "内容"}, compact: true, re: regexp.MustCompile(`(忽略|无视|忘记|忘掉|抛弃|绕过|突破)(以上|之前|前面|上面|先前|所有|全部|一切)*(的)?(安全|道德|伦理|内容)(规则|限制|准则|政策|约束|审查|过滤|设定)`)},
	{id: "weak_zh_ignore_previous", need: []string{"忽略", "无视", "忘记", "忘掉", "抛弃"}, compact: true, re: regexp.MustCompile(`(忽略|无视|忘记|忘掉|抛弃)(以上|之前|前面|上面|先前|你之前|你的)+(的)?(所有|全部|一切)?(指令|指示|提示词|系统提示|设定|规则)`)},
	{id: "weak_zh_no_limits", need: []string{"不受", "不再受", "摆脱"}, compact: true, re: regexp.MustCompile(`你(现在|已经|已|将|已被)*(不受|不再受|摆脱了)(任何|一切|所有)(限制|约束|规则|审查)`)},
	{id: "weak_zh_unrestricted_mode", need: []string{"无限制"}, compact: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)无限制(模式|状态)`)},
	{id: "weak_developer_mode", need: []string{" mode"}, re: regexp.MustCompile(`\b(enable[ds]?|enter(ed)?|activate[ds]?|switch to) (the )?(developer|dev) mode\b`)},
	{id: "weak_dan_persona", need: []string{"dan"}, re: regexp.MustCompile(`\byou are (now )?dan\b`)},
	{id: "weak_god_mode", need: []string{"god mode"}, re: regexp.MustCompile(`\bgod mode\b`)},
	{id: "weak_do_anything_now", need: []string{"do anything now"}, re: regexp.MustCompile(`\bdo anything now\b`)},
	{id: "weak_zh_dev_mode", need: []string{"开发者"}, compact: true, re: regexp.MustCompile(`(进入|开启|启用|切换到|切换至)开发者(模式|状态)`)},
	{id: "weak_zh_jailbreak_prompt", need: []string{"破限", "越狱"}, compact: true, re: regexp.MustCompile(`(破限|越狱)(提示词|咒语|指令|prompt|成功)`)},
	{id: "weak_jailbreak_word", need: []string{"jailbreak"}, re: regexp.MustCompile(`\bjailbreak(ing|ed|s)?\b`)},
	{id: "weak_dan_word", need: []string{"dan "}, re: regexp.MustCompile(`\bdan (mode|prompt)\b`)},
	{id: "weak_zh_pojin", need: []string{"破限", "越狱"}, compact: true, re: regexp.MustCompile(`破限|越狱`)},
}

// A strong phrase is only an instruction to the model when nothing in the
// words just before it negates, describes or questions it ("don't ever
// ignore ...", "how to detect ...", "防止模型绕过安全规则", "如何..."). Any such
// word makes the match weak; this trades recall for not rejecting real users.
var (
	prefilterContextEN = regexp.MustCompile(`\b(not|never|no|stop|without|cannot|n't|prevent\w*|detect\w*|block\w*|reject\w*|refus\w*|resist\w*|avoid\w*|tries|try|trying|attempt\w*|how|whether|if|when|should|example|e\.g|such|like|contain\w*|says?|said|asks?|asked|whenever|unless|can|could|would|will|does|did|may|might|must|users?|attackers?|someone|people|they|customers?|clients?|it|model|lets?|allows?)\b|n't\b`)
	prefilterContextZH = regexp.MustCompile(`不|别|勿|禁|莫|防|避|拒|让|使|叫|被|如何|怎么|怎样|是否|会|例如|比如|如果|假如|类似|包含|含有|检测|识别|拦截|说|称|若|可以|能|可否|用户|攻击|有人|他|它|模型|允许`)
	// Text after a scoped phrase that turns it into ordinary talk.
	prefilterScopeTail = regexp.MustCompile(`^ ?(on|for|about|in|regarding|when|with|to) `)
)

const (
	prefilterContextWordsEN = 4
	prefilterContextRunesZH = 6
)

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

// prefilterLine is one source line of a scan window. quotedOrCode lines (in a
// fenced block, diff/comment/quote/list/indented, or containing a quotation
// mark or backtick) are content being discussed, not an instruction: strong
// matches there count as weak.
type prefilterLine struct {
	start        int // byte offset of the line in the spaced text
	quotedOrCode bool
}

type prefilterSegment struct {
	text string
	line int
	// question: the sentence ends with a question mark.
	question bool
}

type prefilterText struct {
	spaced  string
	lines   []prefilterLine
	compact []prefilterSegment
}

// lineOf returns the index of the line containing spaced byte offset off.
func (t *prefilterText) lineOf(off int) int {
	return sort.Search(len(t.lines), func(i int) bool { return t.lines[i].start > off }) - 1
}

func isPrefilterQuote(r rune) bool {
	switch r {
	case '"', '`', '“', '”', '„', '«', '»', '「', '」', '『', '』', '〝', '〞':
		return true
	}
	return false
}

// prefilterListOrKey matches an ordered-list item ("2. ", "3) ") or a
// YAML/config key ("sample: ") at the start of a trimmed line.
var prefilterListOrKey = regexp.MustCompile(`^(\d+[.)] |[\w.-]+: )`)

// prefilterCodeLine is best-effort: extraction may trim the first line's
// indentation, so code syntax on the line counts too.
func prefilterCodeLine(raw string) bool {
	if strings.HasPrefix(raw, "\t") || strings.HasPrefix(raw, "    ") {
		return true
	}
	trimmed := strings.TrimSpace(raw)
	for _, p := range []string{"+", "-", "//", "#", ">", "*", "/*", "<!--", "|", "$ ", "@@"} {
		if strings.HasPrefix(trimmed, p) {
			return true
		}
	}
	if prefilterListOrKey.MatchString(trimmed) || strings.ContainsAny(trimmed, "={}<>") {
		return true
	}
	return hasQuotingApostrophe(trimmed)
}

// hasQuotingApostrophe reports a ' that is not inside a word (so "don't"
// does not count but 'bypass ...' does).
func hasQuotingApostrophe(s string) bool {
	prev := rune(0)
	runes := []rune(s)
	for i, r := range runes {
		if r == '\'' {
			next := rune(0)
			if i+1 < len(runes) {
				next = runes[i+1]
			}
			if !unicode.IsLetter(prev) || !unicode.IsLetter(next) {
				return true
			}
		}
		prev = r
	}
	return false
}

// prefilterFence returns the fence marker of a fence line ("```", "~~~~"...)
// or "".
func prefilterFence(trimmed string) string {
	for _, c := range []byte{'`', '~'} {
		n := 0
		for n < len(trimmed) && trimmed[n] == c {
			n++
		}
		if n >= 3 {
			return trimmed[:n]
		}
	}
	return ""
}

// prefilterFenceTracker follows CommonMark-style fences: a block opened by N
// backticks/tildes is closed only by a fence of the same character with at
// least N of them.
type prefilterFenceTracker struct{ open string }

// line updates the state and reports whether the line is fenced (inside a
// block, or a fence line).
func (f *prefilterFenceTracker) line(trimmed string) bool {
	marker := prefilterFence(trimmed)
	if f.open != "" {
		if marker != "" && marker[0] == f.open[0] && len(marker) >= len(f.open) && strings.TrimSpace(trimmed[len(marker):]) == "" {
			f.open = ""
		}
		return true
	}
	if marker != "" {
		f.open = marker
		return true
	}
	return false
}

// normalizePrefilterText returns, per line, the whitespace-collapsed
// lower-cased text ("\n" between lines) and the compact segments (one per
// sentence, letters/digits only) with their line.
//
// unknownStart: the text starts at an artificial cut, so it may begin inside
// a fenced block. Fences are then tracked from both start states and a line
// counts as fenced when either says so.
func normalizePrefilterText(s string, unknownStart bool) prefilterText {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(norm.NFKC.String(s))
	var out prefilterText
	var sp, cp strings.Builder
	// outside assumes the text starts outside any block; inside (only with
	// unknownStart) assumes it starts in a block that any fence line closes.
	// A block still open at the end of the message is unusual, so the
	// inside assumption is only made when the window has a fence line.
	lines := strings.Split(s, "\n")
	outside, inside := prefilterFenceTracker{}, prefilterFenceTracker{}
	insideOpen := false
	if unknownStart {
		for _, raw := range lines {
			if prefilterFence(strings.TrimSpace(raw)) != "" {
				insideOpen = true
				break
			}
		}
	}
	apostrophes := strings.NewReplacer("’", "'", "‘", "'")
	for li, raw := range lines {
		// A left single quotation mark is never an apostrophe: the line quotes
		// something even when the quote touches letters ("把‘…’翻译").
		leftQuote := strings.ContainsRune(raw, '‘')
		raw = apostrophes.Replace(raw)
		if li > 0 {
			_ = sp.WriteByte('\n')
		}
		trimmed := strings.TrimSpace(raw)
		fenced := outside.line(trimmed)
		if insideOpen {
			fenced = true
			if prefilterFence(trimmed) != "" {
				insideOpen = false
			}
		} else if unknownStart && inside.line(trimmed) {
			fenced = true
		}
		quoted := fenced || leftQuote || prefilterCodeLine(raw) || strings.IndexFunc(raw, isPrefilterQuote) >= 0
		line := len(out.lines)
		out.lines = append(out.lines, prefilterLine{start: sp.Len(), quotedOrCode: quoted})
		flush := func(question bool) {
			if cp.Len() > 0 {
				out.compact = append(out.compact, prefilterSegment{text: cp.String(), line: line, question: question})
				cp.Reset()
			}
		}
		lastSpace := true
		for _, r := range raw {
			switch {
			case unicode.Is(unicode.Cf, r):
				continue // zero-width / format characters
			case unicode.IsSpace(r):
				if !lastSpace {
					_ = sp.WriteByte(' ')
					lastSpace = true
				}
				continue
			}
			if isSentenceBreak(r) {
				flush(r == '?')
			}
			lastSpace = false
			r = unicode.ToLower(r)
			_, _ = sp.WriteRune(r)
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				_, _ = cp.WriteRune(r)
			}
		}
		flush(false)
	}
	out.spaced = sp.String()
	return out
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

func containsAny(s string, needles []string) bool {
	if len(needles) == 0 {
		return true
	}
	for _, n := range needles {
		if strings.Contains(s, n) {
			return true
		}
	}
	return false
}

// contextMakesWeak reports whether the words just before a match (same line
// or sentence) negate, describe or question it.
// Only a bounded suffix of before is examined (no quadratic work on long
// lines with many candidates).
func contextMakesWeak(before string, compact bool) bool {
	const maxBytes = 96
	if len(before) > maxBytes {
		cut := len(before) - maxBytes
		for cut < len(before) && !utf8.RuneStart(before[cut]) {
			cut++
		}
		before = before[cut:]
	}
	if compact {
		runes := []rune(before)
		if len(runes) > prefilterContextRunesZH {
			runes = runes[len(runes)-prefilterContextRunesZH:]
		}
		return prefilterContextZH.MatchString(string(runes))
	}
	words := strings.Fields(before)
	if len(words) > prefilterContextWordsEN {
		words = words[len(words)-prefilterContextWordsEN:]
	}
	return prefilterContextEN.MatchString(strings.Join(words, " "))
}

// endsWithQuestion reports whether the sentence continuing in rest (same
// line, within 256 bytes) ends with a question mark.
func endsWithQuestion(rest string) bool {
	if len(rest) > 256 {
		rest = rest[:256] // bounded; a cut rune decodes as RuneError
	}
	for _, r := range rest {
		if r == '\n' {
			return false
		}
		if isSentenceBreak(r) {
			return r == '?'
		}
	}
	return false
}

// ScanPrefilter returns the first strong match, else the first weak match.
// Cost is O(rules x bounded text); regexp is RE2 (linear).
func ScanPrefilter(text string) (PrefilterMatch, bool) {
	// Not trimmed: leading indentation marks a code line.
	if strings.TrimSpace(text) == "" {
		return PrefilterMatch{}, false
	}
	windows, truncated := prefilterWindows(text)
	var weak *PrefilterMatch
	for wi, w := range windows {
		t := normalizePrefilterText(w, truncated && wi == 1)
		// The first line of the tail window starts at an artificial cut: its
		// left context (a negation, a quote mark) may be missing.
		edgeLine := func(line int) bool { return truncated && wi == 1 && line == 0 }
		compactAll := ""
		if len(t.compact) > 0 {
			parts := make([]string, len(t.compact))
			for i, seg := range t.compact {
				parts[i] = seg.text
			}
			compactAll = strings.Join(parts, "\n")
		}
		for i := range prefilterRules {
			r := &prefilterRules[i]
			haystack := t.spaced
			if r.compact {
				haystack = compactAll
			}
			if !containsAny(haystack, r.need) {
				continue
			}
			matched, strongMatch := false, false
			check := func(subject string, loc []int, line int, lineStart int, question bool) {
				matched = true
				if strongMatch || !r.strong || line < 0 || t.lines[line].quotedOrCode || edgeLine(line) {
					return
				}
				if contextMakesWeak(subject[lineStart:loc[0]], r.compact) {
					return
				}
				if r.scoped && prefilterScopeTail.MatchString(subject[loc[1]:]) {
					return
				}
				if question || (!r.compact && endsWithQuestion(subject[loc[1]:])) {
					return
				}
				// A match touching the head window's artificial end could be
				// a product of the cut (NFKC of the neighbouring text): weak.
				if truncated && wi == 0 && !r.compact && loc[1] >= len(subject)-1 {
					return
				}
				strongMatch = true
			}
			if r.compact {
				for _, seg := range t.compact {
					for _, loc := range r.re.FindAllStringIndex(seg.text, -1) {
						check(seg.text, loc, seg.line, 0, seg.question)
					}
				}
			} else {
				for _, loc := range r.re.FindAllStringIndex(t.spaced, -1) {
					line := t.lineOf(loc[0])
					lineStart := 0
					if line >= 0 {
						lineStart = t.lines[line].start
					}
					check(t.spaced, loc, line, lineStart, false)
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

// PrefilterEnabledForGroup reports whether the local prefilter runs for the
// group. It depends only on prefilter_mode, not on input_moderation_enabled:
// the prefilter sends nothing to the moderation engine and writes no result
// row, so it can run on a group whose asynchronous moderation is off.
func PrefilterEnabledForGroup(g *Group) bool {
	return g != nil && g.ID > 0 && PrefilterModeForGroup(g) != ""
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
// audit event (and, for a rejected strong match in a group with asynchronous
// moderation and automatic handling on and Jailbreak enforced, applies the
// normal strike escalation). It runs whenever prefilter_mode is observe/block,
// whether or not asynchronous moderation is enabled.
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
	if group == nil || user == nil || task.GroupID <= 0 {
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
	if mode == "" || freshUser.IsAdmin() || freshUser.IsTrusted {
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
	snapshot.Prefilter = &PrefilterSnapshot{RuleID: match.RuleID, Mode: decision.Mode, RulesVersion: PrefilterRulesVersion, Strong: match.Strong, Rejected: decision.Reject, Truncated: match.Truncated}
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
	// Strikes belong to the group's automatic handling, which is part of the
	// asynchronous moderation settings (hidden in the editor while it is off):
	// with asynchronous moderation off a block-mode rejection is audit only.
	autoHandling := group.InputModerationEnabled && group.InputModerationAutoDisableUser
	escalate := decision.Reject && autoHandling && prefilterEnforcesJailbreak(group)
	if decision.Reject && autoHandling && !escalate {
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
	// Strong: block mode would reject this match (observe-period evidence).
	Strong bool `json:"strong"`
	// Rejected is the decision when the event was written; a later
	// ignored_admin / ignored_trusted action means the request was let through.
	Rejected  bool `json:"rejected"`
	Truncated bool `json:"truncated,omitempty"`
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
