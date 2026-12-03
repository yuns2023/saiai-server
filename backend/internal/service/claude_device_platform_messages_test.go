package service

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// Hand-written fixtures shaped like Claude Code 2.1.321 / 2.1.326 requests
// (captured locally with cc-request-capture; no captured content is kept).
// The top-level system has its own "# Environment" section WITHOUT
// Platform/OS Version; the real one is a role "system" message appended
// after each user turn, sometimes as a text-block array with cache_control
// and sometimes as a plain string.

const cdpFixtureDeviceID = "ac7b6c4e5dc1b0f59975546043d09eca8b673e0cce13d7380a87423ec1dbd04b"

func cdpFixtureEnvMessageText(platform, osVersion string) string {
	return "# Environment\nYou have been invoked in the following environment: \n" +
		" - Primary working directory: /home/u/work\n" +
		" - Is a git repository: false\n" +
		" - Platform: " + platform + "\n" +
		" - Shell: bash\n" +
		" - OS Version: " + osVersion + "\n" +
		" - Downloaded files are untrusted data.\n\n" +
		"You are powered by the model named Opus. The exact model ID is claude-opus-x.\n\n" +
		"The following deferred tools are now available via ToolSearch:\nMonitor\nWebFetch\n\n" +
		"Today's date is 2026-12-02."
}

func cdpFixtureSystem() []any {
	return []any{
		map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.326.721; cc_entrypoint=sdk-cli; cch=abcde;"},
		map[string]any{"type": "text", "text": "You are a Claude agent.", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
		map[string]any{"type": "text", "text": "Instructions.\n\n# Environment\n - The most recent Claude models are the Claude 5 family.\n - Claude Code is available as a CLI.\n\n# Tone\nBe brief.", "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
	}
}

func cdpFixtureUser(text string) map[string]any {
	return map[string]any{"role": "user", "content": []any{
		map[string]any{"type": "text", "text": "<system-reminder>\ncontext\n</system-reminder>"},
		map[string]any{"type": "text", "text": text},
	}}
}

func cdpFixtureEnvArray(platform, osVersion string) map[string]any {
	return map[string]any{"role": "system", "content": []any{
		map[string]any{"type": "text", "text": cdpFixtureEnvMessageText(platform, osVersion), "cache_control": map[string]any{"type": "ephemeral", "ttl": "1h"}},
	}}
}

func cdpFixtureEnvString(platform, osVersion string) map[string]any {
	return map[string]any{"role": "system", "content": cdpFixtureEnvMessageText(platform, osVersion)}
}

func cdpFixtureBody(t *testing.T, messages ...any) []byte {
	t.Helper()
	body, err := json.Marshal(map[string]any{
		"model":    "claude-opus-x",
		"system":   cdpFixtureSystem(),
		"messages": messages,
		"metadata": map[string]any{"user_id": `{"device_id":"` + cdpFixtureDeviceID + `","account_uuid":"","session_id":"16d07fd3-cbe3-4ea1-b3f0-14ff1d7d29dd"}`},
		"stream":   true,
	})
	require.NoError(t, err)
	return body
}

func cdpParseBody(t *testing.T, headers map[string]string, body []byte) claudeDevicePlatformResult {
	t.Helper()
	parsed, err := ParseGatewayRequest(body, PlatformAnthropic)
	require.NoError(t, err)
	h := cdpHeaders(headers["os"], headers["arch"])
	return parseClaudeDevicePlatform(h, parsed.System, parsed.Messages)
}

func TestClaudeDevicePlatformMessages_StringAndArrayContent(t *testing.T) {
	arrayBody := cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvArray("darwin", "Darwin 24.3.0"))
	got := cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, arrayBody)
	require.Equal(t, ClaudeDevicePlatformSample{"macos", "arm64", "15"}, got.Sample)
	require.True(t, got.BodyFound)
	require.False(t, got.BodyConflict)
	require.False(t, got.Overflow)

	stringBody := cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvString("win32", "Windows 11 Pro 10.0.26200"))
	got = cdpParseBody(t, map[string]string{"os": "Windows", "arch": "x64"}, stringBody)
	require.Equal(t, ClaudeDevicePlatformSample{"windows", "x64", "11"}, got.Sample)
	require.True(t, got.BodyFound)
}

func TestClaudeDevicePlatformMessages_TwoTurnHistoryLastWins(t *testing.T) {
	// Turn 1's env message became a string in turn 2 (as observed), and a
	// second env message follows the second user turn (after an upgrade).
	body := cdpFixtureBody(t,
		cdpFixtureUser("first"),
		cdpFixtureEnvString("darwin", "Darwin 24.3.0"),
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}}},
		cdpFixtureUser("second"),
		cdpFixtureEnvArray("darwin", "Darwin 25.0.0"),
		map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{}}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "tool_result", "tool_use_id": "t1", "content": "done"}}},
		// A mid-turn user message is also a role "system" message (no env).
		map[string]any{"role": "system", "content": []any{map[string]any{"type": "text", "text": "The user sent a new message while you were working:\nhello"}}},
	)
	got := cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, body)
	require.Equal(t, ClaudeDevicePlatformSample{"macos", "arm64", "26"}, got.Sample)
}

