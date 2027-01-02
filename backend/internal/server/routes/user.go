package routes

import (
	"github.com/Wei-Shaw/sub2api/internal/handler"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// RegisterUserRoutes 注册用户相关路由（需要认证）
func RegisterUserRoutes(
	v1 *gin.RouterGroup,
	h *handler.Handlers,
	jwtAuth middleware.JWTAuthMiddleware,
	settingService *service.SettingService,
) {
	authenticated := v1.Group("")
	authenticated.Use(gin.HandlerFunc(jwtAuth))
	authenticated.Use(middleware.BackendModeUserGuard(settingService))
	{
		// 用户接口
		user := authenticated.Group("/user")
		{
			user.GET("/profile", h.User.GetProfile)
			user.PUT("/password", h.User.ChangePassword)
			user.PUT("", h.User.UpdateProfile)

			// TOTP 双因素认证
			totp := user.Group("/totp")
			{
				totp.GET("/status", h.Totp.GetStatus)
				totp.GET("/verification-method", h.Totp.GetVerificationMethod)
				totp.POST("/send-code", h.Totp.SendVerifyCode)
				totp.POST("/setup", h.Totp.InitiateSetup)
				totp.POST("/enable", h.Totp.Enable)
				totp.POST("/disable", h.Totp.Disable)
			}
		}

		// API Key管理
		keys := authenticated.Group("/keys")
		{
			keys.GET("", h.APIKey.List)
			keys.GET("/:id", h.APIKey.GetByID)
			keys.POST("", h.APIKey.Create)
			keys.PUT("/:id", h.APIKey.Update)
			keys.DELETE("/:id", h.APIKey.Delete)
			// One-time AITP install code for this key (setting aitp_install_code_enabled).
			keys.POST("/:id/install-code", h.AITPInstallCode.Create)
		}

		// 用户可用分组（非管理员接口）
		groups := authenticated.Group("/groups")
		{
			groups.GET("/available", h.APIKey.GetAvailableGroups)
			groups.GET("/rates", h.APIKey.GetUserGroupRates)
			groups.GET("/hosted", h.HostedAccount.ListGroups)
			groups.GET("/:id/account-quota", h.HostedAccount.ListAccounts)
		}

		// 托管号主：归属于本人的上游账号及其用量（只读）
		hosted := authenticated.Group("/hosted")
		{
			hosted.GET("/owned-accounts", h.HostedOwner.ListOwnedAccounts)
			hosted.GET("/owned-accounts/:id/usage", h.HostedOwner.ListOwnedAccountUsage)
			// 号主暂停/恢复/申请下架（只作用于本人当前拥有的号）
			hosted.POST("/owned-accounts/:id/pause", h.HostedSelfOnboard.PauseOwnedAccount)
			hosted.POST("/owned-accounts/:id/resume", h.HostedSelfOnboard.ResumeOwnedAccount)
			hosted.POST("/owned-accounts/:id/withdraw", h.HostedSelfOnboard.WithdrawOwnedAccount)
			// 共享市场：号主在允许档位内上架/下架（P3a，开关 market_enabled）
			hosted.GET("/owned-accounts/:id/market", h.MarketListing.Get)
			hosted.PUT("/owned-accounts/:id/market", h.MarketListing.Put)
			hosted.PUT("/owned-accounts/:id/market/plan", h.MarketListing.PutPlan)
			// 共享市场收益：本人账本、冻结/可用、转入余额（P3a）
			hosted.GET("/earnings", h.MarketEarnings.Summary)
			hosted.GET("/earnings/entries", h.MarketEarnings.Entries)
			hosted.GET("/earnings/daily", h.MarketEarnings.Daily)
			hosted.POST("/earnings/convert", h.MarketEarnings.Convert)
			// 号主提现（BE-1：地址、列表、撤销可用；创建提现在代码里关闭）
			hosted.GET("/payouts/config", h.MarketPayouts.Config)
			hosted.GET("/payouts/destinations", h.MarketPayouts.Destinations)
			hosted.PUT("/payouts/destinations", h.MarketPayouts.SetDestination)
			hosted.POST("/payouts/destinations/revoke", h.MarketPayouts.RevokeDestination)
			hosted.GET("/payouts", h.MarketPayouts.List)
			hosted.POST("/payouts", h.MarketPayouts.Create)
			hosted.POST("/payouts/:id/cancel", h.MarketPayouts.Cancel)
			// 自助上号（开关 hosted_self_onboard_enabled）
			hosted.GET("/self-onboard/config", h.HostedSelfOnboard.Config)
			hosted.POST("/self-onboard/auth-url", h.HostedSelfOnboard.CreateAuthURL)
			hosted.POST("/applications/auth-url", h.HostedSelfOnboard.CreateAuthURL)
			hosted.POST("/applications", h.HostedSelfOnboard.Submit)
			hosted.GET("/applications", h.HostedSelfOnboard.List)
			hosted.POST("/applications/:id/cancel", h.HostedSelfOnboard.Cancel)
		}

		// 使用记录
		usage := authenticated.Group("/usage")
		{
			usage.GET("", h.Usage.List)
			usage.GET("/:id", h.Usage.GetByID)
			usage.GET("/stats", h.Usage.Stats)
			usage.GET("/groups", h.Usage.Groups)
			usage.GET("/analytics", h.Usage.Analytics)
			// User dashboard endpoints
			usage.GET("/dashboard/stats", h.Usage.DashboardStats)
			usage.GET("/dashboard/trend", h.Usage.DashboardTrend)
			usage.GET("/dashboard/models", h.Usage.DashboardModels)
			usage.GET("/dashboard/api-key-breakdown", h.Usage.DashboardAPIKeyBreakdown)
			usage.POST("/dashboard/api-keys-usage", h.Usage.DashboardAPIKeysUsage)
		}

		// 公告（用户可见）
		announcements := authenticated.Group("/announcements")
		{
			announcements.GET("", h.Announcement.List)
			announcements.POST("/:id/read", h.Announcement.MarkRead)
		}

		// 卡密兑换
		redeem := authenticated.Group("/redeem")
		{
			redeem.POST("", h.Redeem.Redeem)
			redeem.GET("/history", h.Redeem.GetHistory)
			// 用户用余额购买兑换码（开关关闭时仍可查看与撤回）
			redeem.GET("/purchases", h.RedeemPurchase.List)
			redeem.POST("/purchases", h.RedeemPurchase.Create)
			redeem.POST("/purchases/:id/revoke", h.RedeemPurchase.Revoke)
		}

		// 用户自助邀请码
		invites := authenticated.Group("/invites")
		{
			invites.GET("", h.UserInvite.Overview)
			invites.POST("", h.UserInvite.Create)
			invites.DELETE("/:code", h.UserInvite.Revoke)
		}

		// 用户订阅
		subscriptions := authenticated.Group("/subscriptions")
		{
			subscriptions.GET("", h.Subscription.List)
			subscriptions.GET("/active", h.Subscription.GetActive)
			subscriptions.GET("/progress", h.Subscription.GetProgress)
			subscriptions.GET("/summary", h.Subscription.GetSummary)
		}
	}
}
