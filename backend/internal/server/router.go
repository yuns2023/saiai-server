package server

import (
	"context"
	"log"
	"os"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/server/routes"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/web"

	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const frameSrcRefreshTimeout = 5 * time.Second

// SetupRouter 配置路由器中间件和路由
func SetupRouter(
	r *gin.Engine,
	handlers *handler.Handlers,
	jwtAuth middleware2.JWTAuthMiddleware,
	adminAuth middleware2.AdminAuthMiddleware,
	apiKeyAuth middleware2.APIKeyAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	cfg *config.Config,
	redisClient *redis.Client,
) *gin.Engine {
	// 缓存 iframe 页面的 origin 列表，用于动态注入 CSP frame-src
	var cachedFrameOrigins atomic.Pointer[[]string]
	emptyOrigins := []string{}
	cachedFrameOrigins.Store(&emptyOrigins)

	refreshFrameOrigins := func() {
		ctx, cancel := context.WithTimeout(context.Background(), frameSrcRefreshTimeout)
		defer cancel()
		origins, err := settingService.GetFrameSrcOrigins(ctx)
		if err != nil {
			// 获取失败时保留已有缓存，避免 frame-src 被意外清空
			return
		}
		cachedFrameOrigins.Store(&origins)
	}
	refreshFrameOrigins() // 启动时初始化

	// 应用中间件
	r.Use(middleware2.RequestLogger())
	r.Use(middleware2.Logger())
	// HTTP 流量全量 trace：仅当 SAIAI_HTTP_TRACE=1 时生效，否则零开销。
	// 必须在 RequestLogger 之后以便从 ctx 拿到 trace_id。
	r.Use(middleware2.HTTPTrace())
	r.Use(middleware2.CORS(cfg.CORS))
	r.Use(middleware2.SecurityHeaders(cfg.Security.CSP, func() []string {
		if p := cachedFrameOrigins.Load(); p != nil {
			return *p
		}
		return nil
	}))
	// Keep liveness and the public maintenance message available while
	// rejecting new business/API requests during an upgrade.
	r.Use(middleware2.MaintenanceMode(settingService))
	// One client brand snapshot per request (empty settings = original texts).
	r.Use(middleware2.ClientBrand(settingService))

	// Serve embedded frontend with settings injection if available
	if web.HasEmbeddedFrontend() {
		clientDir := os.Getenv("SAIAI_CLIENT_DIR")
		if clientDir == "" {
			clientDir = os.Getenv("SAIAI_CLI_DIR")
		}
		userUI, err := web.ParseUserUI(cfg.Server.UserUI)
		if err != nil {
			log.Fatalf("Invalid server.user_ui: %v", err)
		}
		frontendServer, err := web.NewFrontendServerWithOptions(settingService, web.FrontendOptions{
			CLIDir:         clientDir,
			TrustedProxies: cfg.Server.TrustedProxies,
			UserUI:         userUI,
		})
		if err != nil && userUI != web.UserUIClassic {
			// The legacy fallback only knows the classic build and would quietly
			// put the old customer pages back on an AOG site.
			log.Fatalf("Failed to start %s user UI: %v", userUI, err)
		}
		if err != nil {
			log.Printf("Warning: Failed to create frontend server with settings injection: %v, using legacy mode", err)
			r.Use(web.ServeEmbeddedFrontend())
			settingService.SetOnUpdateCallback(refreshFrameOrigins)
		} else {
			// Dedicated HTML cache invalidation callback avoids extra CSP DB reads
			// when only runtime visibility switches change (e.g., Antigravity).
			settingService.SetOnHTMLCacheInvalidateCallback(frontendServer.InvalidateCache)
			// Register combined callback: invalidate HTML cache + refresh frame origins
			settingService.SetOnUpdateCallback(func() {
				frontendServer.InvalidateCache()
				refreshFrameOrigins()
			})
			r.Use(frontendServer.Middleware())
		}
	} else {
		settingService.SetOnUpdateCallback(refreshFrameOrigins)
	}

	// 注册路由
	registerRoutes(r, handlers, jwtAuth, adminAuth, apiKeyAuth, apiKeyService, subscriptionService, opsService, settingService, cfg, redisClient)

	return r
}

// registerRoutes 注册所有 HTTP 路由
func registerRoutes(
	r *gin.Engine,
	h *handler.Handlers,
	jwtAuth middleware2.JWTAuthMiddleware,
	adminAuth middleware2.AdminAuthMiddleware,
	apiKeyAuth middleware2.APIKeyAuthMiddleware,
	apiKeyService *service.APIKeyService,
	subscriptionService *service.SubscriptionService,
	opsService *service.OpsService,
	settingService *service.SettingService,
	cfg *config.Config,
	redisClient *redis.Client,
) {
	// 通用路由（健康检查、状态等）
	routes.RegisterCommonRoutes(r)
	routes.RegisterAITPInstallCodeRoutes(r, h)

	// API v1
	v1 := r.Group("/api/v1")

	// 注册各模块路由
	routes.RegisterAuthRoutes(v1, h, jwtAuth, redisClient, settingService)
	routes.RegisterClientRoutes(v1, h, apiKeyAuth)
	routes.RegisterUserRoutes(v1, h, jwtAuth, settingService)
	routes.RegisterAdminRoutes(v1, h, adminAuth)
	routes.RegisterPaymentRoutes(v1, h, jwtAuth, adminAuth, settingService)
	routes.RegisterCryptoPayRoutes(v1, h, jwtAuth, adminAuth, settingService)
	routes.RegisterGatewayRoutes(r, h, apiKeyAuth, apiKeyService, subscriptionService, opsService, settingService, cfg)
}
