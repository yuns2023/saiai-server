package service

import "strconv"

// OpenAITokenCacheKey 生成 OpenAI OAuth 账号的缓存键
// 格式: "openai:account:{account_id}"
func OpenAITokenCacheKey(account *Account) string {
	return "openai:account:" + strconv.FormatInt(account.ID, 10)
}

// ClaudeTokenCacheKey 生成 Claude (Anthropic) OAuth 账号的缓存键
// 格式: "claude:account:{account_id}"
func ClaudeTokenCacheKey(account *Account) string {
	return "claude:account:" + strconv.FormatInt(account.ID, 10)
}

// AntigravityTokenCacheKey generates the cache/lock key for an Antigravity OAuth account.
// Format: "antigravity:account:{account_id}"
func AntigravityTokenCacheKey(account *Account) string {
	return "antigravity:account:" + strconv.FormatInt(account.ID, 10)
}

// GrokTokenCacheKey generates the cache/lock key for a Grok OAuth account.
// Format: "grok:account:{account_id}"
func GrokTokenCacheKey(account *Account) string {
	return "grok:account:" + strconv.FormatInt(account.ID, 10)
}
