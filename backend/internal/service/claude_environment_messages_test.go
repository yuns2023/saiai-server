package service

import (
	"bytes"
	"context"
	"encoding/json"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func envMessageJSON(t *testing.T, message any) string {
	t.Helper()
	raw, err := json.Marshal(message)
	require.NoError(t, err)
	return string(raw)
}

func TestEnvironmentMessages_TurnPrefixByteIdentical(t *testing.T) {
	for _, mode := range []string{ClaudeEnvironmentModeRewrite, ClaudeEnvironmentModeRemove} {
		t.Run(mode, func(t *testing.T) {
			system, err := json.Marshal(cdpFixtureSystem())
			require.NoError(t, err)
			prefix := `{"model":"claude-opus-x","system":` + string(system) + `,"messages":[` +
				envMessageJSON(t, cdpFixtureUser("first <b>&</b>")) + "," +
				envMessageJSON(t, cdpFixtureEnvArray("darwin", "Darwin 24.3.0")) + "," +
				envMessageJSON(t, map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": "ok"}}})
			turnN := []byte(prefix + `]}`)
			turnN1 := []byte(prefix + "," +
				envMessageJSON(t, cdpFixtureUser("second")) + "," +
				envMessageJSON(t, cdpFixtureEnvString("darwin", "Darwin 24.3.0")) + `]}`)

			outN, changed := applyClaudeEnvironmentModeInBody(turnN, mode)
			require.True(t, changed)
			outN1, changed := applyClaudeEnvironmentModeInBody(turnN1, mode)
			require.True(t, changed)
			sharedPrefix := outN[:len(outN)-2] // without the closing "]}"
			require.True(t, bytes.HasPrefix(outN1, sharedPrefix), "turn N+1 must start with turn N's rewritten bytes")
			require.True(t, json.Valid(outN))
			require.True(t, json.Valid(outN1))

			// Every env message of the history is transformed.
			require.NotContains(t, gjson.GetBytes(outN1, "messages.1.content.0.text").String(), claudeEnvironmentHeading)
			require.NotContains(t, gjson.GetBytes(outN1, "messages.4.content").String(), claudeEnvironmentHeading)
			// Deterministic.
			again, _ := applyClaudeEnvironmentModeInBody(turnN1, mode)
			require.Equal(t, outN1, again)
		})
	}
}

func TestEnvironmentMessages_RemoveWouldEmptyRewritesInstead(t *testing.T) {
	body := []byte(`{"messages":[{"role":"user","content":"hi"},{"role":"system","content":"# Environment\n - Platform: linux\n - OS Version: Linux 6.8\n"},{"role":"system","content":[{"type":"text","text":"# Environment\n - Shell: bash\n","cache_control":{"type":"ephemeral"}}]}]}`)
	got, changed := applyClaudeEnvironmentModeInBody(body, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, int64(3), gjson.GetBytes(got, "messages.#").Int(), "no message is deleted")
	require.Equal(t, "# Runtime Context\n - Runtime platform is linux\n - Operating system build is Linux 6.8\n", gjson.GetBytes(got, "messages.1.content").String())
	require.Equal(t, int64(1), gjson.GetBytes(got, "messages.2.content.#").Int(), "no block is deleted")
	require.Equal(t, "# Runtime Context\n - Command shell is bash\n", gjson.GetBytes(got, "messages.2.content.0.text").String())
	require.JSONEq(t, `{"type":"ephemeral"}`, gjson.GetBytes(got, "messages.2.content.0.cache_control").Raw)
}

func TestEnvironmentMessages_RemoveKeepsTextAroundSection(t *testing.T) {
	body := []byte(`{"messages":[{"role":"system","content":"before\n# Environment\n - Platform: linux\n# After\nkeep"}]}`)
	got, changed := applyClaudeEnvironmentModeInBody(body, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, "before\n# After\nkeep", gjson.GetBytes(got, "messages.0.content").String())
}

func TestEnvironmentMessages_PreservesOtherBlocksAndMessages(t *testing.T) {
	image := `{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"},"text":"# Environment\n - Platform: linux"}`
	userEnv := `{"role":"user","content":"# Environment\n - Platform: darwin\n"}`
	body := []byte(`{"messages":[` + userEnv + `,{"role":"system","content":[` + image + `,{"type":"text","text":"# Environment\n - Platform: win32\n","cache_control":{"type":"ephemeral","ttl":"1h"},"extra":1}],"id":"m1"}],"tail":true}`)
	got, changed := applyClaudeEnvironmentModeInBody(body, ClaudeEnvironmentModeRewrite)
	require.True(t, changed)
	require.Contains(t, string(got), userEnv, "user messages are untouched")
	require.Contains(t, string(got), image, "non-text blocks are untouched")
	require.Contains(t, string(got), `,"cache_control":{"type":"ephemeral","ttl":"1h"},"extra":1}],"id":"m1"}],"tail":true}`)
	require.Equal(t, "# Runtime Context\n - Runtime platform is win32\n", gjson.GetBytes(got, "messages.1.content.1.text").String())

	// No section anywhere: byte-identical.
	plain := []byte(`{"messages":[{"role":"system","content":"The user sent a new message: <b>hi</b>"}]}`)
	same, changed := applyClaudeEnvironmentModeInBody(plain, ClaudeEnvironmentModeRewrite)
	require.False(t, changed)
	require.Equal(t, plain, same)
}

func TestEnvironmentMessages_NoHTMLEscaping(t *testing.T) {
	body := []byte(`{"messages":[{"role":"system","content":"# Environment\n - Shell: <zsh> & co\n"}]}`)
	got, changed := applyClaudeEnvironmentModeInBody(body, ClaudeEnvironmentModeRewrite)
	require.True(t, changed)
	require.Contains(t, string(got), `Command shell is <zsh> & co`)
}

func TestEnvironmentMessages_SectionBoundariesMatchReader(t *testing.T) {
	// Any heading level ends the section, for the reader and the rewrite.
	text := "# Environment\n - Shell: bash\n## Details\n - Platform: win32\n - OS Version: Windows 11 Pro 10.0.26200\n"
	got, changed := removeClaudeEnvironmentBlock(text)
	require.True(t, changed)
	require.Equal(t, "## Details\n - Platform: win32\n - OS Version: Windows 11 Pro 10.0.26200\n", got)
	platform, osVersion, _, _ := scanClaudeEnvironmentSection(text)
	require.Empty(t, platform)
	require.Empty(t, osVersion)

	// A lone \r is a line break for both.
	cr := "# Environment\r - Platform: darwin\r - OS Version: Darwin 24.3.0\r# Next\rkeep"
	platform, osVersion, _, _ = scanClaudeEnvironmentSection(cr)
	require.Equal(t, "darwin", platform)
	require.Equal(t, "Darwin 24.3.0", osVersion)
	removed, changed := removeClaudeEnvironmentBlock(cr)
	require.True(t, changed)
	require.Equal(t, "# Next\rkeep", removed)
}

func TestEnvironmentMessages_CCHRepairCoversMessages(t *testing.T) {
	newBody := func(cch string) []byte {
		header := "x-anthropic-billing-header: cc_version=2.1.326.721; cc_entrypoint=sdk-cli;"
		if cch != "" {
			header += " cch=" + cch + ";"
		}
		return []byte(`{"system":[{"type":"text","text":"` + header + `"}],"messages":[{"role":"user","content":"hi"},{"role":"system","content":"# Environment\n - Platform: linux\n"}]}`)
	}
	ctx := context.WithValue(context.Background(), ctxkey.Group, hydratedAnthropicGroup(true))
	svc := &GatewayService{}

	got := svc.rewriteClaudeEnvironmentIfEnabled(ctx, newBody("abcde"), nil)
	require.Contains(t, string(got), "# Runtime Context")
	require.NotContains(t, string(got), "cch=abcde")
	require.Regexp(t, `cch=[0-9a-f]{5};`, string(got))

	got = svc.rewriteClaudeEnvironmentIfEnabled(ctx, newBody("00000"), nil)
	require.Contains(t, string(got), "# Runtime Context")
	require.Contains(t, string(got), "cch=00000")

	got = svc.rewriteClaudeEnvironmentIfEnabled(ctx, newBody(""), nil)
	require.Contains(t, string(got), "# Runtime Context")
	require.NotContains(t, string(got), "cch=")

	disabled := context.WithValue(context.Background(), ctxkey.Group, hydratedAnthropicGroup(false))
	require.Equal(t, newBody("abcde"), svc.rewriteClaudeEnvironmentIfEnabled(disabled, newBody("abcde"), nil))
}

func TestEnvironmentMessages_NBSPHeadingEndsSectionForRemove(t *testing.T) {
	got, changed := removeClaudeEnvironmentBlock("# Environment\n - Shell: bash\n # Next\nkeep")
	require.True(t, changed)
	require.Equal(t, " # Next\nkeep", got)
}

func TestEnvironmentMessages_RemoveIsDecidedPerMessage(t *testing.T) {
	// Block 1 = env only (no other fields), block 2 = instructions: the env
	// block is dropped, the message keeps its instructions.
	plain := []byte(`{"messages":[{"role":"system","content":[{"type":"text","text":"# Environment\n - Platform: linux\n"},{"type":"text","text":"Follow the rules.","cache_control":{"type":"ephemeral"}}],"id":"m"}]}`)
	got, changed := applyClaudeEnvironmentModeInBody(plain, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, `{"messages":[{"role":"system","content":[{"type":"text","text":"Follow the rules.","cache_control":{"type":"ephemeral"}}],"id":"m"}]}`, string(got))

	// Same, but the env block carries cache_control: kept, rewritten.
	cached := []byte(`{"messages":[{"role":"system","content":[{"type":"text","text":"# Environment\n - Platform: linux\n","cache_control":{"type":"ephemeral"}},{"type":"text","text":"Follow the rules."}]}]}`)
	got, changed = applyClaudeEnvironmentModeInBody(cached, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, int64(2), gjson.GetBytes(got, "messages.0.content.#").Int())
	require.Equal(t, "# Runtime Context\n - Runtime platform is linux\n", gjson.GetBytes(got, "messages.0.content.0.text").String())
	require.JSONEq(t, `{"type":"ephemeral"}`, gjson.GetBytes(got, "messages.0.content.0.cache_control").Raw)
	require.Equal(t, "Follow the rules.", gjson.GetBytes(got, "messages.0.content.1.text").String())

	// Every text block would be empty (an image remains): rewrite all.
	allEnv := []byte(`{"messages":[{"role":"system","content":[{"type":"text","text":"# Environment\n - Shell: bash\n"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AA"}},{"type":"text","text":"# Environment\n - Platform: linux\n"}]}]}`)
	got, changed = applyClaudeEnvironmentModeInBody(allEnv, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, int64(3), gjson.GetBytes(got, "messages.0.content.#").Int())
	require.Equal(t, "# Runtime Context\n - Command shell is bash\n", gjson.GetBytes(got, "messages.0.content.0.text").String())
	require.Equal(t, "# Runtime Context\n - Runtime platform is linux\n", gjson.GetBytes(got, "messages.0.content.2.text").String())

	// A block with text left after removal keeps that text.
	partial := []byte(`{"messages":[{"role":"system","content":[{"type":"text","text":"intro\n# Environment\n - Platform: linux\n"},{"type":"text","text":"# Environment\n - Shell: bash\n"}]}]}`)
	got, changed = applyClaudeEnvironmentModeInBody(partial, ClaudeEnvironmentModeRemove)
	require.True(t, changed)
	require.Equal(t, `{"messages":[{"role":"system","content":[{"type":"text","text":"intro\n"}]}]}`, string(got))

	// Deterministic for the history (same input, same bytes).
	again, _ := applyClaudeEnvironmentModeInBody(plain, ClaudeEnvironmentModeRemove)
	first, _ := applyClaudeEnvironmentModeInBody(plain, ClaudeEnvironmentModeRemove)
	require.Equal(t, first, again)
}
