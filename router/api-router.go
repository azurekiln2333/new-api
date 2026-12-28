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
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/status/test", authz.LogRead, controller.TestStatus)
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
		// The per-group fingerprint indicator is part of the public model plaza, so
		// it shares the pricing module policy and optional viewer resolution.
		apiRouter.GET("/model-fingerprints", middleware.HeaderNavModuleAuth("pricing"), controller.GetPublicModelFingerprints)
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
		apiRouter.GET("/reset_password", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard.
		// Login alternatives share one IP budget; client intent cannot select a
		// new scope by changing an OAuth provider, flow token or request body.
		apiRouter.POST("/oauth/state", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), middleware.TryUserAuth(), anonymousRequestBodyLimit, controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindStart)
		apiRouter.POST("/oauth/email/bind/resend", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindResend)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.DisableCache(), controller.EmailBind)
		// WeChat uses its existing authorization-code service.
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), anonymousRequestBodyLimit, middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.POST("/oauth/telegram/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.GET("/oauth/telegram/bind/:flow_token", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), controller.TelegramLegacyAuth)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO, Telegram) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), middleware.TryUserAuth(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.GET("/verify/methods", middleware.UserAuth(), middleware.DisableCache(), controller.GetVerificationMethods)
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.SecurityVerificationRateLimit(), middleware.DisableCache(), controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			userRoute.POST("/auth/refresh", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimitFor(middleware.CriticalScopeRefresh), middleware.DisableCache(), controller.RefreshAuth)
			userRoute.POST("/auth/logout", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimitFor(middleware.CriticalScopeLogout), middleware.DisableCache(), controller.AuthLogout)
			userRoute.POST("/register", middleware.CriticalRateLimitFor(middleware.CriticalScopeRegistration), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			// Read-only invitation probe for the sign-up hint. Its own IP bucket
			// keeps form validation from spending the registration allowance.
			userRoute.POST("/invitation/validate", middleware.InvitationValidationRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.ValidateInvitation)
			userRoute.GET("/login/encryption-key", middleware.DisableCache(), controller.GetPasswordEncryptionKey)
			userRoute.POST("/login", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/login/verify", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.VerifyLogin)
			userRoute.POST("/login/passkey/begin", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyBegin)
			userRoute.POST("/login/passkey/finish", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyFinish)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimitFor(middleware.CriticalScopeLogin), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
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
				selfRoute.POST("/passkey/verify/begin", middleware.SecurityVerificationRateLimit(), middleware.DisableCache(), controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", middleware.SecurityVerificationRateLimit(), middleware.DisableCache(), controller.PasskeyVerifyFinish)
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
				handlePermissionRoute(adminRoute, http.MethodGet, "/", authz.UserAdminRead, controller.GetAllUsers)
				handlePermissionRoute(adminRoute, http.MethodGet, "/roles", authz.UserAdminRead, controller.GetUserRoles)
				handlePermissionRoute(adminRoute, http.MethodGet, "/topup", authz.UserAdminRead, controller.GetAllTopUps)
				handlePermissionRoute(adminRoute, http.MethodPost, "/topup/complete", authz.UserAdminQuota, controller.AdminCompleteTopUp)
				handlePermissionRoute(adminRoute, http.MethodGet, "/search", authz.UserAdminRead, controller.SearchUsers)
				handlePermissionRoute(adminRoute, http.MethodGet, "/:id/oauth/bindings", authz.UserAdminRead, controller.GetUserOAuthBindingsByAdmin)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id/oauth/bindings/:provider_id", authz.UserAdminSensitiveWrite, controller.UnbindCustomOAuthByAdmin)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id/bindings/:binding_type", authz.UserAdminSensitiveWrite, controller.AdminClearUserBinding)
				handlePermissionRoute(adminRoute, http.MethodGet, "/:id", authz.UserAdminRead, controller.GetUser)
				handlePermissionRoute(adminRoute, http.MethodPost, "/", authz.UserAdminOperate, controller.CreateUser)
				handlePermissionAlternativesRoute(adminRoute, http.MethodPost, "/manage", []authz.Permission{authz.UserAdminOperate, authz.UserAdminQuota, authz.UserAdminSensitiveWrite, authz.AdminRoleWrite}, controller.ManageUser)
				handlePermissionRoute(adminRoute, http.MethodPut, "/", authz.UserAdminOperate, controller.UpdateUser)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id", authz.UserAdminSensitiveWrite, controller.DeleteUser)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id/reset_passkey", authz.UserAdminSensitiveWrite, controller.AdminResetPasskey)
				handlePermissionRoute(adminRoute, http.MethodGet, "/:id/rate_limit", authz.UserAdminRead, controller.GetUserRateLimit)
				handlePermissionRoute(adminRoute, http.MethodPut, "/:id/rate_limit", authz.UserAdminOperate, controller.UpdateUserRateLimit)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id/rate_limit", authz.UserAdminOperate, controller.DeleteUserRateLimit)
				handlePermissionRoute(adminRoute, http.MethodPost, "/rate_limit/clear_group", authz.UserAdminOperate, controller.ClearGroupUserRateLimits)
				handlePermissionRoute(adminRoute, http.MethodGet, "/2fa/stats", authz.UserAdminRead, controller.Admin2FAStats)
				handlePermissionRoute(adminRoute, http.MethodDelete, "/:id/2fa", authz.UserAdminSensitiveWrite, controller.AdminDisable2FA)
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
			handlePermissionRoute(subscriptionAdminRoute, http.MethodGet, "/plans", authz.SubscriptionRead, controller.AdminListSubscriptionPlans)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodGet, "/active-users", authz.SubscriptionRead, controller.AdminListEffectiveUserSubscriptions)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/plans", authz.SubscriptionWrite, controller.AdminCreateSubscriptionPlan)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPut, "/plans/:id", authz.SubscriptionWrite, controller.AdminUpdateSubscriptionPlan)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPatch, "/plans/:id", authz.SubscriptionWrite, controller.AdminUpdateSubscriptionPlanStatus)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/bind", authz.SubscriptionWrite, controller.AdminBindSubscription)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/plans/:id/subscriptions/reset", authz.SubscriptionWrite, controller.AdminResetPlanSubscriptions)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodGet, "/users/:id/subscriptions", authz.SubscriptionRead, controller.AdminListUserSubscriptions)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/users/:id/subscriptions", authz.SubscriptionWrite, controller.AdminCreateUserSubscription)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/users/:id/subscriptions/reset", authz.SubscriptionWrite, controller.AdminResetUserSubscriptionsByPlan)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodPost, "/user_subscriptions/:id/invalidate", authz.SubscriptionWrite, controller.AdminInvalidateUserSubscription)
			handlePermissionRoute(subscriptionAdminRoute, http.MethodDelete, "/user_subscriptions/:id", authz.SubscriptionWrite, controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option", middleware.AdminAuth())
		{
			handlePermissionRoute(optionRoute, http.MethodGet, "/", authz.SystemSettingRead, controller.GetOptions)
			handlePermissionRoute(optionRoute, http.MethodGet, "/log_storage", authz.SystemSettingRead, middleware.DisableCache(), controller.GetLogStorageSummary)
			handlePermissionRoute(optionRoute, http.MethodGet, "/request_policy", authz.SystemSettingRead, controller.GetRequestPolicy)
			handlePermissionRoute(optionRoute, http.MethodPatch, "/request_policy", authz.SystemSettingWrite, controller.UpdateRequestPolicy)
			handlePermissionAlternativesRoute(optionRoute, http.MethodPut, "/", []authz.Permission{authz.SystemSettingWrite, authz.ContentWrite}, controller.UpdateOption)
			handlePermissionRoute(optionRoute, http.MethodPut, "/batch", authz.SystemSettingWrite, controller.UpdateOptionsBatch)
			handlePermissionRoute(optionRoute, http.MethodPut, "/passkey/domains", authz.SystemSettingWrite, controller.UpdatePasskeyDomains)
			handlePermissionRoute(optionRoute, http.MethodGet, "/model_pricing", authz.PricingRead, controller.GetModelPricingConfig)
			handlePermissionRoute(optionRoute, http.MethodGet, "/model_pricing/issues", authz.PricingRead, controller.GetModelPricingIssues)
			handlePermissionRoute(optionRoute, http.MethodPatch, "/model_pricing", authz.PricingWrite, controller.UpdateModelPricingConfig)
			handlePermissionRoute(optionRoute, http.MethodPost, "/model_pricing/convert", authz.PricingRead, controller.PreviewModelPricingConversion)
			handlePermissionRoute(optionRoute, http.MethodPost, "/model_pricing/preview", authz.PricingRead, controller.PreviewModelPricing)
			handlePermissionRoute(optionRoute, http.MethodPost, "/payment_compliance", authz.SystemSettingWrite, controller.ConfirmPaymentCompliance)
			handlePermissionRoute(optionRoute, http.MethodPost, "/worker/test", authz.SystemSettingWrite, middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TestWorkerConnection)
			handlePermissionRoute(optionRoute, http.MethodGet, "/channel_affinity_cache", authz.SystemSettingRead, controller.GetChannelAffinityCacheStats)
			handlePermissionRoute(optionRoute, http.MethodDelete, "/channel_affinity_cache", authz.SystemSettingWrite, controller.ClearChannelAffinityCache)
			handlePermissionRoute(optionRoute, http.MethodPost, "/rest_model_ratio", authz.PricingWrite, controller.ResetModelRatio)
			handlePermissionRoute(optionRoute, http.MethodGet, "/waffo-pancake/catalog", authz.SystemSettingRead, controller.ListWaffoPancakeCatalog)
			handlePermissionRoute(optionRoute, http.MethodPost, "/waffo-pancake/pair", authz.SystemSettingWrite, controller.CreateWaffoPancakePair)
			handlePermissionRoute(optionRoute, http.MethodPost, "/waffo-pancake/save", authz.SystemSettingWrite, controller.SaveWaffoPancake)
			handlePermissionRoute(optionRoute, http.MethodPost, "/waffo-pancake/subscription-product", authz.SystemSettingWrite, controller.CreateWaffoPancakeSubscriptionProduct)
			handlePermissionRoute(optionRoute, http.MethodGet, "/waffo-pancake/subscription-product-options", authz.SystemSettingRead, controller.ListWaffoPancakeSubscriptionProductOptions)
			// Scheduled channel fingerprints are root-only and off by default.
			handlePermissionRoute(optionRoute, http.MethodGet, "/channel_fingerprints", authz.SystemSettingRead, middleware.DisableCache(), controller.GetChannelFingerprintSettings)
			handlePermissionRoute(optionRoute, http.MethodPut, "/channel_fingerprints", authz.SystemSettingWrite, controller.UpdateChannelFingerprintSettings)
			// The reference fingerprint bank is an administrator setting: reading
			// needs view permission, adopting or resetting needs write permission.
			handlePermissionRoute(optionRoute, http.MethodGet, "/fingerprint_bank", authz.SystemSettingRead, middleware.DisableCache(), controller.GetFingerprintBankStatus)
			handlePermissionRoute(optionRoute, http.MethodGet, "/fingerprint_bank/stored", authz.SystemSettingRead, middleware.DisableCache(), controller.GetFingerprintBankStored)
			handlePermissionRoute(optionRoute, http.MethodPost, "/fingerprint_bank/check", authz.SystemSettingRead, middleware.DisableCache(), controller.CheckFingerprintBankUpdate)
			handlePermissionRoute(optionRoute, http.MethodPost, "/fingerprint_bank/update", authz.SystemSettingWrite, middleware.DisableCache(), controller.UpdateFingerprintBank)
			handlePermissionRoute(optionRoute, http.MethodGet, "/fingerprint_bank/update", authz.SystemSettingRead, middleware.DisableCache(), controller.GetFingerprintBankUpdateTask)
			handlePermissionRoute(optionRoute, http.MethodPost, "/fingerprint_bank/reset", authz.SystemSettingWrite, middleware.DisableCache(), controller.ResetFingerprintBank)
		}

		apiRouter.POST("/account/cnb/register", middleware.DisableCache(), controller.RegisterCNBOrganization)
		accountRoute := apiRouter.Group("/account", middleware.DisableCache(), middleware.RootAuth())
		{
			handlePermissionRoute(accountRoute, http.MethodGet, "/", authz.UpstreamAccountRead, controller.ListAccounts)
			handlePermissionRoute(accountRoute, http.MethodGet, "/credentials", authz.UpstreamAccountRead, controller.ListAccountCredentials)
			handlePermissionRoute(accountRoute, http.MethodGet, "/groups", authz.UpstreamAccountRead, controller.ListAccountGroups)
			handlePermissionRoute(accountRoute, http.MethodGet, "/cnb/orgs", authz.UpstreamAccountRead, controller.ListCNBOrganizations)
			handlePermissionRoute(accountRoute, http.MethodGet, "/export", authz.UpstreamAccountRead, middleware.CriticalRateLimit(), controller.ExportAccounts)
			handlePermissionRoute(accountRoute, http.MethodGet, "/:id", authz.UpstreamAccountRead, controller.GetAccount)
			accountWriteRoute := accountRoute.Group("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("upstream-accounts"))
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/cnb/orgs/:id/rotate", authz.UpstreamAccountSensitiveWrite, controller.RotateCNBRegistrationToken)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/cnb/orgs/:id/probe", authz.UpstreamAccountOperate, controller.ProbeCNBOrganization)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/cnb/orgs/:id/quota/refresh", authz.UpstreamAccountOperate, controller.RefreshCNBOrganizationQuota)
			handlePermissionRoute(accountWriteRoute, http.MethodPatch, "/cnb/orgs/:id/enabled", authz.UpstreamAccountWrite, controller.UpdateCNBOrganization)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/", authz.UpstreamAccountWrite, controller.CreateAccount)
			handlePermissionRoute(accountWriteRoute, http.MethodPatch, "/credentials/metadata", authz.UpstreamAccountWrite, controller.PatchAccountCredentialsMetadata)
			handlePermissionRoute(accountWriteRoute, http.MethodPut, "/:id", authz.UpstreamAccountWrite, controller.UpdateAccount)
			handlePermissionRoute(accountWriteRoute, http.MethodDelete, "/:id", authz.UpstreamAccountDelete, controller.DeleteAccount)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/import", authz.UpstreamAccountSensitiveWrite, controller.ImportAccounts)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/import/credentials", authz.UpstreamAccountSensitiveWrite, controller.ImportAccountCredentials)
			handlePermissionRoute(accountWriteRoute, http.MethodGet, "/export/credentials", authz.UpstreamAccountSecretView, controller.ExportAccountCredentials)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/batch/delete", authz.UpstreamAccountDelete, controller.BatchDeleteAccounts)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/batch/clear-error", authz.UpstreamAccountOperate, controller.BatchClearAccountErrors)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/batch/update-credentials", authz.UpstreamAccountSensitiveWrite, controller.BatchUpdateAccountCredentials)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/batch/refresh-usage", authz.UpstreamAccountOperate, controller.BatchRefreshAccountUsage)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/batch/update", authz.UpstreamAccountWrite, controller.BatchUpdateAccounts)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/:id/usage", authz.UpstreamAccountOperate, controller.RefreshAccountUsage)
			handlePermissionRoute(accountWriteRoute, http.MethodPost, "/:id/test", authz.UpstreamAccountOperate, controller.TestAccount)
		}
		// Custom OAuth provider management, performance and system tasks are
		// system settings: only the root baseline holds system_setting.*.
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider", middleware.RootAuth())
		{
			handlePermissionRoute(customOAuthRoute, http.MethodPost, "/discovery", authz.SystemSettingWrite, controller.FetchCustomOAuthDiscovery)
			handlePermissionRoute(customOAuthRoute, http.MethodGet, "/", authz.SystemSettingRead, controller.GetCustomOAuthProviders)
			handlePermissionRoute(customOAuthRoute, http.MethodGet, "/:id", authz.SystemSettingRead, controller.GetCustomOAuthProvider)
			handlePermissionRoute(customOAuthRoute, http.MethodPost, "/", authz.SystemSettingWrite, controller.CreateCustomOAuthProvider)
			handlePermissionRoute(customOAuthRoute, http.MethodPut, "/:id", authz.SystemSettingWrite, controller.UpdateCustomOAuthProvider)
			handlePermissionRoute(customOAuthRoute, http.MethodDelete, "/:id", authz.SystemSettingWrite, controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance", middleware.RootAuth())
		{
			handlePermissionRoute(performanceRoute, http.MethodGet, "/stats", authz.SystemSettingRead, controller.GetPerformanceStats)
			handlePermissionRoute(performanceRoute, http.MethodDelete, "/disk_cache", authz.SystemSettingWrite, controller.ClearDiskCache)
			handlePermissionRoute(performanceRoute, http.MethodPost, "/reset_stats", authz.SystemSettingWrite, controller.ResetPerformanceStats)
			handlePermissionRoute(performanceRoute, http.MethodPost, "/gc", authz.SystemSettingWrite, controller.ForceGC)
			handlePermissionRoute(performanceRoute, http.MethodGet, "/logs", authz.SystemSettingRead, controller.GetLogFiles)
			handlePermissionRoute(performanceRoute, http.MethodDelete, "/logs", authz.SystemSettingWrite, controller.CleanupLogFiles)
		}
		// CPU/allocation sampling for the long-context diagnosis. Off unless
		// ENABLE_PPROF_DIAGNOSTICS=true, root-only, one job at a time. NoStore runs
		// before authentication so even a rejection (401/403) is uncacheable;
		// profile data describes the process and must never be replayed from a
		// shared cache. It is a separate group so no other /performance route changes.
		profileRoute := apiRouter.Group("/performance/profile", middleware.DisableCache(), middleware.RootAuth())
		{
			handlePermissionRoute(profileRoute, http.MethodGet, "", authz.SystemSettingRead, controller.GetProfileDiagnostics)
			handlePermissionRoute(profileRoute, http.MethodPost, "", authz.SystemSettingWrite, controller.StartProfileDiagnostics)
			handlePermissionRoute(profileRoute, http.MethodPost, "/cancel", authz.SystemSettingWrite, controller.CancelProfileDiagnostics)
			handlePermissionRoute(profileRoute, http.MethodGet, "/:id/download", authz.SystemSettingRead, controller.DownloadProfileDiagnostics)
			handlePermissionRoute(profileRoute, http.MethodDelete, "/:id", authz.SystemSettingWrite, controller.DeleteProfileDiagnostics)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync", middleware.RootAuth())
		{
			handlePermissionRoute(ratioSyncRoute, http.MethodGet, "/channels", authz.SystemSettingRead, controller.GetSyncableChannels)
			handlePermissionRoute(ratioSyncRoute, http.MethodPost, "/fetch", authz.SystemSettingWrite, controller.FetchUpstreamRatios)
		}
		// Task plugin installation stays with the root baseline. Reading the
		// plugin options a channel editor binds is a task_plugin.bind action.
		taskPluginRoute := apiRouter.Group("/plugin/task", middleware.RootAuth())
		{
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "", authz.SystemSettingRead, controller.ListTaskPlugins)
			handlePermissionRoute(taskPluginRoute, http.MethodPost, "", authz.SystemSettingWrite, controller.UploadTaskPlugin)
			handlePermissionRoute(taskPluginRoute, http.MethodPut, "", authz.SystemSettingWrite, controller.UploadTaskPlugin)
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "/runtime/status", authz.SystemSettingRead, controller.GetTaskPluginRuntime)
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "/marketplace/sources", authz.SystemSettingRead, controller.GetTaskPluginMarketplaceSources)
			handlePermissionRoute(taskPluginRoute, http.MethodPut, "/marketplace/sources", authz.SystemSettingWrite, controller.UpdateTaskPluginMarketplaceSources)
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "/:key", authz.SystemSettingRead, controller.GetTaskPlugin)
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "/:key/icon", authz.SystemSettingRead, controller.GetTaskPluginIcon)
			handlePermissionRoute(taskPluginRoute, http.MethodGet, "/:key/versions", authz.SystemSettingRead, controller.GetTaskPluginVersions)
			handlePermissionRoute(taskPluginRoute, http.MethodPost, "/:key/activate", authz.SystemSettingWrite, controller.ActivateTaskPlugin)
			handlePermissionRoute(taskPluginRoute, http.MethodPost, "/:key/status", authz.SystemSettingWrite, controller.SetTaskPluginStatus)
			handlePermissionRoute(taskPluginRoute, http.MethodPost, "/:key/dryrun", authz.SystemSettingWrite, controller.DryRunTaskPlugin)
			handlePermissionRoute(taskPluginRoute, http.MethodDelete, "/:key/versions/:version", authz.SystemSettingWrite, controller.DeleteTaskPluginVersion)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/task_plugin_options", authz.TaskPluginBind, controller.GetTaskPluginOptions)
		// Channel editors read the instances to bind them; changing them is
		// plugin management (request_plugin.write, no step-up per R90).
		// Listing selectable review keys is root-only (the site model review uses
		// them); the token rule rejects every personal and legacy access token.
		apiRouter.GET("/request_plugin/review_tokens", middleware.DisableCache(), middleware.RootAuth(), controller.GetRequestPluginReviewTokens)
		requestPluginAdminRoute := apiRouter.Group("/request_plugin", middleware.AdminAuth())
		handlePermissionRoute(requestPluginAdminRoute, http.MethodGet, "/instances", authz.RequestPluginRead, controller.GetRequestPluginInstances)
		handlePermissionRoute(requestPluginAdminRoute, http.MethodPut, "/instances", authz.RequestPluginWrite, controller.UpdateRequestPluginInstances)
		handlePermissionRoute(requestPluginAdminRoute, http.MethodPost, "/dry_run", authz.RequestPluginWrite, controller.DryRunRequestPlugins)
		registerCPARoutes(apiRouter)
		// Account OAuth enrollment stays a live browser-session action; the
		// session-only access-token rule rejects every personal token.
		accountOAuthRoute := apiRouter.Group("/account/oauth", controller.AccountOAuthRequestBoundary(), middleware.DisableCache(), middleware.AdminAuth())
		for _, route := range []struct {
			path     string
			handlers []gin.HandlerFunc
		}{
			{"/start", []gin.HandlerFunc{middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-oauth"), controller.StartAccountOAuth}},
			{"/poll", []gin.HandlerFunc{controller.PollAccountOAuth}},
			{"/complete", []gin.HandlerFunc{middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-oauth"), controller.CompleteAccountOAuth}},
		} {
			handleSessionPermissionRoute(accountOAuthRoute, http.MethodPost, route.path, authz.UpstreamAccountOperate, route.handlers...)
		}
		registerChannelRoutes(apiRouter)
		registerManagedProxyRoutes(apiRouter)
		registerOpsMonitorRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		// Tokens belong to their owner and every signed-in user keeps managing
		// their own rows. Administrators additionally reach api_token.read
		// (list, L1/L3/L4) and api_token.write (delete, L1) as declared scopes.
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
		redemptionRoute := apiRouter.Group("/redemption", middleware.AdminAuth())
		{
			handlePermissionRoute(redemptionRoute, http.MethodGet, "/", authz.RedemptionRead, controller.GetAllRedemptions)
			handlePermissionRoute(redemptionRoute, http.MethodGet, "/export", authz.RedemptionRead, middleware.DisableCache(), controller.ExportRedemptions)
			handlePermissionRoute(redemptionRoute, http.MethodGet, "/batches", authz.RedemptionRead, middleware.DisableCache(), controller.ListCodeBatches(model.CodeOperationRedemption))
			handlePermissionRoute(redemptionRoute, http.MethodGet, "/search", authz.RedemptionRead, controller.SearchRedemptions)
			handlePermissionRoute(redemptionRoute, http.MethodGet, "/:id", authz.RedemptionRead, controller.GetRedemption)
			handlePermissionRoute(redemptionRoute, http.MethodPost, "/", authz.RedemptionWrite, controller.AddRedemption)
			handlePermissionRoute(redemptionRoute, http.MethodPost, "/batch", authz.RedemptionWrite, controller.DeleteRedemptionBatch)
			handlePermissionRoute(redemptionRoute, http.MethodPut, "/", authz.RedemptionWrite, controller.UpdateRedemption)
			handlePermissionRoute(redemptionRoute, http.MethodDelete, "/invalid", authz.RedemptionWrite, controller.DeleteInvalidRedemption)
			handlePermissionRoute(redemptionRoute, http.MethodDelete, "/:id", authz.RedemptionWrite, controller.DeleteRedemption)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.DisableCache(), middleware.AdminAuth()), http.MethodGet, "/audit", authz.AuditRead, controller.GetAuditLogs)
		apiRouter.GET("/audit/self", middleware.DisableCache(), middleware.UserAuth(), controller.GetAuditLogs)
		registerSecurityAuditRoutes(apiRouter)
		// Security audit console. Reads use authz.AuditRead. Export is a browser
		// session action that needs audit.export and the audit.export proof;
		// clear and retention changes need audit.clear (root baseline) and proof.
		// The list detail stays keyed by the string event id, never a numeric id.
		securityAuditReadRoute := apiRouter.Group("/security-audit", middleware.DisableCache(), middleware.AdminAuth())
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/logs", authz.AuditRead, controller.ListSecurityAuditLogs)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/logs/:event_id", authz.AuditRead, controller.GetSecurityAuditLogDetail)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/settings", authz.AuditRead, controller.GetSecurityAuditSettingsState)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/chain", authz.AuditRead, controller.GetSecurityAuditChainStateHandler)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/summary", authz.AuditRead, controller.GetSecurityAuditSummaryState)
		// Export belongs to the audit.export grant only; L4 holds it without
		// audit.read (least privilege), so the route checks export itself.
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/export", authz.AuditExport, controller.ExportSecurityAuditLogs)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/clear", authz.AuditClear, controller.ClearSecurityAuditLogsHandler)
		// Sealing a segment only recovers a chain whose signing key changed, so
		// it shares the clear grant and binds its own one-use root proof.
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/chain/segment", authz.AuditClear, controller.StartSecurityAuditSegment)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPut, "/settings/retention", authz.AuditClear, controller.UpdateSecurityAuditRetention)
		// C3/C4 risk control. Reads share the audit-read permission; every write
		// is a session-only root action with its own one-time step-up proof, so
		// a scoped PAT can never ban, unban or change the global block list.
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/risk-control", authz.AuditRead, controller.GetSecurityAuditRiskControl)
		handlePermissionRoute(securityAuditReadRoute, http.MethodGet, "/prehash", authz.AuditRead, controller.ListSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/unban", authz.AuditRead, controller.UnbanSecurityAuditUser)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/prehash/admit", authz.AuditRead, controller.AdmitSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodDelete, "/prehash/:hash", authz.AuditRead, controller.DeleteSecurityAuditPrehash)
		handleSessionPermissionRoute(securityAuditReadRoute, http.MethodPost, "/prehash/clear", authz.AuditRead, controller.ClearSecurityAuditPrehash)
		// Ops backup and restore console. Root-only browser actions declared as
		// session routes so a scoped PAT cannot reach any of them; every mutation
		// validates a fresh root proof bound to the exact archive id or day value.
		// The archive body is never returned by a JSON route.
		opsBackupRoute := apiRouter.Group("/ops-backup", middleware.DisableCache(), middleware.RootAuth())
		handleSessionPermissionRoute(opsBackupRoute, http.MethodGet, "/", authz.AuditRead, controller.ListOpsBackups)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodPost, "/", authz.AuditRead, controller.CreateOpsBackup)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodGet, "/:id", authz.AuditRead, controller.GetOpsBackup)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodPost, "/:id/download", authz.AuditRead, controller.DownloadOpsBackup)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodPost, "/:id/restore", authz.AuditRead, controller.RestoreOpsBackup)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodDelete, "/:id", authz.AuditRead, controller.DeleteOpsBackup)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodPost, "/cleanup", authz.AuditRead, controller.CleanupOpsBackups)
		handleSessionPermissionRoute(opsBackupRoute, http.MethodPut, "/retention", authz.AuditRead, controller.UpdateOpsBackupRetention)
		logRoute := apiRouter.Group("/log")
		logAdminRoute := logRoute.Group("", middleware.AdminAuth())
		handlePermissionRoute(logAdminRoute.Group("", middleware.DisableCache()), http.MethodGet, "/errors", authz.LogRead, controller.GetRequestErrorMonitorGroups)
		handlePermissionRoute(logAdminRoute.Group("", middleware.DisableCache()), http.MethodGet, "/errors/:fingerprint", authz.LogRead, controller.GetRequestErrorMonitorSamples)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/request/:ref", authz.LogRead, controller.GetLogRequestContent)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/request/:ref/raw", authz.LogRead, controller.GetLogRequestRaw)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/request-id/:request_id", authz.LogRead, controller.GetLogRequestByID)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/session/:session_id", authz.LogRead, controller.GetLogRequestSession)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/session/:session_id/turn/:turn", authz.LogRead, controller.GetLogRequestSessionTurn)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/", authz.LogRead, controller.GetAllLogs)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/stat", authz.LogRead, controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/channel_affinity_usage_cache", authz.LogRead, controller.GetChannelAffinityUsageCacheStats)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/search", authz.LogRead, controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		handlePermissionRoute(logAdminRoute, http.MethodGet, "/export", authz.LogRead, controller.ExportAllLogs)
		logRoute.GET("/self/export", middleware.UserAuth(), controller.ExportUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		apiRouter.POST("/system/tasks/usage-statistics-verify", middleware.DisableCache(), middleware.RootAuth(), middleware.RequirePermission(authz.SystemSettingWrite), controller.CreateUsageStatisticsVerificationSystemTask)

		systemTaskRoute := apiRouter.Group("/system-task", middleware.RootAuth())
		{
			handlePermissionRoute(systemTaskRoute, http.MethodPost, "/log-cleanup", authz.SystemSettingWrite, controller.CreateLogCleanupSystemTask)
			handlePermissionRoute(systemTaskRoute, http.MethodPost, "/usage-event-archive", authz.SystemSettingWrite, controller.CreateUsageEventArchiveSystemTask)
			handlePermissionRoute(systemTaskRoute, http.MethodPost, "/legacy-acknowledgement-cleanup", authz.SystemSettingWrite, controller.CreateLegacyAckCleanupSystemTask)
			handlePermissionRoute(systemTaskRoute, http.MethodGet, "/usage-event-retention", authz.SystemSettingRead, controller.GetUsageEventRetentionStats)
			handlePermissionRoute(systemTaskRoute, http.MethodGet, "/list", authz.SystemSettingRead, controller.ListSystemTasks)
			handlePermissionRoute(systemTaskRoute, http.MethodDelete, "/history", authz.SystemSettingWrite, controller.DeleteSystemTaskHistory)
			handlePermissionRoute(systemTaskRoute, http.MethodGet, "/current", authz.SystemSettingRead, controller.GetCurrentSystemTask)
			handlePermissionRoute(systemTaskRoute, http.MethodGet, "/:task_id", authz.SystemSettingRead, controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info", middleware.AdminAuth())
		{
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/instances", authz.InstanceRead, controller.ListSystemInstances)
			// The secret-box status exposes only node names, and the UI refresh loop
			// polls it alongside the instance list, so it follows the instance read
			// permission instead of a browser-session-only rule.
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/secret-box/status", authz.InstanceRead, middleware.DisableCache(), controller.GetSecretBoxStatus)
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/cloudflare", authz.InstanceRead, middleware.DisableCache(), controller.GetInstanceDNS)
			handlePermissionRoute(systemInfoRoute, http.MethodPut, "/cloudflare", authz.InstanceWrite, middleware.DisableCache(), middleware.CriticalRateLimit(), controller.UpdateInstanceDNS)
			handlePermissionRoute(systemInfoRoute, http.MethodPost, "/cloudflare/test", authz.InstanceWrite, middleware.DisableCache(), middleware.CriticalRateLimit(), controller.TestInstanceDNSConnection)
			handlePermissionRoute(systemInfoRoute, http.MethodPost, "/instances/:node_name/rotation", authz.InstanceWrite, middleware.DisableCache(), middleware.CriticalRateLimit(), controller.SetInstanceRotation)
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/sync", authz.InstanceRead, controller.GetNodeSync)
			handlePermissionRoute(systemInfoRoute, http.MethodDelete, "/stale-instances", authz.InstanceWrite, controller.DeleteStaleSystemInstances)
			handlePermissionRoute(systemInfoRoute, http.MethodDelete, "/instances/:node_name", authz.InstanceWrite, controller.DeleteStaleSystemInstance)
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/update/targets", authz.InstanceRead, middleware.DisableCache(), controller.NodeUpdateTargets)
			handlePermissionRoute(systemInfoRoute, http.MethodGet, "/update/status", authz.InstanceRead, middleware.DisableCache(), controller.NodeUpdateStatus)
			handleSessionPermissionRoute(systemInfoRoute, http.MethodPost, "/update", authz.InstanceWrite, middleware.DisableCache(), middleware.CriticalRateLimit(), controller.TriggerNodeUpdate)
			// Disabling one listed instance revokes every edge-node token of that
			// instance immediately (the next node call reads the instance row). It is
			// a root-only write, so no access token (legacy or personal) may call it.
			handleSessionPermissionRoute(systemInfoRoute, http.MethodPost, "/instances/:node_name/edge-disable", authz.InstanceWrite, middleware.DisableCache(), middleware.CriticalRateLimit(), controller.SetEdgeNodeInstanceDisabled)
		}

		// Cache-disabling runs before authentication so a rejected request still
		// carries the no-store headers that keep dashboard payloads out of caches.
		// Only the aggregate routes need AdminAuth; the /self routes serve an
		// ordinary user's own dashboard.
		dataRoute := apiRouter.Group("/data", middleware.DisableCache())
		dataAdminRoute := dataRoute.Group("", middleware.AdminAuth())
		handlePermissionRoute(dataAdminRoute, http.MethodGet, "/perf-metrics/summary", authz.LogRead, middleware.DisableCache(), controller.GetDashboardPerfMetricsSummary)
		handlePermissionRoute(dataAdminRoute, http.MethodGet, "/", authz.LogRead, controller.GetAllQuotaDates)
		handlePermissionRoute(dataAdminRoute, http.MethodGet, "/users", authz.LogRead, controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/site-summary", middleware.UserAuth(), controller.GetSiteUsageSummary)
		handlePermissionRoute(dataAdminRoute, http.MethodGet, "/flow", authz.LogRead, controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group", middleware.AdminAuth())
		{
			handlePermissionRoute(groupRoute, http.MethodGet, "/", authz.PricingRead, controller.GetGroups)
			handlePermissionRoute(groupRoute, http.MethodPost, "/preview", authz.PricingRead, controller.PreviewGroupVisibility)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group", middleware.AdminAuth())
		{
			handlePermissionRoute(prefillGroupRoute, http.MethodGet, "/", authz.SystemSettingRead, controller.GetPrefillGroups)
			handlePermissionRoute(prefillGroupRoute, http.MethodPost, "/", authz.SystemSettingWrite, controller.CreatePrefillGroup)
			handlePermissionRoute(prefillGroupRoute, http.MethodPut, "/", authz.SystemSettingWrite, controller.UpdatePrefillGroup)
			handlePermissionRoute(prefillGroupRoute, http.MethodDelete, "/:id", authz.SystemSettingWrite, controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("", middleware.AdminAuth(), middleware.RequirePermission(authz.LogRead), controller.GetAllTask)
			taskRoute.GET("/:task_id/artifacts", middleware.UserAuth(), controller.GetDashboardTaskArtifacts)
		}

		vendorRoute := apiRouter.Group("/vendors", middleware.AdminAuth())
		{
			handlePermissionRoute(vendorRoute, http.MethodPost, "/operations/preview", authz.ModelRead, controller.PreviewVendorOperation)
			handlePermissionRoute(vendorRoute, http.MethodPost, "/operations", authz.ModelWrite, controller.ApplyVendorOperation)
			handlePermissionRoute(vendorRoute, http.MethodGet, "/", authz.ModelRead, controller.GetAllVendors)
			handlePermissionRoute(vendorRoute, http.MethodGet, "/search", authz.ModelRead, controller.SearchVendors)
			handlePermissionRoute(vendorRoute, http.MethodGet, "/:id", authz.ModelRead, controller.GetVendorMeta)
			handlePermissionRoute(vendorRoute, http.MethodPost, "/", authz.ModelWrite, controller.CreateVendorMeta)
			handlePermissionRoute(vendorRoute, http.MethodPut, "/", authz.ModelWrite, controller.UpdateVendorMeta)
			handlePermissionRoute(vendorRoute, http.MethodDelete, "/:id", authz.ModelWrite, controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models", middleware.AdminAuth())
		{
			handlePermissionRoute(modelsRoute, http.MethodGet, "/sync_upstream/preview", authz.ModelRead, controller.SyncUpstreamPreview)
			handlePermissionRoute(modelsRoute, http.MethodPost, "/sync_upstream", authz.ModelWrite, controller.SyncUpstreamModels)
			handlePermissionRoute(modelsRoute, http.MethodPost, "/delete", authz.ModelWrite, controller.BatchDeleteModelMeta)
			handlePermissionRoute(modelsRoute, http.MethodGet, "/missing", authz.ModelRead, controller.GetMissingModels)
			handlePermissionRoute(modelsRoute, http.MethodGet, "/", authz.ModelRead, controller.GetAllModelsMeta)
			handlePermissionRoute(modelsRoute, http.MethodGet, "/search", authz.ModelRead, controller.SearchModelsMeta)
			handlePermissionRoute(modelsRoute, http.MethodGet, "/:id", authz.ModelRead, controller.GetModelMeta)
			handlePermissionRoute(modelsRoute, http.MethodPost, "/", authz.ModelWrite, controller.CreateModelMeta)
			handlePermissionRoute(modelsRoute, http.MethodPut, "/", authz.ModelWrite, controller.UpdateModelMeta)
			handlePermissionRoute(modelsRoute, http.MethodDelete, "/:id", authz.ModelWrite, controller.DeleteModelMeta)
		}

		// Deployments (model deployment management). The upstream enterprise
		// account and its credentials belong to system settings; only the root
		// baseline holds system_setting.*.
		deploymentsRoute := apiRouter.Group("/deployments", middleware.AdminAuth())
		{
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/settings", authz.SystemSettingRead, controller.GetModelDeploymentSettings)
			handlePermissionRoute(deploymentsRoute, http.MethodPost, "/settings/test-connection", authz.SystemSettingWrite, controller.TestIoNetConnection)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/", authz.SystemSettingRead, controller.GetAllDeployments)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/search", authz.SystemSettingRead, controller.SearchDeployments)
			handlePermissionRoute(deploymentsRoute, http.MethodPost, "/test-connection", authz.SystemSettingWrite, controller.TestIoNetConnection)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/hardware-types", authz.SystemSettingRead, controller.GetHardwareTypes)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/locations", authz.SystemSettingRead, controller.GetLocations)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/available-replicas", authz.SystemSettingRead, controller.GetAvailableReplicas)
			handlePermissionRoute(deploymentsRoute, http.MethodPost, "/price-estimation", authz.SystemSettingRead, controller.GetPriceEstimation)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/check-name", authz.SystemSettingRead, controller.CheckClusterNameAvailability)
			handlePermissionRoute(deploymentsRoute, http.MethodPost, "/", authz.SystemSettingWrite, controller.CreateDeployment)

			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/:id", authz.SystemSettingRead, controller.GetDeployment)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/:id/logs", authz.SystemSettingRead, controller.GetDeploymentLogs)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/:id/containers", authz.SystemSettingRead, controller.ListDeploymentContainers)
			handlePermissionRoute(deploymentsRoute, http.MethodGet, "/:id/containers/:container_id", authz.SystemSettingRead, controller.GetContainerDetails)
			handlePermissionRoute(deploymentsRoute, http.MethodPut, "/:id", authz.SystemSettingWrite, controller.UpdateDeployment)
			handlePermissionRoute(deploymentsRoute, http.MethodPut, "/:id/name", authz.SystemSettingWrite, controller.UpdateDeploymentName)
			handlePermissionRoute(deploymentsRoute, http.MethodPost, "/:id/extend", authz.SystemSettingWrite, controller.ExtendDeployment)
			handlePermissionRoute(deploymentsRoute, http.MethodDelete, "/:id", authz.SystemSettingWrite, controller.DeleteDeployment)
		}
	}
}
