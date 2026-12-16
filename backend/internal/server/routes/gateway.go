package routes

import (
	"net/http"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	pkgopenai "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterGatewayRoutes 注册 API 网关路由（Claude/OpenAI/Gemini 兼容）
func RegisterGatewayRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	apiKeyAuth middleware.APIKeyAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	cfg *config.Config,
) {
	bodyLimit := middleware.RequestBodyLimit(cfg.Gateway.MaxBodySize)
	clientRequestID := middleware.ClientRequestID()
	opsErrorLogger := handler.OpsErrorLoggerMiddleware(opsService)
	endpointNorm := handler.InboundEndpointMiddleware()
	// SAIAI client proof (observe only): must follow API-key auth on every
	// authenticated gateway route; it also strips the proof header.
	clientProof := middleware.ClientProof(h.Client.ProofVerifier())

	// 未分组 Key 拦截中间件（按协议格式区分错误响应）
	requireGroupAnthropic := middleware.RequireGroupAssignment(settingService, middleware.AnthropicErrorWriter)
	requireGroupGoogle := middleware.RequireGroupAssignment(settingService, middleware.GoogleErrorWriter)

	// API网关（Claude API兼容）
	gateway := r.Group("/v1")
	gateway.Use(bodyLimit)
	gateway.Use(clientRequestID)
	gateway.Use(opsErrorLogger)
	gateway.Use(endpointNorm)
	gateway.Use(gin.HandlerFunc(apiKeyAuth))
	gateway.Use(clientProof)
	gateway.Use(rejectRetiredGroupPlatform)
	gateway.Use(requireGroupAnthropic)
	{
		// OpenAI groups use the native Responses API only; Claude Messages is not translated.
		gateway.POST("/messages", func(c *gin.Context) {
			if getGroupPlatform(c) == service.PlatformOpenAI {
				c.JSON(http.StatusNotFound, gin.H{
					"type": "error",
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Messages API is not supported for this platform",
					},
				})
				return
			}
			h.Gateway.Messages(c)
		})
		// /v1/messages/count_tokens: OpenAI groups get 404
		gateway.POST("/messages/count_tokens", func(c *gin.Context) {
			if getGroupPlatform(c) == service.PlatformOpenAI {
				c.JSON(http.StatusNotFound, gin.H{
					"type": "error",
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Token counting is not supported for this platform",
					},
				})
				return
			}
			h.Gateway.CountTokens(c)
		})
		gateway.GET("/models", func(c *gin.Context) {
			if getGroupPlatform(c) == service.PlatformOpenAI && (c.Query("client_version") != "" ||
				pkgopenai.IsCodexOfficialClientByHeaders(c.GetHeader("User-Agent"), c.GetHeader("originator"))) {
				h.OpenAIGateway.CodexModels(c)
				return
			}
			if getGroupPlatform(c) == service.PlatformOpenAI {
				h.OpenAIGateway.OpenAIModels(c)
				return
			}
			h.Gateway.Models(c)
		})
		gateway.GET("/models/:model", func(c *gin.Context) {
			switch getGroupPlatform(c) {
			case service.PlatformOpenAI:
				h.OpenAIGateway.OpenAIModelDetail(c)
			case service.PlatformAnthropic:
				h.Gateway.ModelDetail(c)
			default:
				c.JSON(http.StatusNotFound, gin.H{"type": "error", "error": gin.H{"type": "not_found_error", "message": "model: " + c.Param("model")}})
			}
		})
		gateway.GET("/usage", h.Gateway.Usage)
		// OpenAI Responses API
		gateway.POST("/responses", h.OpenAIGateway.Responses)
		gateway.POST("/responses/*subpath", h.OpenAIGateway.Responses)
		gateway.GET("/responses", h.OpenAIGateway.ResponsesWebSocket)
		gateway.POST("/images/generations", h.OpenAIGateway.ImagesGenerations)
		gateway.POST("/images/edits", h.OpenAIGateway.ImagesEdits)
		// Standalone official Codex image_gen uses its native JSON endpoint.
		gateway.POST("/codex/images/generations", h.OpenAIGateway.CodexImagesGenerations)
		gateway.POST("/codex/images/edits", h.OpenAIGateway.CodexImagesEdits)
		// 透传哲学：ChatGPT OAuth 订阅后端不存在 /v1/chat/completions 接口；
		// 中转层不再做 chat_completions → /responses 的协议翻译。
		// 第三方非 codex 客户端如需对接 OAuth 订阅，请自行包一层适配。
	}

	// Gemini 原生 API 兼容层（Gemini SDK/CLI 直连）
	gemini := r.Group("/v1beta")
	gemini.Use(bodyLimit)
	gemini.Use(clientRequestID)
	gemini.Use(opsErrorLogger)
	gemini.Use(endpointNorm)
	gemini.Use(middleware.APIKeyAuthWithSubscriptionGoogle(apiKeyService, subscriptionService, cfg))
	gemini.Use(clientProof)
	gemini.Use(rejectRetiredGroupPlatform)
	gemini.Use(requireGroupGoogle)
	{
		gemini.GET("/models", h.Gateway.GeminiV1BetaListModels)
		gemini.GET("/models/:model", h.Gateway.GeminiV1BetaGetModel)
		// Gin treats ":" as a param marker, but Gemini uses "{model}:{action}" in the same segment.
		gemini.POST("/models/*modelAction", h.Gateway.GeminiV1BetaModels)
	}

	// OpenAI Responses API（不带v1前缀的别名）
	r.POST("/responses", bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), clientProof, rejectRetiredGroupPlatform, requireGroupAnthropic, h.OpenAIGateway.Responses)
	r.POST("/responses/*subpath", bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), clientProof, rejectRetiredGroupPlatform, requireGroupAnthropic, h.OpenAIGateway.Responses)
	r.GET("/responses", bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), clientProof, rejectRetiredGroupPlatform, requireGroupAnthropic, h.OpenAIGateway.ResponsesWebSocket)
	r.GET("/backend-api/codex/models", bodyLimit, clientRequestID, opsErrorLogger, endpointNorm, gin.HandlerFunc(apiKeyAuth), clientProof, rejectRetiredGroupPlatform, requireGroupAnthropic, h.OpenAIGateway.CodexModels)
	// Experimental native ChatGPT Chat protocol. This route is disabled by
	// default in the handler and is enabled only in isolated staging.
	chatgpt := r.Group("/chatgpt/backend-api")
	chatgpt.Use(bodyLimit)
	chatgpt.Use(clientRequestID)
	chatgpt.Use(opsErrorLogger)
	chatgpt.Use(gin.HandlerFunc(apiKeyAuth))
	chatgpt.Use(clientProof)
	chatgpt.Use(rejectRetiredGroupPlatform)
	chatgpt.Use(requireGroupAnthropic)
	{
		chatgpt.GET("/models", h.OpenAIGateway.ChatGPTModels)
		chatgpt.GET("/ios/attestation_challenge", h.OpenAIGateway.ChatGPTAttestationChallenge)
		chatgpt.POST("/devicecheck", h.OpenAIGateway.ChatGPTDeviceCheck)
		chatgpt.GET("/celsius/ws/user", h.OpenAIGateway.ChatGPTUpdatesBootstrap)
		chatgpt.GET("/saiai/chat-updates", h.OpenAIGateway.ChatGPTUpdatesWebSocket)
		chatgpt.GET("/conversation/:conversation_id", h.OpenAIGateway.ChatGPTConversationRead)
		chatgpt.GET("/conversations/search", h.OpenAIGateway.ChatGPTConversationSearch)
		chatgpt.GET("/conversations/:conversation_id", h.OpenAIGateway.ChatGPTConversationRead)
		chatgpt.GET("/conversations/:conversation_id/messages", h.OpenAIGateway.ChatGPTConversationRead)
		chatgpt.POST("/f/conversation", h.OpenAIGateway.ChatGPTConversation)
		chatgpt.POST("/f/conversation/*subpath", h.OpenAIGateway.ChatGPTConversation)
		chatgpt.POST("/conversation/init", h.OpenAIGateway.ChatGPTConversation)
		chatgpt.POST("/sentinel/chat-requirements/prepare", h.OpenAIGateway.ChatGPTConversation)
		chatgpt.POST("/files", h.OpenAIGateway.ChatGPTUpload)
		chatgpt.POST("/files/process_upload_stream", h.OpenAIGateway.ChatGPTUpload)
		chatgpt.POST("/estuary/upload_content_bytes", h.OpenAIGateway.ChatGPTUpload)
		chatgpt.GET("/files/download/:file_id", h.OpenAIGateway.ChatGPTFileDownload)
		chatgpt.GET("/estuary/content", h.OpenAIGateway.ChatGPTEstuaryContent)
	}
	r.POST("/chatgpt/api/estuary/upload_content_bytes", bodyLimit, clientRequestID, opsErrorLogger,
		gin.HandlerFunc(apiKeyAuth), clientProof, rejectRetiredGroupPlatform, requireGroupAnthropic, h.OpenAIGateway.ChatGPTUpload)
}

func rejectRetiredGroupPlatform(c *gin.Context) {
	// Ungrouped keys have no group platform ("") and keep their existing
	// strategy; any other platform outside the whitelist is refused here so
	// it never reaches a handler's default (Claude) branch.
	if platform := getGroupPlatform(c); platform != "" && !service.IsSupportedPlatform(platform) {
		c.AbortWithStatusJSON(http.StatusGone, gin.H{
			"error": gin.H{
				"type":    "platform_retired",
				"message": "This platform has been retired and is no longer available.",
			},
		})
		return
	}
	c.Next()
}

// getGroupPlatform extracts the group platform from the API Key stored in context.
func getGroupPlatform(c *gin.Context) string {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey.Group == nil {
		return ""
	}
	return apiKey.Group.Platform
}