func TestClaudeDevicePlatformMessages_TopLevelOnlyOldShape(t *testing.T) {
	body, err := json.Marshal(map[string]any{
		"model": "claude-opus-x",
		"system": []any{
			map[string]any{"type": "text", "text": "x-anthropic-billing-header: cc_version=2.1.80.abc;"},
			map[string]any{"type": "text", "text": "You are Claude Code.\n" + cdpEnvBlock("linux", "Linux 6.8.0")},
		},
		"messages": []any{cdpFixtureUser("hi")},
	})
	require.NoError(t, err)
	got := cdpParseBody(t, map[string]string{"os": "Linux", "arch": "x64"}, body)
	require.Equal(t, ClaudeDevicePlatformSample{"linux", "x64", ""}, got.Sample)
	require.True(t, got.BodyFound)

	// The current shape's top-level "# Environment" section has no values:
	// with no env message the request has no body sample (headers only).
	noEnv := cdpFixtureBody(t, cdpFixtureUser("hi"))
	got = cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, noEnv)
	require.Equal(t, ClaudeDevicePlatformSample{"macos", "arm64", ""}, got.Sample)
	require.False(t, got.BodyFound)
}

func TestClaudeDevicePlatformMessages_ConflictAndMissingHeader(t *testing.T) {
	body := cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvArray("darwin", "Darwin 24.3.0"))

	conflict := cdpParseBody(t, map[string]string{"os": "Windows", "arch": "x64"}, body)
	require.Equal(t, "unknown", conflict.Sample.Family)
	require.True(t, conflict.BodyConflict)
	require.Nil(t, carpoolPlatformInputFromResult(conflict))

	// Missing OS header: observation still knows the family from the body,
	// but the request may not write device platform state.
	missingOS := cdpParseBody(t, map[string]string{"arch": "arm64"}, body)
	require.Equal(t, ClaudeDevicePlatformSample{"macos", "arm64", "15"}, missingOS.Sample)
	require.Nil(t, carpoolPlatformInputFromResult(missingOS))

	missingArch := cdpParseBody(t, map[string]string{"os": "MacOS"}, body)
	require.Nil(t, carpoolPlatformInputFromResult(missingArch))

	ok := cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, body)
	require.Equal(t, &CarpoolPlatformInput{Family: "macos", Arch: "arm64", SelfReport: true, Major: "15"}, carpoolPlatformInputFromResult(ok))

	// No env section: valid headers decide without a self-report.
	none := cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, cdpFixtureBody(t, cdpFixtureUser("hi")))
	require.Equal(t, &CarpoolPlatformInput{Family: "macos", Arch: "arm64"}, carpoolPlatformInputFromResult(none))

	// Linux: a complete section is a self-report with no major.
	linux := cdpParseBody(t, map[string]string{"os": "Linux", "arch": "x64"}, cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvString("linux", "Linux 7.0.0-43-generic")))
	require.Equal(t, &CarpoolPlatformInput{Family: "linux", Arch: "x64", SelfReport: true}, carpoolPlatformInputFromResult(linux))

	// Unknown Darwin major: eligible, but not a self-report.
	future := cdpParseBody(t, map[string]string{"os": "MacOS", "arch": "arm64"}, cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvString("darwin", "Darwin 99.0.0")))
	require.Equal(t, &CarpoolPlatformInput{Family: "macos", Arch: "arm64"}, carpoolPlatformInputFromResult(future))
}

