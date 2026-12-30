package routes

import (
	"net/http"
	"net/url"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	pkgopenai "github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterGatewayRoutes 注册 API 网关路由（Claude/OpenAI）
func RegisterGatewayRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	apiKeyAuth middleware.APIKeyAuthMiddleware,
	// The API key and subscription services were only used by the removed
	// Gemini /v1beta auth chain; kept in the signature to avoid churn.
	_ *service.APIKeyService,
	_ *service.SubscriptionService,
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

	// V2-B01: Private sub-engine for the 6 exact Antigravity colon RPC paths.
	// gin v1.9.1 treats ':' as a wildcard parameter inside radix trees, so we
	// NEVER register colon paths on r and NEVER expose the internal paths on r.
	if h.AntigravityGateway != nil {
		agEngine := buildAntigravitySubEngine(h.AntigravityGateway, clientRequestID, opsErrorLogger, endpointNorm, apiKeyAuth, clientProof)
		r.Use(antigravityExactDispatchMiddleware(h.AntigravityGateway, agEngine))
	} else {
		r.Use(antigravityExactDispatchMiddleware(nil, nil))
	}

	// Dedicated Grok subscription OAuth gateway (/grok/v1/*).
	// Gate 1 runs BEFORE auth, DB, or service calls so disabled switch fails closed with 404.
	grokGateway := r.Group("/grok/v1")
	grokGateway.Use(grokGatewayGateMiddleware(h.GrokGateway))
	grokGateway.Use(bodyLimit)
	grokGateway.Use(clientRequestID)
	grokGateway.Use(opsErrorLogger)
	grokGateway.Use(endpointNorm)
	grokGateway.Use(gin.HandlerFunc(apiKeyAuth))
	grokGateway.Use(clientProof)
	grokGateway.Use(requireGrokGroup)
	{
		if h.GrokGateway != nil {
			grokGateway.POST("/responses", h.GrokGateway.Responses)
			grokGateway.POST("/chat/completions", h.GrokGateway.ChatCompletions)
			grokGateway.POST("/messages", h.GrokGateway.Messages)
			grokGateway.GET("/settings", h.GrokGateway.Settings)
			grokGateway.GET("/models", h.GrokGateway.Models)
			grokGateway.GET("/models-v2", h.GrokGateway.ModelsV2)
			grokGateway.GET("/storage/limits", h.GrokGateway.StorageLimits)
		} else {
			grokDisabled := func(c *gin.Context) {
				c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
					"error": gin.H{
						"type":    "not_found_error",
						"message": "Grok gateway is disabled",
					},
				})
			}
			grokGateway.POST("/responses", grokDisabled)
			grokGateway.POST("/chat/completions", grokDisabled)
			grokGateway.POST("/messages", grokDisabled)
			grokGateway.GET("/settings", grokDisabled)
			grokGateway.GET("/models", grokDisabled)
			grokGateway.GET("/models-v2", grokDisabled)
			grokGateway.GET("/storage/limits", grokDisabled)
		}
	}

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
	platform := getGroupPlatform(c)
	if platform == "" || service.IsSupportedPlatform(platform) {
		c.Next()
		return
	}
	if service.IsRetiredPlatform(platform) {
		c.AbortWithStatusJSON(http.StatusGone, gin.H{
			"error": gin.H{
				"type":    "platform_retired",
				"message": "This platform has been retired and is no longer available.",
			},
		})
		return
	}
	// Unknown platform (never existed / typo): a configuration error, not a
	// retirement. Antigravity with its platform switch on also ends here: no
	// Claude/OpenAI route serves an antigravity group (its own entry is
	// PR-G3), so it is refused explicitly instead of reaching a handler.
	c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
		"error": gin.H{
			"type":    "platform_unsupported",
			"message": "This group's platform is not supported.",
		},
	})
}

// getGroupPlatform extracts the group platform from the API Key stored in context.
func getGroupPlatform(c *gin.Context) string {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey.Group == nil {
		return ""
	}
	return apiKey.Group.Platform
}

type antigravityEndpointSpec struct {
	externalPath string
	internalPath string
	allowAltSSE  bool
}

var antigravityEndpointSpecs = map[string]antigravityEndpointSpec{
	service.AntigravityEndpointStreamGenerateContent: {
		externalPath: service.AntigravityEndpointStreamGenerateContent,
		internalPath: "/stream-generate-content",
		allowAltSSE:  true,
	},
	service.AntigravityEndpointLoadCodeAssist: {
		externalPath: service.AntigravityEndpointLoadCodeAssist,
		internalPath: "/load-code-assist",
	},
	service.AntigravityEndpointFetchAvailableModels: {
		externalPath: service.AntigravityEndpointFetchAvailableModels,
		internalPath: "/fetch-available-models",
	},
	service.AntigravityEndpointFetchAdminControls: {
		externalPath: service.AntigravityEndpointFetchAdminControls,
		internalPath: "/fetch-admin-controls",
	},
	service.AntigravityEndpointListExperiments: {
		externalPath: service.AntigravityEndpointListExperiments,
		internalPath: "/list-experiments",
	},
	service.AntigravityEndpointRetrieveUserQuotaSummary: {
		externalPath: service.AntigravityEndpointRetrieveUserQuotaSummary,
		internalPath: "/retrieve-user-quota-summary",
	},
}

