package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(middleware.PublicKeyUsageRequestBounds())
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.AccessTokenAudit())
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	apiRouter.GET("/instance-health", middleware.DisableCache(), middleware.InstanceHealthRateLimit(), controller.GetInstanceHealth)
	// Edge worker node API (R74): authenticated by short-lived node tokens bound
	// to the instance list, never by cookies or access tokens. Body limits are
	// enforced per endpoint (4 KiB, 1 MiB for usage ingest).
	{
		edgeNodeRoute := apiRouter.Group("/edge-node", middleware.DisableCache())
		edgeNodeRoute.Use(middleware.GlobalAPIRateLimit())
		edgeNodeRoute.POST("/handshake", controller.EdgeNodeHandshake)
		edgeNodeRoute.GET("/snapshot", controller.EdgeNodeSnapshot)
		edgeNodeRoute.POST("/leases", controller.EdgeNodeLeaseAcquire)
		edgeNodeRoute.POST("/leases/:lease_id/renew", controller.EdgeNodeLeaseRenew)
		edgeNodeRoute.DELETE("/leases/:lease_id", controller.EdgeNodeLeaseRelease)
		edgeNodeRoute.POST("/usage", controller.EdgeNodeUsageIngest)
	}
	apiRouter.Use(middleware.GlobalAPIRateLimit())
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()
	{
		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.POST("/key-usage/lookup", middleware.DisableCache(), middleware.PublicKeyUsageIPLimit(), controller.LookupPublicKeyUsage)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/official-status", controller.GetOfficialServiceStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		apiRouter.GET("/status/test", middleware.AdminAuth(), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		noticeRoute := apiRouter.Group("/notice", middleware.DisableCache())
		noticeRoute.GET("/stats", middleware.TryUserAuth(), controller.GetNoticeStats)
		noticeWriteRoute := noticeRoute.Group("", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("notice"))
		noticeWriteRoute.POST("/read", controller.ReadNotice)
		noticeWriteRoute.POST("/like", controller.SetNoticeLike)
		noticeWriteRoute.DELETE("/like", controller.SetNoticeLike)
		announcementRoute := apiRouter.Group("/announcements", middleware.DisableCache())
		announcementRoute.GET("/stats", middleware.TryUserAuth(), controller.GetAnnouncementStats)
		announcementWriteRoute := announcementRoute.Group("", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("announcements"))
		announcementWriteRoute.POST("/:id/read", controller.ReadAnnouncement)
		announcementWriteRoute.POST("/:id/like", controller.SetAnnouncementLike)
		announcementWriteRoute.DELETE("/:id/like", controller.SetAnnouncementLike)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.DisableCache(), middleware.HeaderNavModuleAuth("pricing"), controller.GetPricing)
		perfMetricsRoute := apiRouter.Group("/perf-metrics")
		perfMetricsRoute.Use(middleware.DisableCache(), middleware.HeaderNavModulePublicOrUserAuth("pricing"))
		{
			perfMetricsRoute.GET("/summary", controller.GetPerfMetricsSummary)
			perfMetricsRoute.GET("", controller.GetPerfMetrics)
		}
		apiRouter.GET("/rankings", middleware.HeaderNavModuleAuth("rankings"), controller.GetRankings)
		apiRouter.GET("/rankings/model-usage", middleware.DisableCache(), middleware.HeaderNavModulePublicOrUserAuth("rankings"), controller.GetRankingModelUsage)
		apiRouter.GET("/status/instances", middleware.DisableCache(), middleware.UserAuth(), controller.GetInstanceResourceSummary)
		apiRouter.GET("/verification", middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.LoginAttemptRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.LoginAttemptRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard.
		// Login alternatives share one IP budget; client intent cannot select a
		// new scope by changing an OAuth provider, flow token or request body.
		apiRouter.POST("/oauth/state", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), anonymousRequestBodyLimit, controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindStart)
		apiRouter.POST("/oauth/email/bind/resend", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindResend)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.DisableCache(), controller.EmailBind)
		// WeChat uses its existing authorization-code service.
		apiRouter.GET("/oauth/wechat", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat", middleware.LoginAttemptRateLimit(), anonymousRequestBodyLimit, middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.POST("/oauth/telegram/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.GET("/oauth/telegram/bind/:flow_token", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO, Telegram) - unified route
		apiRouter.GET("/oauth/:provider", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.GET("/verify/methods", middleware.UserAuth(), middleware.DisableCache(), controller.GetVerificationMethods)
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/auth/refresh", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimitFor(middleware.CriticalScopeRefresh), middleware.DisableCache(), controller.RefreshAuth)
			userRoute.POST("/auth/logout", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimitFor(middleware.CriticalScopeLogout), middleware.DisableCache(), controller.AuthLogout)
			userRoute.POST("/register", middleware.CriticalRateLimitFor(middleware.CriticalScopeRegistration), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.GET("/login/encryption-key", middleware.DisableCache(), controller.GetPasswordEncryptionKey)
			userRoute.POST("/login", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/login/verify", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.VerifyLogin)
			userRoute.POST("/login/passkey/begin", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyBegin)
			userRoute.POST("/login/passkey/finish", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyFinish)
			userRoute.POST("/passkey/login/begin", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.LoginAttemptRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.POST("/epay/notify", anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/epay/notify", controller.EpayNotify)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.DisableCache(), middleware.UserAuth())
			{
				selfRoute.GET("/sessions", middleware.DisableCache(), controller.GetLoginSessions)
				selfRoute.DELETE("/sessions/:sid", middleware.DisableCache(), controller.DeleteLoginSession)
				selfRoute.POST("/sessions/revoke-others", middleware.DisableCache(), controller.RevokeOtherLoginSessions)
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.PUT("/self", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.UpdateSelf)
				selfRoute.DELETE("/self", middleware.DisableCache(), controller.DeleteSelf)
				accessTokenRoute := selfRoute.Group("/access_tokens")
				accessTokenRoute.Use(middleware.DisableCache())
				{
					accessTokenRoute.GET("", controller.ListAccessTokens)
					accessTokenRoute.GET("/catalog", controller.GetAccessTokenCatalog)
					accessTokenRoute.GET("/scopes", controller.GetAccessTokenScopes)
					accessTokenRoute.POST("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.CreateAccessToken)
					accessTokenRoute.PATCH("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.UpdateAccessToken)
					accessTokenRoute.DELETE("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.DeleteAccessToken)
					accessTokenRoute.DELETE("/legacy", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.RevokeLegacyAccessToken)
				}
				selfRoute.GET("/login-verification", controller.GetLoginVerificationPreference)
				selfRoute.PUT("/login-verification", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("security-verification"), controller.UpdateLoginVerificationPreference)
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", middleware.DisableCache(), controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/waffo/amount", controller.RequestWaffoAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/waffo-pancake/amount", controller.RequestWaffoPancakeAmount)
				selfRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPancakePay)
				selfRoute.POST("/aff_transfer", middleware.UserCriticalRateLimit("aff-transfer"), controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Setup2FA)
				selfRoute.POST("/2fa/enable", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Enable2FA)
				selfRoute.POST("/2fa/disable", middleware.DisableCache(), controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", middleware.DisableCache(), controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", controller.GetAllUsers)
				adminRoute.GET("/topup", controller.GetAllTopUps)
				adminRoute.POST("/topup/complete", controller.AdminCompleteTopUp)
				adminRoute.GET("/search", controller.SearchUsers)
				adminRoute.GET("/:id/oauth/bindings", controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", controller.UnbindCustomOAuthByAdmin)
				adminRoute.DELETE("/:id/bindings/:binding_type", controller.AdminClearUserBinding)
				adminRoute.GET("/:id", controller.GetUser)
				adminRoute.POST("/", controller.CreateUser)
				adminRoute.POST("/manage", controller.ManageUser)
				adminRoute.PUT("/", controller.UpdateUser)
				adminRoute.DELETE("/:id", controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", controller.AdminResetPasskey)
				adminRoute.GET("/:id/rate_limit", controller.GetUserRateLimit)
				adminRoute.PUT("/:id/rate_limit", controller.UpdateUserRateLimit)
				adminRoute.DELETE("/:id/rate_limit", controller.DeleteUserRateLimit)
				adminRoute.POST("/rate_limit/clear_group", controller.ClearGroupUserRateLimits)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", controller.AdminDisable2FA)
			}
		}

		// Subscription billing (plans, purchase, admin management)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/plans", controller.GetSubscriptionPlans)
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/balance/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestBalancePay)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestWaffoPancakePay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.GET("/active-users", controller.AdminListEffectiveUserSubscriptions)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)
			subscriptionAdminRoute.POST("/plans/:id/subscriptions/reset", controller.AdminResetPlanSubscriptions)

			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/users/:id/subscriptions/reset", controller.AdminResetUserSubscriptionsByPlan)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.GET("/log_storage", middleware.DisableCache(), controller.GetLogStorageSummary)
			optionRoute.GET("/request_policy", controller.GetRequestPolicy)
			optionRoute.PATCH("/request_policy", controller.UpdateRequestPolicy)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.PUT("/batch", controller.UpdateOptionsBatch)
			optionRoute.PUT("/passkey/domains", controller.UpdatePasskeyDomains)
			optionRoute.GET("/model_pricing", controller.GetModelPricingConfig)
			optionRoute.GET("/model_pricing/issues", controller.GetModelPricingIssues)
			optionRoute.PATCH("/model_pricing", controller.UpdateModelPricingConfig)
			optionRoute.POST("/model_pricing/convert", controller.PreviewModelPricingConversion)
			optionRoute.POST("/model_pricing/preview", controller.PreviewModelPricing)
			optionRoute.POST("/payment_compliance", controller.ConfirmPaymentCompliance)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.GET("/waffo-pancake/catalog", controller.ListWaffoPancakeCatalog)
			optionRoute.POST("/waffo-pancake/pair", controller.CreateWaffoPancakePair)
			optionRoute.POST("/waffo-pancake/save", controller.SaveWaffoPancake)
			optionRoute.POST("/waffo-pancake/subscription-product", controller.CreateWaffoPancakeSubscriptionProduct)
			optionRoute.GET("/waffo-pancake/subscription-product-options", controller.ListWaffoPancakeSubscriptionProductOptions)
		}

		accountRoute := apiRouter.Group("/account", middleware.DisableCache(), middleware.RootAuth())
		{
			accountRoute.GET("/", controller.ListAccounts)
			accountRoute.GET("/credentials", controller.ListAccountCredentials)
			accountRoute.GET("/groups", controller.ListAccountGroups)
			accountRoute.GET("/export", middleware.CriticalRateLimit(), controller.ExportAccounts)
			accountRoute.GET("/:id", controller.GetAccount)
			accountWriteRoute := accountRoute.Group("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("upstream-accounts"))
			accountWriteRoute.POST("/", controller.CreateAccount)
			accountWriteRoute.PATCH("/credentials/metadata", controller.PatchAccountCredentialsMetadata)
			accountWriteRoute.PUT("/:id", controller.UpdateAccount)
			accountWriteRoute.DELETE("/:id", controller.DeleteAccount)
			accountWriteRoute.POST("/import", controller.ImportAccounts)
			accountWriteRoute.POST("/import/credentials", controller.ImportAccountCredentials)
			accountWriteRoute.GET("/export/credentials", controller.ExportAccountCredentials)
			accountWriteRoute.POST("/batch/delete", controller.BatchDeleteAccounts)
			accountWriteRoute.POST("/batch/clear-error", controller.BatchClearAccountErrors)
			accountWriteRoute.POST("/batch/update-credentials", controller.BatchUpdateAccountCredentials)
			accountWriteRoute.POST("/batch/refresh-usage", controller.BatchRefreshAccountUsage)
			accountWriteRoute.POST("/:id/usage", controller.RefreshAccountUsage)
			accountWriteRoute.POST("/:id/test", controller.TestAccount)
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance")
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		// CPU/allocation sampling for the long-context diagnosis. Off unless
		// ENABLE_PPROF_DIAGNOSTICS=true, root-only, one job at a time. NoStore runs
		// before RootAuth so even a rejection (401/403) is uncacheable; profile
		// data describes the process and must never be replayed from a shared
		// cache. It is a separate group so no other /performance route changes.
		profileRoute := apiRouter.Group("/performance/profile", middleware.DisableCache(), middleware.RootAuth())
		{
			profileRoute.GET("", controller.GetProfileDiagnostics)
			profileRoute.POST("", controller.StartProfileDiagnostics)
			profileRoute.POST("/cancel", controller.CancelProfileDiagnostics)
			profileRoute.GET("/:id/download", controller.DownloadProfileDiagnostics)
			profileRoute.DELETE("/:id", controller.DeleteProfileDiagnostics)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		taskPluginRoute := apiRouter.Group("/plugin/task")
		taskPluginRoute.Use(middleware.RootAuth())
		{
			taskPluginRoute.GET("", controller.ListTaskPlugins)
			taskPluginRoute.POST("", controller.UploadTaskPlugin)
			taskPluginRoute.PUT("", controller.UploadTaskPlugin)
			taskPluginRoute.GET("/runtime/status", controller.GetTaskPluginRuntime)
			taskPluginRoute.GET("/marketplace/sources", controller.GetTaskPluginMarketplaceSources)
			taskPluginRoute.PUT("/marketplace/sources", controller.UpdateTaskPluginMarketplaceSources)
			taskPluginRoute.GET("/:key", controller.GetTaskPlugin)
			taskPluginRoute.GET("/:key/icon", controller.GetTaskPluginIcon)
			taskPluginRoute.GET("/:key/versions", controller.GetTaskPluginVersions)
			taskPluginRoute.POST("/:key/activate", controller.ActivateTaskPlugin)
			taskPluginRoute.POST("/:key/status", controller.SetTaskPluginStatus)
			taskPluginRoute.POST("/:key/dryrun", controller.DryRunTaskPlugin)
			taskPluginRoute.DELETE("/:key/versions/:version", controller.DeleteTaskPluginVersion)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/task_plugin_options", authz.TaskPluginBind, controller.GetTaskPluginOptions)
		// Channel editors read the instances to bind them; changing them is
		// plugin management, as installing a plugin is.
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/request_plugin/instances", authz.TaskPluginBind, controller.GetRequestPluginInstances)
		requestPluginRoute := apiRouter.Group("/request_plugin")
		apiRouter.GET("/request_plugin/review_tokens", middleware.DisableCache(), middleware.RootAuth(), controller.GetRequestPluginReviewTokens)
		requestPluginRoute.Use(middleware.RootAuth())
		{
			requestPluginRoute.PUT("/instances", controller.UpdateRequestPluginInstances)
			requestPluginRoute.POST("/dry_run", controller.DryRunRequestPlugins)
		}
		registerCPARoutes(apiRouter)
		accountOAuthRoute := apiRouter.Group("/account/oauth", controller.AccountOAuthRequestBoundary(), middleware.DisableCache(), middleware.RootAuth())
		accountOAuthRoute.POST("/start", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-oauth"), controller.StartAccountOAuth)
		accountOAuthRoute.POST("/poll", controller.PollAccountOAuth)
		accountOAuthRoute.POST("/complete", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-oauth"), controller.CompleteAccountOAuth)
		registerChannelRoutes(apiRouter)
		registerManagedProxyRoutes(apiRouter)
		registerOpsMonitorRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		tokenRoute.Use(middleware.TokenOperationAudit())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/auto-groups", controller.GetTokenAutoGroups)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/:id/key/rotate", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.RotateTokenKey)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		invitationRoute := apiRouter.Group("/invitation")
		invitationRoute.Use(middleware.AdminAuth(), middleware.DisableCache())
		{
			read := authz.Permission{Resource: "invitation", Action: authz.ActionRead}
			write := authz.Permission{Resource: "invitation", Action: authz.ActionWrite}
			handlePermissionRoute(invitationRoute, http.MethodGet, "/", read, controller.ListInvitations)
			handlePermissionRoute(invitationRoute, http.MethodGet, "/export", read, controller.ExportInvitations)
			handlePermissionRoute(invitationRoute, http.MethodGet, "/batches", read, controller.ListCodeBatches(model.CodeOperationInvitation))
			handlePermissionRoute(invitationRoute, http.MethodPost, "/", write, middleware.CriticalRateLimit(), controller.AddInvitations)
			handlePermissionRoute(invitationRoute, http.MethodPut, "/", write, controller.UpdateInvitation)
			handlePermissionRoute(invitationRoute, http.MethodPost, "/batch", write, controller.DeleteInvitationBatch)
			handlePermissionRoute(invitationRoute, http.MethodDelete, "/invalid", write, controller.DeleteInvalidInvitations)
			handlePermissionRoute(invitationRoute, http.MethodDelete, "/:id", write, controller.DeleteInvitation)
		}
		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/export", middleware.DisableCache(), controller.ExportRedemptions)
			redemptionRoute.GET("/batches", middleware.DisableCache(), controller.ListCodeBatches(model.CodeOperationRedemption))
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.POST("/batch", controller.DeleteRedemptionBatch)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.DisableCache(), middleware.AdminAuth()), http.MethodGet, "/audit", authz.AuditRead, controller.GetAuditLogs)
		apiRouter.GET("/audit/self", middleware.DisableCache(), middleware.UserAuth(), controller.GetAuditLogs)
		registerSecurityAuditRoutes(apiRouter)
		// Security audit console. Reads reuse authz.AuditRead. Export, clear and
		// retention are root-only browser actions: they are declared as session
		// routes so a scoped PAT cannot reach them at all, and the handler then
		// validates the fresh root proof before consuming it. The list detail
		// stays keyed by the string event id, never a numeric id.
		securityAuditReadRoute := apiRouter.Group("/security-audit", middleware.DisableCache(), middleware.AdminAuth())
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/logs", authz.AuditRead, controller.ListSecurityAuditLogs)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/logs/:event_id", authz.AuditRead, controller.GetSecurityAuditLogDetail)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/settings", authz.AuditRead, controller.GetSecurityAuditSettingsState)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/chain", authz.AuditRead, controller.GetSecurityAuditChainStateHandler)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/summary", authz.AuditRead, controller.GetSecurityAuditSummaryState)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/export", authz.AuditRead, controller.ExportSecurityAuditLogs)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/clear", authz.AuditRead, controller.ClearSecurityAuditLogsHandler)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPut, "/settings/retention", authz.AuditRead, controller.UpdateSecurityAuditRetention)
		// C3/C4 risk control. Reads share the audit-read permission; every write
		// is a session-only root action with its own one-time step-up proof, so
		// a scoped PAT can never ban, unban or change the global block list.
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/risk-control", authz.AuditRead, controller.GetSecurityAuditRiskControl)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/prehash", authz.AuditRead, controller.ListSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/unban", authz.AuditRead, controller.UnbanSecurityAuditUser)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/prehash/admit", authz.AuditRead, controller.AdmitSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodDelete, "/prehash/:hash", authz.AuditRead, controller.DeleteSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/prehash/clear", authz.AuditRead, controller.ClearSecurityAuditPrehash)
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/errors", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetRequestErrorMonitorGroups)
		logRoute.GET("/errors/:fingerprint", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetRequestErrorMonitorSamples)
		logRoute.GET("/request/:ref", middleware.DisableCache(), middleware.AdminAuth(), controller.GetLogRequestContent)
		logRoute.GET("/request/:ref/raw", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetLogRequestRaw)
		logRoute.GET("/request-id/:request_id", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetLogRequestByID)
		logRoute.GET("/session/:session_id", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetLogRequestSession)
		logRoute.GET("/session/:session_id/turn/:turn", middleware.DisableCache(), middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetLogRequestSessionTurn)
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/export", middleware.AdminAuth(), controller.ExportAllLogs)
		logRoute.GET("/self/export", middleware.UserAuth(), controller.ExportUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		apiRouter.POST("/system/tasks/usage-statistics-verify", middleware.DisableCache(), middleware.RootAuth(), controller.CreateUsageStatisticsVerificationSystemTask)

		systemTaskRoute := apiRouter.Group("/system-task")
		systemTaskRoute.Use(middleware.RootAuth())
		{
			systemTaskRoute.POST("/log-cleanup", controller.CreateLogCleanupSystemTask)
			systemTaskRoute.GET("/list", controller.ListSystemTasks)
			systemTaskRoute.DELETE("/history", controller.DeleteSystemTaskHistory)
			systemTaskRoute.GET("/current", controller.GetCurrentSystemTask)
			systemTaskRoute.GET("/:task_id", controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info")
		systemInfoRoute.Use(middleware.RootAuth())
		{
			systemInfoRoute.GET("/instances", controller.ListSystemInstances)
			systemInfoRoute.GET("/secret-box/status", middleware.DisableCache(), controller.GetSecretBoxStatus)
			systemInfoRoute.GET("/cloudflare", middleware.DisableCache(), controller.GetInstanceDNS)
			systemInfoRoute.PUT("/cloudflare", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.UpdateInstanceDNS)
			systemInfoRoute.POST("/cloudflare/test", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.TestInstanceDNSConnection)
			systemInfoRoute.POST("/instances/:node_name/rotation", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.SetInstanceRotation)
			systemInfoRoute.GET("/sync", controller.GetNodeSync)
			systemInfoRoute.DELETE("/stale-instances", controller.DeleteStaleSystemInstances)
			systemInfoRoute.DELETE("/instances/:node_name", controller.DeleteStaleSystemInstance)
			systemInfoRoute.GET("/update/targets", middleware.DisableCache(), controller.NodeUpdateTargets)
			systemInfoRoute.GET("/update/status", middleware.DisableCache(), controller.NodeUpdateStatus)
			systemInfoRoute.POST("/update", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.TriggerNodeUpdate)
			// Disabling one listed instance revokes every edge-node token of that
			// instance immediately (the next node call reads the instance row).
			systemInfoRoute.POST("/instances/:node_name/edge-disable", middleware.DisableCache(), middleware.CriticalRateLimit(), controller.SetEdgeNodeInstanceDisabled)
		}

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/perf-metrics/summary", middleware.DisableCache(), middleware.AdminAuth(), controller.GetDashboardPerfMetricsSummary)
		dataRoute.GET("/", middleware.AdminAuth(), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/site-summary", middleware.UserAuth(), controller.GetSiteUsageSummary)
		dataRoute.GET("/flow", middleware.AdminAuth(), controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		{
			groupRoute.GET("/", controller.GetGroups)
			groupRoute.POST("/preview", controller.PreviewGroupVisibility)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("", middleware.AdminAuth(), controller.GetAllTask)
			taskRoute.GET("/:task_id/artifacts", middleware.UserAuth(), controller.GetDashboardTaskArtifacts)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.POST("/operations/preview", controller.PreviewVendorOperation)
			vendorRoute.POST("/operations", controller.ApplyVendorOperation)
			vendorRoute.GET("/", controller.GetAllVendors)
			vendorRoute.GET("/search", controller.SearchVendors)
			vendorRoute.GET("/:id", controller.GetVendorMeta)
			vendorRoute.POST("/", controller.CreateVendorMeta)
			vendorRoute.PUT("/", controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", controller.SyncUpstreamModels)
			modelsRoute.POST("/delete", controller.BatchDeleteModelMeta)
			modelsRoute.GET("/missing", controller.GetMissingModels)
			modelsRoute.GET("/", controller.GetAllModelsMeta)
			modelsRoute.GET("/search", controller.SearchModelsMeta)
			modelsRoute.GET("/:id", controller.GetModelMeta)
			modelsRoute.POST("/", controller.CreateModelMeta)
			modelsRoute.PUT("/", controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}