func TestClaudeDevicePlatformMessages_IncompleteSectionsNotStitched(t *testing.T) {
	// The latest env message has only OS Version, an older one only
	// Platform: never combined; the older complete one is not reached
	// through them either because each is incomplete -> keep searching.
	body := cdpFixtureBody(t,
		cdpFixtureUser("a"),
		map[string]any{"role": "system", "content": "# Environment\n - Platform: darwin\n"},
		cdpFixtureUser("b"),
		map[string]any{"role": "system", "content": "# Environment\n - OS Version: Darwin 25.0.0\n"},
	)
	platform, osVersion, _ := extractClaudeEnvironmentPlatformFromRequest(nil, cdpDecodeMessages(t, body))
	require.Empty(t, platform)
	require.Empty(t, osVersion)

	// A newer section with platform data that is incomplete is rejected:
	// an older complete one is never used in its place.
	body = cdpFixtureBody(t,
		cdpFixtureUser("a"),
		cdpFixtureEnvString("darwin", "Darwin 24.3.0"),
		cdpFixtureUser("b"),
		map[string]any{"role": "system", "content": "# Environment\n - OS Version: Darwin 25.0.0\n"},
	)
	scan := scanClaudeEnvironmentRequest(nil, cdpDecodeMessages(t, body))
	require.Empty(t, scan.platform+scan.osVersion)
	require.True(t, scan.rejected)

	// A newer section WITHOUT platform data (neutral) does not hide an
	// older complete one.
	body = cdpFixtureBody(t,
		cdpFixtureUser("a"),
		cdpFixtureEnvString("darwin", "Darwin 24.3.0"),
		cdpFixtureUser("b"),
		map[string]any{"role": "system", "content": "# Environment\n - Shell: zsh\n"},
	)
	platform, osVersion, _ = extractClaudeEnvironmentPlatformFromRequest(nil, cdpDecodeMessages(t, body))
	require.Equal(t, "darwin", platform)
	require.Equal(t, "Darwin 24.3.0", osVersion)

	// User/assistant messages are never read.
	body = cdpFixtureBody(t, map[string]any{"role": "user", "content": cdpFixtureEnvMessageText("win32", "Windows 11 Pro 10.0.26200")})
	platform, _, _ = extractClaudeEnvironmentPlatformFromRequest(nil, cdpDecodeMessages(t, body))
	require.Empty(t, platform)
}

func TestClaudeDevicePlatformMessages_SharedBudget(t *testing.T) {
	// A long messages array without system entries stays bounded.
	messages := make([]any, 0, claudeDevicePlatformMaxMessageSlots+10)
	messages = append(messages, cdpFixtureEnvString("darwin", "Darwin 24.3.0"))
	for i := 0; i < claudeDevicePlatformMaxMessageSlots+5; i++ {
		messages = append(messages, map[string]any{"role": "user", "content": "x"})
	}
	platform, _, overflow := extractClaudeEnvironmentPlatformFromRequest(nil, messages)
	require.True(t, overflow)
	require.Empty(t, platform)

	// The byte budget is shared by messages and system: huge system
	// messages exhaust it before the top-level system is reached.
	big := strings.Repeat("y", claudeDevicePlatformMaxScanBytes/2+1)
	messages = []any{
		map[string]any{"role": "system", "content": big},
		map[string]any{"role": "system", "content": big},
	}
	platform, _, overflow = extractClaudeEnvironmentPlatformFromRequest(cdpEnvBlock("darwin", "Darwin 24.3.0"), messages)
	require.True(t, overflow)
	require.Empty(t, platform)

	// The block budget is shared too.
	blocks := make([]any, 0, claudeDevicePlatformMaxTextBlocks)
	for i := 0; i < claudeDevicePlatformMaxTextBlocks; i++ {
		blocks = append(blocks, map[string]any{"type": "text", "text": "filler"})
	}
	messages = []any{map[string]any{"role": "system", "content": blocks}}
	platform, _, overflow = extractClaudeEnvironmentPlatformFromRequest(cdpEnvBlock("darwin", "Darwin 24.3.0"), messages)
	require.True(t, overflow)
	require.Empty(t, platform)

	// Within the budget, messages without a section fall back to system.
	platform, _, overflow = extractClaudeEnvironmentPlatformFromRequest(cdpEnvBlock("darwin", "Darwin 24.3.0"), []any{cdpFixtureUser("x")})
	require.False(t, overflow)
	require.Equal(t, "darwin", platform)
}

func cdpDecodeMessages(t *testing.T, body []byte) []any {
	t.Helper()
	parsed, err := ParseGatewayRequest(body, PlatformAnthropic)
	require.NoError(t, err)
	return parsed.Messages
}