func buildAntigravitySubEngine(
	agHandler *handler.AntigravityGatewayHandler,
	clientRequestID gin.HandlerFunc,
	opsErrorLogger gin.HandlerFunc,
	endpointNorm gin.HandlerFunc,
	apiKeyAuth middleware.APIKeyAuthMiddleware,
	clientProof gin.HandlerFunc,
) *gin.Engine {
	sub := gin.New()
	sub.Use(clientRequestID)
	sub.Use(opsErrorLogger)
	sub.Use(endpointNorm)
	sub.Use(gin.HandlerFunc(apiKeyAuth))
	sub.Use(clientProof)
	sub.Use(requireAntigravityGroup)
	sub.POST("/stream-generate-content", agHandler.StreamGenerateContent)
	sub.POST("/load-code-assist", agHandler.LoadCodeAssist)
	sub.POST("/fetch-available-models", agHandler.FetchAvailableModels)
	sub.POST("/fetch-admin-controls", agHandler.FetchAdminControls)
	sub.POST("/list-experiments", agHandler.ListExperiments)
	sub.POST("/retrieve-user-quota-summary", agHandler.RetrieveUserQuotaSummary)
	return sub
}

func antigravityExactDispatchMiddleware(agHandler *handler.AntigravityGatewayHandler, agEngine *gin.Engine) gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request == nil || c.Request.URL == nil || c.Request.Method != http.MethodPost {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		spec, ok := antigravityEndpointSpecs[path]
		if !ok {
			c.Next()
			return
		}
		// Reject percent-encoded colon or other RawPath mismatches (keep native router 404).
		if c.Request.URL.RawPath != "" && c.Request.URL.RawPath != path {
			c.Next()
			return
		}
		// Gate 1 (I02): disabled switch -> 404 before any auth, DB, or service call.
		if !service.AntigravityGatewayEnabled() || agHandler == nil || agEngine == nil {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"error": gin.H{
					"type":    "not_found_error",
					"message": "Antigravity gateway is disabled",
				},
			})
			return
		}
		// Gate 2 (S01): strict query parameter allowlist.
		if !validateAntigravityQuery(c.Request.URL.RawQuery, spec.allowAltSSE) {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
				"error": gin.H{
					"type":    "invalid_request_error",
					"message": "Invalid query parameters",
				},
			})
			return
		}
		// Shallow clone request, rewrite path to private colon-free route, and
		// preserve the external inbound endpoint path via context (V2-B01).
		cloned := c.Request.Clone(handler.WithRawInboundEndpoint(c.Request.Context(), spec.externalPath))
		cloned.URL.Path = spec.internalPath
		cloned.URL.RawPath = ""
		agEngine.ServeHTTP(c.Writer, cloned)
		c.Abort()
	}
}

func validateAntigravityQuery(rawQuery string, allowAltSSE bool) bool {
	if rawQuery == "" {
		return true
	}
	if !allowAltSSE {
		return false
	}
	values, err := url.ParseQuery(rawQuery)
	if err != nil {
		return false
	}
	if len(values) != 1 {
		return false
	}
	altVals, ok := values["alt"]
	if !ok || len(altVals) != 1 || altVals[0] != "sse" {
		return false
	}
	return true
}

func requireAntigravityGroup(c *gin.Context) {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{
				"type":    "authentication_error",
				"message": "Unauthorized",
			},
		})
		return
	}
	if apiKey.GroupID == nil || *apiKey.GroupID <= 0 ||
		apiKey.Group == nil || apiKey.Group.ID != *apiKey.GroupID ||
		!apiKey.Group.IsActive() ||
		apiKey.Group.Platform != service.PlatformAntigravity ||
		apiKey.Group.MarketTier || apiKey.Group.HostedUsageEnabled ||
		apiKey.SmartSwitchOriginalGroupID != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "permission_error",
				"message": "This API key is not bound to an eligible Antigravity group",
			},
		})
		return
	}
	if apiKey.Group.IsSubscriptionType() {
		sub, subOK := middleware.GetSubscriptionFromContext(c)
		if !subOK || sub == nil || sub.UserID != apiKey.User.ID || sub.GroupID != apiKey.Group.ID {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{
					"type":    "subscription_error",
					"message": "Active subscription required",
				},
			})
			return
		}
	}
	c.Next()
}

func grokGatewayGateMiddleware(grokHandler *handler.GrokGatewayHandler) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !service.GrokGatewayEnabled() || grokHandler == nil {
			c.AbortWithStatusJSON(http.StatusNotFound, gin.H{
				"error": gin.H{
					"type":    "not_found_error",
					"message": "Grok gateway is disabled",
				},
			})
			return
		}
		c.Next()
	}
}

func requireGrokGroup(c *gin.Context) {
	apiKey, ok := middleware.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil || apiKey.User == nil {
		c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
			"error": gin.H{
				"type":    "authentication_error",
				"message": "Unauthorized",
			},
		})
		return
	}
	if apiKey.Group == nil || apiKey.Group.Platform != service.PlatformGrok {
		c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": "This API key group does not belong to the grok platform",
			},
		})
		return
	}
	if apiKey.GroupID == nil || *apiKey.GroupID <= 0 ||
		apiKey.Group.ID != *apiKey.GroupID ||
		!apiKey.Group.IsActive() ||
		apiKey.Group.MarketTier || apiKey.Group.HostedUsageEnabled ||
		apiKey.SmartSwitchOriginalGroupID != nil {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"error": gin.H{
				"type":    "permission_error",
				"message": "This API key is not bound to an eligible Grok group",
			},
		})
		return
	}
	if apiKey.Group.IsSubscriptionType() {
		sub, subOK := middleware.GetSubscriptionFromContext(c)
		if !subOK || sub == nil || sub.UserID != apiKey.User.ID || sub.GroupID != apiKey.Group.ID {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": gin.H{
					"type":    "subscription_error",
					"message": "Active subscription required",
				},
			})
			return
		}
	}
	c.Next()
}
