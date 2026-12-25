package router

import (
	"net/http"
	"path"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

type permissionRoute struct {
	method     string
	path       string
	permission authz.Permission
	handler    gin.HandlerFunc
}

// handlePermissionRoute registers a Casbin-guarded route and declares the same
// permission as the access token scope that route requires.
func handlePermissionRoute(group *gin.RouterGroup, method, relativePath string, permission authz.Permission, handlers ...gin.HandlerFunc) {
	middleware.DeclareAccessTokenPermissionRoute(method, joinPaths(group.BasePath(), relativePath), permission)
	group.Handle(method, relativePath, append([]gin.HandlerFunc{middleware.RequirePermission(permission)}, handlers...)...)
}

// handleSessionPermissionRoute registers a Casbin-guarded route that only a
// browser session may call. The Casbin permission still applies, but no access
// token is accepted, so a sensitive root action cannot be triggered from a
// personal access token even when the caller holds the resource permission.
func handleSessionPermissionRoute(group *gin.RouterGroup, method, relativePath string, permission authz.Permission, handlers ...gin.HandlerFunc) {
	middleware.DeclareAccessTokenSessionRoute(method, joinPaths(group.BasePath(), relativePath))
	group.Handle(method, relativePath, append([]gin.HandlerFunc{middleware.RequirePermission(permission)}, handlers...)...)
}

// handlePermissionAlternativesRoute registers a route that admits a caller
// holding any one of the listed permissions. The handler decides which
// permission the request actually needs; the access-token rule requires the
// token to carry every listed scope so a narrow token cannot widen its grant.
func handlePermissionAlternativesRoute(group *gin.RouterGroup, method, relativePath string, permissions []authz.Permission, handlers ...gin.HandlerFunc) {
	middleware.DeclareAccessTokenPermissionAlternatives(method, joinPaths(group.BasePath(), relativePath), permissions...)
	group.Handle(method, relativePath, append([]gin.HandlerFunc{middleware.RequireAnyPermission(permissions...)}, handlers...)...)
}

// joinPaths matches gin's route path joining, which keeps a trailing slash
// from the relative path, so declared keys equal c.FullPath().
func joinPaths(absolutePath, relativePath string) string {
	if relativePath == "" {
		return absolutePath
	}
	finalPath := path.Join(absolutePath, relativePath)
	if relativePath[len(relativePath)-1] == '/' && finalPath[len(finalPath)-1] != '/' {
		return finalPath + "/"
	}
	return finalPath
}

func registerChannelRoutes(apiRouter *gin.RouterGroup) {
	channelRoute := apiRouter.Group("/channel")
	channelRoute.Use(middleware.AdminAuth())

	middleware.DeclareAccessTokenSessionRoute(http.MethodPost, joinPaths(channelRoute.BasePath(), "/:id/key"))
	channelRoute.POST("/:id/key",
		middleware.RootAuth(),
		middleware.RequirePermission(authz.ChannelSecretView),
		middleware.CriticalRateLimit(),
		middleware.DisableCache(),
		middleware.SecureVerificationRequired(),
		controller.GetChannelKey,
	)

	for _, route := range channelPermissionRoutes {
		handlePermissionRoute(channelRoute, route.method, route.path, route.permission, route.handler)
	}
}

var channelPermissionRoutes = []permissionRoute{
	{method: http.MethodGet, path: "/priority/order", permission: authz.ChannelRead, handler: controller.GetChannelPriorityOrder},
	{method: http.MethodPost, path: "/priority/reorder", permission: authz.ChannelWrite, handler: controller.ReorderChannelPriority},
	{method: http.MethodGet, path: "/model_priority/models", permission: authz.ChannelRead, handler: controller.GetModelChannelPriorityModels},
	{method: http.MethodGet, path: "/model_priority/order", permission: authz.ChannelRead, handler: controller.GetModelChannelPriorityOrder},
	{method: http.MethodPost, path: "/model_priority/reorder", permission: authz.ChannelWrite, handler: controller.ReorderModelChannelPriority},
	{method: http.MethodPost, path: "/model_priority/reset", permission: authz.ChannelWrite, handler: controller.ResetModelChannelPriority},
	{method: http.MethodGet, path: "/model_key_route/order", permission: authz.ChannelRead, handler: controller.GetModelKeyRouteOrder},
	{method: http.MethodPost, path: "/model_key_route/order", permission: authz.ChannelWrite, handler: controller.SaveModelKeyRouteOrder},
	{method: http.MethodPost, path: "/model_key_route/settings", permission: authz.ChannelWrite, handler: controller.SaveModelKeyRouteSettings},
	{method: http.MethodPost, path: "/model_key_route/settings/batch", permission: authz.ChannelWrite, handler: controller.SaveModelKeyRouteSettingsBatch},
	{method: http.MethodPost, path: "/model_key_route/reset", permission: authz.ChannelWrite, handler: controller.ResetModelKeyRouteOrder},
	{method: http.MethodPost, path: "/model_key_route/apply_global", permission: authz.ChannelWrite, handler: controller.ApplyGlobalModelKeyRoute},
	{method: http.MethodGet, path: "/", permission: authz.ChannelRead, handler: controller.GetAllChannels},
	{method: http.MethodGet, path: "/search", permission: authz.ChannelRead, handler: controller.SearchChannels},
	{method: http.MethodGet, path: "/models", permission: authz.ChannelRead, handler: controller.ChannelListModels},
	{method: http.MethodGet, path: "/default_base_urls", permission: authz.ChannelRead, handler: controller.GetChannelDefaultBaseURLs},
	// A selector reads only id/name/models through one bounded projection, so it
	// does not page the full channel listing to fill a dropdown.
	{method: http.MethodGet, path: "/options", permission: authz.ChannelRead, handler: controller.GetChannelOptions},
	{method: http.MethodGet, path: "/models_enabled", permission: authz.ChannelRead, handler: controller.EnabledListModels},
	{method: http.MethodGet, path: "/ops", permission: authz.ChannelRead, handler: controller.GetChannelOps},
	{method: http.MethodGet, path: "/usage", permission: authz.ChannelRead, handler: controller.GetChannelUsages},
	{method: http.MethodGet, path: "/concurrency", permission: authz.ChannelRead, handler: controller.GetChannelConcurrency},
	{method: http.MethodPost, path: "/concurrency/refresh", permission: authz.ChannelOperate, handler: controller.RefreshChannelConcurrency},
	{method: http.MethodGet, path: "/quota", permission: authz.ChannelRead, handler: controller.GetChannelQuotas},
	{method: http.MethodGet, path: "/:id/quota", permission: authz.ChannelRead, handler: controller.GetChannelQuota},
	{method: http.MethodPut, path: "/:id/quota", permission: authz.ChannelOperate, handler: controller.SetChannelQuota},
	{method: http.MethodPost, path: "/:id/quota/reset", permission: authz.ChannelOperate, handler: controller.ResetChannelQuota},
	{method: http.MethodGet, path: "/:id", permission: authz.ChannelRead, handler: controller.GetChannel},
	{method: http.MethodGet, path: "/:id/usage", permission: authz.ChannelRead, handler: controller.GetChannelUsage},
	{method: http.MethodGet, path: "/:id/checkin", permission: authz.ChannelRead, handler: controller.GetChannelCheckin},
	{method: http.MethodPost, path: "/:id/checkin/status", permission: authz.ChannelOperate, handler: controller.RequestChannelCheckinStatus},
	{method: http.MethodPost, path: "/:id/checkin", permission: authz.ChannelOperate, handler: controller.RequestChannelCheckin},
	{method: http.MethodPut, path: "/:id/checkin/schedule", permission: authz.ChannelOperate, handler: controller.SaveChannelCheckinSchedule},
	{method: http.MethodPost, path: "/:id/checkin/login", permission: authz.ChannelOperate, handler: controller.LoginChannelCheckin},
	{method: http.MethodGet, path: "/test", permission: authz.ChannelOperate, handler: controller.TestAllChannels},
	{method: http.MethodGet, path: "/test/:id", permission: authz.ChannelOperate, handler: controller.TestChannel},
	{method: http.MethodGet, path: "/update_balance", permission: authz.ChannelOperate, handler: controller.UpdateAllChannelsBalance},
	{method: http.MethodGet, path: "/update_balance/:id", permission: authz.ChannelOperate, handler: controller.UpdateChannelBalance},
	{method: http.MethodGet, path: "/update_balance/task/:task_id", permission: authz.ChannelOperate, handler: controller.GetChannelBalanceTask},
	{method: http.MethodPost, path: "/", permission: authz.ChannelSensitiveWrite, handler: controller.AddChannel},
	{method: http.MethodPut, path: "/", permission: authz.ChannelWrite, handler: controller.UpdateChannel},
	{method: http.MethodPost, path: "/status/batch", permission: authz.ChannelOperate, handler: controller.BatchUpdateChannelStatus},
	{method: http.MethodPost, path: "/:id/status", permission: authz.ChannelOperate, handler: controller.UpdateChannelStatus},
	{method: http.MethodPost, path: "/:id/hidden", permission: authz.ChannelOperate, handler: controller.UpdateChannelHidden},
	// Clearing a remembered upstream model refusal restores routing only; no
	// key, model or status changes, so the operate permission is enough.
	{method: http.MethodPost, path: "/:id/model_unavailable/restore", permission: authz.ChannelOperate, handler: controller.RestoreChannelModelUnavailability},
	{method: http.MethodDelete, path: "/disabled", permission: authz.ChannelDelete, handler: controller.DeleteDisabledChannel},
	{method: http.MethodPost, path: "/tag/disabled", permission: authz.ChannelOperate, handler: controller.DisableTagChannels},
	{method: http.MethodPost, path: "/tag/enabled", permission: authz.ChannelOperate, handler: controller.EnableTagChannels},
	{method: http.MethodPut, path: "/tag", permission: authz.ChannelWrite, handler: controller.EditTagChannels},
	{method: http.MethodDelete, path: "/:id", permission: authz.ChannelDelete, handler: controller.DeleteChannel},
	{method: http.MethodPost, path: "/batch", permission: authz.ChannelDelete, handler: controller.DeleteChannelBatch},
	{method: http.MethodPost, path: "/fix", permission: authz.ChannelOperate, handler: controller.FixChannelsAbilities},
	{method: http.MethodGet, path: "/fetch_models/:id", permission: authz.ChannelOperate, handler: controller.FetchUpstreamModels},
	{method: http.MethodGet, path: "/:id/vllm/status", permission: authz.ChannelRead, handler: controller.GetVLLMChannelStatus},
	{method: http.MethodGet, path: "/:id/sglang/status", permission: authz.ChannelRead, handler: controller.GetSGLangChannelStatus},
	// Model fingerprint checks are an operator-triggered, bounded probe run that
	// reuses the channel test path, so starting one spends the operator's
	// upstream quota and needs the channel operate permission.
	{method: http.MethodGet, path: "/:id/fingerprint/options", permission: authz.ChannelOperate, handler: controller.GetChannelFingerprintOptions},
	{method: http.MethodPost, path: "/:id/fingerprint/preview", permission: authz.ChannelOperate, handler: controller.PreviewChannelFingerprint},
	{method: http.MethodGet, path: "/:id/fingerprint/preview/:preview_id", permission: authz.ChannelOperate, handler: controller.GetChannelFingerprintPreview},
	{method: http.MethodPost, path: "/:id/fingerprint/reply", permission: authz.ChannelOperate, handler: controller.SubmitChannelFingerprintReply},
	{method: http.MethodPost, path: "/:id/fingerprint", permission: authz.ChannelOperate, handler: controller.StartChannelFingerprint},
	{method: http.MethodGet, path: "/:id/fingerprint/:job_id", permission: authz.ChannelOperate, handler: controller.GetChannelFingerprint},
	{method: http.MethodPost, path: "/:id/fingerprint/:job_id/cancel", permission: authz.ChannelOperate, handler: controller.CancelChannelFingerprint},
	{method: http.MethodPost, path: "/:id/fingerprint/:job_id/retry", permission: authz.ChannelOperate, handler: controller.RetryChannelFingerprintProbe},
	// Persisted per-model snapshots are administrator read data; starting a
	// recheck spends the operator's upstream quota, so it needs operate rights.
	{method: http.MethodGet, path: "/:id/fingerprint/snapshots", permission: authz.ChannelRead, handler: controller.GetChannelFingerprintSnapshots},
	{method: http.MethodPost, path: "/:id/fingerprint/recheck", permission: authz.ChannelOperate, handler: controller.RecheckChannelModelFingerprint},
	// A mapping correction rewrites channel routing, so it needs channel write
	// permission and commits its abilities and audit record atomically.
	{method: http.MethodPost, path: "/:id/fingerprint/mapping/preview", permission: authz.ChannelWrite, handler: controller.PreviewChannelFingerprintMapping},
	{method: http.MethodPost, path: "/:id/fingerprint/mapping", permission: authz.ChannelWrite, handler: controller.ApplyChannelFingerprintMapping},
	{method: http.MethodPost, path: "/fetch_models", permission: authz.ChannelSensitiveWrite, handler: controller.FetchModels},
	{method: http.MethodPost, path: "/:id/codex/refresh", permission: authz.ChannelSensitiveWrite, handler: controller.RefreshCodexChannelCredential},
	{method: http.MethodPost, path: "/:id/plugin_login", permission: authz.ChannelSensitiveWrite, handler: controller.StartPluginLogin},
	{method: http.MethodPost, path: "/:id/plugin_login/continue", permission: authz.ChannelSensitiveWrite, handler: controller.ContinuePluginLogin},
	{method: http.MethodPost, path: "/plugin_login/callback", permission: authz.ChannelSensitiveWrite, handler: controller.CompletePluginLoginCallback},
	{method: http.MethodGet, path: "/:id/plugin_credentials", permission: authz.ChannelRead, handler: controller.GetPluginCredentials},
	{method: http.MethodGet, path: "/:id/codex/usage", permission: authz.ChannelRead, handler: controller.GetCodexChannelUsage},
	{method: http.MethodGet, path: "/:id/codex/usage/reset-credits", permission: authz.ChannelRead, handler: controller.GetCodexChannelRateLimitResetCredits},
	{method: http.MethodPost, path: "/:id/codex/usage/reset", permission: authz.ChannelOperate, handler: controller.ResetCodexChannelUsage},
	{method: http.MethodPost, path: "/ollama/pull", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaPullModel},
	{method: http.MethodPost, path: "/ollama/pull/stream", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaPullModelStream},
	{method: http.MethodDelete, path: "/ollama/delete", permission: authz.ChannelDelete, handler: controller.OllamaDeleteModel},
	{method: http.MethodGet, path: "/ollama/version/:id", permission: authz.ChannelSensitiveWrite, handler: controller.OllamaVersion},
	{method: http.MethodPost, path: "/batch/tag", permission: authz.ChannelWrite, handler: controller.BatchSetChannelTag},
	{method: http.MethodGet, path: "/tag/models", permission: authz.ChannelRead, handler: controller.GetTagModels},
	{method: http.MethodPost, path: "/copy/:id", permission: authz.ChannelSensitiveWrite, handler: controller.CopyChannel},
	{method: http.MethodPost, path: "/multi_key/manage", permission: authz.ChannelOperate, handler: controller.ManageMultiKeys},
	{method: http.MethodPost, path: "/upstream_updates/apply", permission: authz.ChannelWrite, handler: controller.ApplyChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/apply_all", permission: authz.ChannelWrite, handler: controller.ApplyAllChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/detect", permission: authz.ChannelOperate, handler: controller.DetectChannelUpstreamModelUpdates},
	{method: http.MethodPost, path: "/upstream_updates/detect_all", permission: authz.ChannelOperate, handler: controller.DetectAllChannelUpstreamModelUpdates},
}