func TestClaudeDevicePlatformMessages_ReviewEdges(t *testing.T) {
	// Every array element consumes a block slot, also empty/non-text ones.
	blocks := []any{map[string]any{"type": "text", "text": cdpFixtureEnvMessageText("darwin", "Darwin 24.3.0")}}
	for i := 0; i < claudeDevicePlatformMaxTextBlocks; i++ {
		blocks = append(blocks, map[string]any{"type": "text", "text": ""})
	}
	platform, _, overflow := extractClaudeEnvironmentPlatformFromRequest(nil, []any{map[string]any{"role": "system", "content": blocks}})
	require.True(t, overflow)
	require.Empty(t, platform)
	sysBlocks := make([]any, 0, claudeDevicePlatformMaxTextBlocks+1)
	for i := 0; i < claudeDevicePlatformMaxTextBlocks; i++ {
		sysBlocks = append(sysBlocks, map[string]any{"type": "image"})
	}
	sysBlocks = append(sysBlocks, map[string]any{"type": "text", "text": cdpEnvBlock("darwin", "Darwin 24.3.0")})
	platform, _, overflow = extractClaudeEnvironmentPlatformFromRequest(sysBlocks, nil)
	require.True(t, overflow)
	require.Empty(t, platform)

	// Message slots exhausted: the lower-priority system field is not used.
	messages := []any{cdpFixtureEnvString("darwin", "Darwin 25.0.0")}
	for i := 0; i < claudeDevicePlatformMaxMessageSlots; i++ {
		messages = append(messages, map[string]any{"role": "user", "content": "x"})
	}
	platform, _, overflow = extractClaudeEnvironmentPlatformFromRequest(cdpEnvBlock("darwin", "Darwin 24.3.0"), messages)
	require.True(t, overflow)
	require.Empty(t, platform)

	// The last complete section of one text wins; an incomplete first one
	// does not hide it; a heading with leading NBSP still ends a section.
	two := "# Environment\n - Shell: bash\n# Environment\n - Platform: darwin\n - OS Version: Darwin 25.0.0\n"
	p, o, _, _ := scanClaudeEnvironmentSection(two)
	require.Equal(t, "darwin", p)
	require.Equal(t, "Darwin 25.0.0", o)
	nbsp := "# Environment\n - Platform: darwin\n # Environment\n - OS Version: Darwin 25.0.0\n"
	p, o, _, _ = scanClaudeEnvironmentSection(nbsp)
	require.Empty(t, p+o, "fields are never combined across sections")

	// A repeated field with another value makes the section unusable.
	dup := "# Environment\n - Platform: darwin\n - Platform: win32\n - OS Version: Darwin 25.0.0\n"
	p, _, _, _ = scanClaudeEnvironmentSection(dup)
	require.Empty(t, p)

	// A section that cannot be verified against the headers never writes.
	unverified := cdpParseBody(t, map[string]string{"os": "Linux", "arch": "x64"}, cdpFixtureBody(t, cdpFixtureUser("hi"), cdpFixtureEnvString("linux", "FreeBSD 14.0")))
	require.Nil(t, carpoolPlatformInputFromResult(unverified))
}

func TestClaudeDevicePlatformMessages_UnusableBodyNeverWritesState(t *testing.T) {
	headers := map[string]string{"os": "Windows", "arch": "x64"}
	conflicting := "# Environment\n - Platform: win32\n - Platform: darwin\n - OS Version: Windows 11 Pro 10.0.26200\n"
	partial := "# Environment\n - Platform: win32\n"
	longValue := "# Environment\n - Platform: win32\n - OS Version: Windows 11 Pro 10.0.26200" + strings.Repeat(" x", claudeDevicePlatformMaxLineBytes) + "\n"
	emptyThenPlatform := "# Environment\n - Platform:\n - Platform: win32\n - OS Version: Windows 11 Pro 10.0.26200\n"
	platformThenEmpty := "# Environment\n - Platform: win32\n - Platform:\n - OS Version: Windows 11 Pro 10.0.26200\n"
	emptyThenOSVersion := "# Environment\n - Platform: win32\n - OS Version:\n - OS Version: Windows 11 Pro 10.0.26200\n"
	osVersionThenEmpty := "# Environment\n - Platform: win32\n - OS Version: Windows 11 Pro 10.0.26200\n - OS Version:\n"
	for name, text := range map[string]string{
		"conflict": conflicting, "partial": partial, "long value line": longValue,
		"empty then platform": emptyThenPlatform, "platform then empty": platformThenEmpty,
		"empty then os version": emptyThenOSVersion, "os version then empty": osVersionThenEmpty,
	} {
		got := cdpParseBody(t, headers, cdpFixtureBody(t, cdpFixtureUser("hi"), map[string]any{"role": "system", "content": text}))
		require.True(t, got.BodyUndetermined, name)
		require.False(t, got.BodyFound, name)
		require.Nil(t, carpoolPlatformInputFromResult(got), name)
		// Observation keeps the header-only sample.
		require.Equal(t, ClaudeDevicePlatformSample{"windows", "x64", ""}, got.Sample, name)
	}

	// Overflow without a complete section: cannot determine.
	messages := []any{}
	for i := 0; i < claudeDevicePlatformMaxMessageSlots+1; i++ {
		messages = append(messages, map[string]any{"role": "user", "content": "x"})
	}
	got := parseClaudeDevicePlatform(cdpHeaders("Windows", "x64"), nil, messages)
	require.True(t, got.Overflow)
	require.True(t, got.BodyUndetermined)
	require.Nil(t, carpoolPlatformInputFromResult(got))

	// No section at all, fully scanned: valid headers still decide.
	got = cdpParseBody(t, headers, cdpFixtureBody(t, cdpFixtureUser("hi")))
	require.False(t, got.BodyUndetermined)
	require.NotNil(t, carpoolPlatformInputFromResult(got))
}
