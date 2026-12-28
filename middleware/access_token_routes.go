package middleware

import (
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
)

type accessTokenRuleKind int

const (
	// accessTokenRuleScope requires the token to carry scope.
	accessTokenRuleScope accessTokenRuleKind = iota + 1
	// accessTokenRuleAny accepts every valid scoped token; the handler applies
	// its own checks.
	accessTokenRuleAny
	// accessTokenRuleSession rejects every access token, legacy ones included.
	accessTokenRuleSession
)

type accessTokenRouteRule struct {
	kind  accessTokenRuleKind
	scope string
	// alternates lists every scope a token must carry for a route that admits
	// one of several permissions; empty when the route has a single scope.
	alternates []string
}

var (
	accessTokenAnyRule     = accessTokenRouteRule{kind: accessTokenRuleAny}
	accessTokenSessionRule = accessTokenRouteRule{kind: accessTokenRuleSession}
)

func accessTokenScopeRule(scope string) accessTokenRouteRule {
	return accessTokenRouteRule{kind: accessTokenRuleScope, scope: scope}
}

// accessTokenRouteRules declares the token rule of every dashboard route that
// is not guarded by RequirePermission, keyed by method and gin full path.
// Casbin-guarded routes declare themselves through
// DeclareAccessTokenPermissionRoute when they are registered.
var accessTokenRouteRules = map[string]accessTokenRouteRule{
	// router/api-router.go: top level
	"GET /api/models":                     accessTokenScopeRule("profile:read"),
	"GET /api/status/test":                accessTokenScopeRule("log:read"),
	"GET /api/pricing":                    accessTokenAnyRule,
	"GET /api/model-fingerprints":         accessTokenAnyRule,
	"GET /api/perf-metrics/summary":       accessTokenAnyRule,
	"GET /api/perf-metrics":               accessTokenAnyRule,
	"GET /api/rankings":                   accessTokenAnyRule,
	"GET /api/rankings/model-usage":       accessTokenAnyRule,
	"GET /api/status/instances":           accessTokenAnyRule,
	"POST /api/oauth/state":               accessTokenSessionRule,
	"POST /api/oauth/email/bind/start":    accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/email/bind/resend":   accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/email/bind":          accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/wechat/bind":         accessTokenScopeRule("account_security:write"),
	"POST /api/oauth/telegram/bind/start": accessTokenSessionRule,
	"GET /api/oauth/:provider":            accessTokenSessionRule,
	"GET /api/verify/methods":             accessTokenAnyRule,
	"POST /api/verify":                    accessTokenAnyRule,

	// router/api-router.go: /api/announcements
	"GET /api/announcements/stats": accessTokenAnyRule,
	// Reading and liking are interactive browser-session actions. Keep scoped
	// and legacy PATs from recording engagement on a user's behalf.
	"POST /api/announcements/:id/read":   accessTokenSessionRule,
	"POST /api/announcements/:id/like":   accessTokenSessionRule,
	"DELETE /api/announcements/:id/like": accessTokenSessionRule,
	"GET /api/notice/stats":              accessTokenAnyRule,
	"POST /api/notice/read":              accessTokenSessionRule,
	"POST /api/notice/like":              accessTokenSessionRule,
	"DELETE /api/notice/like":            accessTokenSessionRule,

	// router/api-router.go: /api/user (self)
	"GET /api/user/sessions":                       accessTokenSessionRule,
	"GET /api/user/login-verification":             accessTokenSessionRule,
	"PUT /api/user/login-verification":             accessTokenSessionRule,
	"DELETE /api/user/sessions/:sid":               accessTokenSessionRule,
	"POST /api/user/sessions/revoke-others":        accessTokenSessionRule,
	"GET /api/user/self/groups":                    accessTokenScopeRule("profile:read"),
	"GET /api/user/self":                           accessTokenScopeRule("profile:read"),
	"GET /api/user/models":                         accessTokenScopeRule("profile:read"),
	"PUT /api/user/self":                           accessTokenScopeRule("profile:write"),
	"DELETE /api/user/self":                        accessTokenScopeRule("account_security:write"),
	"GET /api/user/access_tokens":                  accessTokenSessionRule,
	"GET /api/user/access_tokens/catalog":          accessTokenSessionRule,
	"GET /api/user/access_tokens/scopes":           accessTokenSessionRule,
	"POST /api/user/access_tokens":                 accessTokenSessionRule,
	"PATCH /api/user/access_tokens/:id":            accessTokenSessionRule,
	"DELETE /api/user/access_tokens/:id":           accessTokenSessionRule,
	"DELETE /api/user/access_tokens/legacy":        accessTokenSessionRule,
	"GET /api/user/passkey":                        accessTokenScopeRule("account_security:read"),
	"POST /api/user/passkey/register/begin":        accessTokenScopeRule("account_security:write"),
	"POST /api/user/passkey/register/finish":       accessTokenScopeRule("account_security:write"),
	"POST /api/user/passkey/verify/begin":          accessTokenAnyRule,
	"POST /api/user/passkey/verify/finish":         accessTokenAnyRule,
	"DELETE /api/user/passkey":                     accessTokenScopeRule("account_security:write"),
	"GET /api/user/aff":                            accessTokenScopeRule("wallet:read"),
	"GET /api/user/topup/info":                     accessTokenScopeRule("wallet:read"),
	"GET /api/user/topup/self":                     accessTokenScopeRule("wallet:read"),
	"POST /api/user/topup":                         accessTokenScopeRule("wallet:write"),
	"POST /api/user/pay":                           accessTokenScopeRule("wallet:write"),
	"POST /api/user/amount":                        accessTokenScopeRule("wallet:read"),
	"POST /api/user/stripe/pay":                    accessTokenScopeRule("wallet:write"),
	"POST /api/user/stripe/amount":                 accessTokenScopeRule("wallet:read"),
	"POST /api/user/creem/pay":                     accessTokenScopeRule("wallet:write"),
	"POST /api/user/waffo/amount":                  accessTokenScopeRule("wallet:read"),
	"POST /api/user/waffo/pay":                     accessTokenScopeRule("wallet:write"),
	"POST /api/user/waffo-pancake/amount":          accessTokenScopeRule("wallet:read"),
	"POST /api/user/waffo-pancake/pay":             accessTokenScopeRule("wallet:write"),
	"POST /api/user/aff_transfer":                  accessTokenScopeRule("wallet:write"),
	"PUT /api/user/setting":                        accessTokenScopeRule("profile:write"),
	"GET /api/user/2fa/status":                     accessTokenScopeRule("account_security:read"),
	"POST /api/user/2fa/setup":                     accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/enable":                    accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/disable":                   accessTokenScopeRule("account_security:write"),
	"POST /api/user/2fa/backup_codes":              accessTokenScopeRule("account_security:write"),
	"GET /api/user/checkin":                        accessTokenScopeRule("wallet:read"),
	"POST /api/user/checkin":                       accessTokenScopeRule("wallet:write"),
	"GET /api/user/oauth/bindings":                 accessTokenScopeRule("account_security:read"),
	"DELETE /api/user/oauth/bindings/:provider_id": accessTokenScopeRule("account_security:write"),

	// router/api-router.go: /api/user (admin)
	"GET /api/user/":                                   accessTokenScopeRule("user:read"),
	"GET /api/user/topup":                              accessTokenScopeRule("billing:read"),
	"POST /api/user/topup/complete":                    accessTokenScopeRule("billing:write"),
	"GET /api/user/search":                             accessTokenScopeRule("user:read"),
	"GET /api/user/:id/oauth/bindings":                 accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/oauth/bindings/:provider_id": accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id/bindings/:binding_type":      accessTokenScopeRule("user:write"),
	"GET /api/user/:id":                                accessTokenScopeRule("user:read"),
	"GET /api/user/:id/rate_limit":                     accessTokenScopeRule("user:read"),
	"PUT /api/user/:id/rate_limit":                     accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id/rate_limit":                  accessTokenScopeRule("user:write"),
	"POST /api/user/rate_limit/clear_group":            accessTokenScopeRule("user:write"),
	"POST /api/user/":                                  accessTokenScopeRule("user:write"),
	"POST /api/user/manage":                            accessTokenScopeRule("user:write"),
	"PUT /api/user/":                                   accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id":                             accessTokenScopeRule("user:write"),
	"DELETE /api/user/:id/reset_passkey":               accessTokenScopeRule("user:write"),
	"GET /api/user/2fa/stats":                          accessTokenScopeRule("user:read"),
	"DELETE /api/user/:id/2fa":                         accessTokenScopeRule("user:write"),

	// router/api-router.go: /api/subscription
	"GET /api/subscription/plans":                                    accessTokenScopeRule("wallet:read"),
	"GET /api/subscription/self":                                     accessTokenScopeRule("wallet:read"),
	"PUT /api/subscription/self/preference":                          accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/balance/pay":                             accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/epay/pay":                                accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/stripe/pay":                              accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/creem/pay":                               accessTokenScopeRule("wallet:write"),
	"POST /api/subscription/waffo-pancake/pay":                       accessTokenScopeRule("wallet:write"),
	"GET /api/subscription/admin/plans":                              accessTokenScopeRule("billing:read"),
	"GET /api/subscription/admin/active-users":                       accessTokenScopeRule("billing:read"),
	"POST /api/subscription/admin/plans":                             accessTokenScopeRule("billing:write"),
	"PUT /api/subscription/admin/plans/:id":                          accessTokenScopeRule("billing:write"),
	"PATCH /api/subscription/admin/plans/:id":                        accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/bind":                              accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/plans/:id/subscriptions/reset":     accessTokenScopeRule("billing:write"),
	"GET /api/subscription/admin/users/:id/subscriptions":            accessTokenScopeRule("billing:read"),
	"POST /api/subscription/admin/users/:id/subscriptions":           accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/users/:id/subscriptions/reset":     accessTokenScopeRule("billing:write"),
	"POST /api/subscription/admin/user_subscriptions/:id/invalidate": accessTokenScopeRule("billing:write"),
	"DELETE /api/subscription/admin/user_subscriptions/:id":          accessTokenScopeRule("billing:write"),

	// Upstream account credentials are managed only through a root browser session.
	"GET /api/account/":                          accessTokenSessionRule,
	"GET /api/account/credentials":               accessTokenSessionRule,
	"GET /api/account/groups":                    accessTokenSessionRule,
	"GET /api/account/:id":                       accessTokenSessionRule,
	"PATCH /api/account/credentials/metadata":    accessTokenSessionRule,
	"POST /api/account/":                         accessTokenSessionRule,
	"PUT /api/account/:id":                       accessTokenSessionRule,
	"DELETE /api/account/:id":                    accessTokenSessionRule,
	"POST /api/account/batch/delete":             accessTokenSessionRule,
	"POST /api/account/batch/clear-error":        accessTokenSessionRule,
	"POST /api/account/batch/update-credentials": accessTokenSessionRule,
	"POST /api/account/batch/refresh-usage":      accessTokenSessionRule,
	"POST /api/account/:id/usage":                accessTokenSessionRule,
	"POST /api/account/:id/test":                 accessTokenSessionRule,
	"GET /api/account/export":                    accessTokenSessionRule,
	"POST /api/account/import":                   accessTokenSessionRule,
	"POST /api/account/import/credentials":       accessTokenSessionRule,
	"GET /api/account/export/credentials":        accessTokenSessionRule,

	// router/api-router.go: /api/option
	"GET /api/option/":                                           accessTokenScopeRule("option:read"),
	"GET /api/option/log_storage":                                accessTokenScopeRule("option:read"),
	"GET /api/option/request_policy":                             accessTokenScopeRule("option:read"),
	"PATCH /api/option/request_policy":                           accessTokenScopeRule("option:write"),
	"GET /api/option/channel_fingerprints":                       accessTokenScopeRule("option:read"),
	"PUT /api/option/channel_fingerprints":                       accessTokenScopeRule("option:write"),
	"PUT /api/option/":                                           accessTokenScopeRule("option:write"),
	"PUT /api/option/batch":                                      accessTokenScopeRule("option:write"),
	"PUT /api/option/passkey/domains":                            accessTokenScopeRule("option:write"),
	"GET /api/option/model_pricing":                              accessTokenScopeRule("option:read"),
	"GET /api/option/model_pricing/issues":                       accessTokenScopeRule("option:read"),
	"PATCH /api/option/model_pricing":                            accessTokenScopeRule("option:write"),
	"POST /api/option/model_pricing/convert":                     accessTokenScopeRule("option:read"),
	"POST /api/option/model_pricing/preview":                     accessTokenScopeRule("option:read"),
	"POST /api/option/payment_compliance":                        accessTokenSessionRule,
	"GET /api/option/channel_affinity_cache":                     accessTokenScopeRule("option:read"),
	"DELETE /api/option/channel_affinity_cache":                  accessTokenScopeRule("option:write"),
	"POST /api/option/rest_model_ratio":                          accessTokenScopeRule("option:write"),
	"GET /api/option/waffo-pancake/catalog":                      accessTokenScopeRule("option:read"),
	"POST /api/option/waffo-pancake/pair":                        accessTokenScopeRule("option:write"),
	"POST /api/option/waffo-pancake/save":                        accessTokenScopeRule("option:write"),
	"POST /api/option/waffo-pancake/subscription-product":        accessTokenScopeRule("option:write"),
	"GET /api/option/waffo-pancake/subscription-product-options": accessTokenScopeRule("option:read"),

	// Upstream account enrollment belongs to the initiating root browser
	// session; scoped and legacy access tokens cannot start or recover it.
	"POST /api/account/oauth/start":    accessTokenSessionRule,
	"POST /api/account/oauth/poll":     accessTokenSessionRule,
	"POST /api/account/oauth/complete": accessTokenSessionRule,

	// CPA holds a full upstream management credential. Only live root browser
	// sessions may read its projection or authorize requests; legacy PATs too.
	"GET /api/cpa/settings":                       accessTokenSessionRule,
	"PUT /api/cpa/settings":                       accessTokenSessionRule,
	"POST /api/cpa/test":                          accessTokenSessionRule,
	"GET /api/cpa/credentials":                    accessTokenSessionRule,
	"POST /api/cpa/credentials/import":            accessTokenSessionRule,
	"POST /api/cpa/credentials/:auth_index/usage": accessTokenSessionRule,
	// Multi-source endpoints manage the same upstream credential, so the same
	// live root browser session rule applies to every one of them.
	"GET /api/cpa/sources":                                    accessTokenSessionRule,
	"POST /api/cpa/sources":                                   accessTokenSessionRule,
	"PUT /api/cpa/sources/:id":                                accessTokenSessionRule,
	"DELETE /api/cpa/sources/:id":                             accessTokenSessionRule,
	"POST /api/cpa/sources/test":                              accessTokenSessionRule,
	"GET /api/cpa/sources/credentials":                        accessTokenSessionRule,
	"POST /api/cpa/sources/:id/credentials/:auth_index/usage": accessTokenSessionRule,

	// router/api-router.go: /api/custom-oauth-provider, /api/ratio_sync
	"POST /api/custom-oauth-provider/discovery": accessTokenScopeRule("option:write"),
	"GET /api/custom-oauth-provider/":           accessTokenScopeRule("option:read"),
	"GET /api/custom-oauth-provider/:id":        accessTokenScopeRule("option:read"),
	"POST /api/custom-oauth-provider/":          accessTokenScopeRule("option:write"),
	"PUT /api/custom-oauth-provider/:id":        accessTokenScopeRule("option:write"),
	"DELETE /api/custom-oauth-provider/:id":     accessTokenScopeRule("option:write"),
	"GET /api/ratio_sync/channels":              accessTokenScopeRule("option:read"),
	"POST /api/ratio_sync/fetch":                accessTokenScopeRule("option:write"),

	// router/api-router.go: /api/performance, /api/system-task, /api/system-info
	"GET /api/performance/stats":                           accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/disk_cache":                   accessTokenScopeRule("ops:write"),
	"POST /api/performance/reset_stats":                    accessTokenScopeRule("ops:write"),
	"POST /api/performance/gc":                             accessTokenScopeRule("ops:write"),
	"GET /api/performance/logs":                            accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/logs":                         accessTokenScopeRule("ops:write"),
	"GET /api/performance/profile":                         accessTokenScopeRule("ops:read"),
	"POST /api/performance/profile":                        accessTokenScopeRule("ops:write"),
	"POST /api/performance/profile/cancel":                 accessTokenScopeRule("ops:write"),
	"GET /api/performance/profile/:id/download":            accessTokenScopeRule("ops:read"),
	"DELETE /api/performance/profile/:id":                  accessTokenScopeRule("ops:write"),
	"POST /api/system-task/log-cleanup":                    accessTokenScopeRule("ops:write"),
	"POST /api/system-task/usage-event-archive":            accessTokenScopeRule("ops:write"),
	"POST /api/system-task/legacy-acknowledgement-cleanup": accessTokenScopeRule("ops:write"),
	"GET /api/system-task/usage-event-retention":           accessTokenScopeRule("ops:read"),
	"POST /api/system/tasks/usage-statistics-verify":       accessTokenSessionRule,
	"GET /api/system-task/list":                            accessTokenScopeRule("ops:read"),
	"DELETE /api/system-task/history":                      accessTokenScopeRule("ops:write"),
	"GET /api/system-task/current":                         accessTokenScopeRule("ops:read"),
	"GET /api/system-task/:task_id":                        accessTokenScopeRule("ops:read"),

	// DNS bindings are restricted to an interactive root session.
	"GET /api/system-info/cloudflare":                     accessTokenSessionRule,
	"PUT /api/system-info/cloudflare":                     accessTokenSessionRule,
	"POST /api/system-info/cloudflare/test":               accessTokenSessionRule,
	"POST /api/system-info/instances/:node_name/rotation": accessTokenSessionRule,
	// Disabling an edge-node instance revokes its node tokens and is a root-only write.
	"POST /api/system-info/instances/:node_name/edge-disable": accessTokenSessionRule,
	// The secret-box status exposes only rotation metadata and stays a root-only read.
	"GET /api/system-info/secret-box/status": accessTokenSessionRule,

	"GET /api/system-info/instances":               accessTokenScopeRule("ops:read"),
	"GET /api/system-info/sync":                    accessTokenScopeRule("ops:read"),
	"DELETE /api/system-info/stale-instances":      accessTokenScopeRule("ops:write"),
	"DELETE /api/system-info/instances/:node_name": accessTokenScopeRule("ops:write"),
	// Node updates restart production containers: root browser sessions only.
	"GET /api/system-info/update/targets": accessTokenSessionRule,
	"GET /api/system-info/update/status":  accessTokenSessionRule,
	"POST /api/system-info/update":        accessTokenSessionRule,

	// router/api-router.go: /api/plugin/task
	"GET /api/plugin/task":                           accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task":                          accessTokenScopeRule("plugin:write"),
	"PUT /api/plugin/task":                           accessTokenScopeRule("plugin:write"),
	"GET /api/plugin/task/runtime/status":            accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/marketplace/sources":       accessTokenScopeRule("plugin:read"),
	"PUT /api/plugin/task/marketplace/sources":       accessTokenScopeRule("plugin:write"),
	"GET /api/plugin/task/:key":                      accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/icon":                 accessTokenScopeRule("plugin:read"),
	"GET /api/plugin/task/:key/versions":             accessTokenScopeRule("plugin:read"),
	"POST /api/plugin/task/:key/activate":            accessTokenScopeRule("plugin:write"),
	"POST /api/plugin/task/:key/status":              accessTokenScopeRule("plugin:write"),
	"POST /api/plugin/task/:key/dryrun":              accessTokenScopeRule("plugin:write"),
	"DELETE /api/plugin/task/:key/versions/:version": accessTokenScopeRule("plugin:write"),
	// router/api-router.go: /api/request_plugin
	"GET /api/request_plugin/review_tokens": accessTokenSessionRule,
	"PUT /api/request_plugin/instances":     accessTokenScopeRule("plugin:write"),
	"POST /api/request_plugin/dry_run":      accessTokenScopeRule("plugin:write"),

	// router/channel-router.go: the key route is RootAuth, not Casbin-guarded.
	"POST /api/channel/:id/key": accessTokenSessionRule,

	// router/proxy-router.go: managed proxy administration is browser-session
	// only. A personal access token has no dashboard session to bind a
	// single-use step-up proof to, and every route exposes write-only proxy
	// credentials or subscription secrets.
	"GET /api/proxy/egress/endpoints":            accessTokenSessionRule,
	"GET /api/proxy/egress/groups":               accessTokenSessionRule,
	"POST /api/proxy/egress/groups":              accessTokenSessionRule,
	"PUT /api/proxy/egress/groups/:id":           accessTokenSessionRule,
	"DELETE /api/proxy/egress/groups/:id":        accessTokenSessionRule,
	"POST /api/proxy/egress/groups/:id/select":   accessTokenSessionRule,
	"POST /api/proxy/egress/endpoints/:id/test":  accessTokenSessionRule,
	"PUT /api/proxy/egress/endpoints/:id/domain": accessTokenSessionRule,
	"GET /api/proxy/cluster":                     accessTokenSessionRule,
	"PUT /api/proxy/cluster/mihomo":              accessTokenSessionRule,
	"GET /api/proxy/":                            accessTokenSessionRule,
	"GET /api/proxy/subscriptions":               accessTokenSessionRule,
	"GET /api/proxy/subscriptions/:id/nodes":     accessTokenSessionRule,
	"GET /api/proxy/mihomo":                      accessTokenSessionRule,
	"GET /api/proxy/:id":                         accessTokenSessionRule,
	"GET /api/proxy/:id/stats":                   accessTokenSessionRule,
	"GET /api/proxy/:id/accounts":                accessTokenSessionRule,
	"POST /api/proxy/":                           accessTokenSessionRule,
	"PUT /api/proxy/:id":                         accessTokenSessionRule,
	"DELETE /api/proxy/:id":                      accessTokenSessionRule,
	"POST /api/proxy/batch/create":               accessTokenSessionRule,
	"POST /api/proxy/batch/delete":               accessTokenSessionRule,
	"POST /api/proxy/:id/test":                   accessTokenSessionRule,
	"POST /api/proxy/:id/quality":                accessTokenSessionRule,
	"POST /api/proxy/import":                     accessTokenSessionRule,
	"POST /api/proxy/export":                     accessTokenSessionRule,
	"POST /api/proxy/subscriptions/import":       accessTokenSessionRule,
	"POST /api/proxy/nodes/:id/enable":           accessTokenSessionRule,
	"POST /api/proxy/nodes/batch-enable":         accessTokenSessionRule,
	"PUT /api/proxy/mihomo":                      accessTokenSessionRule,
	"POST /api/proxy/mihomo/sync":                accessTokenSessionRule,

	// router/authz-router.go
	"GET /api/authz/catalog": accessTokenSessionRule,

	// router/api-router.go: /api/token
	"GET /api/token/":            accessTokenScopeRule("api_key:read"),
	"GET /api/token/search":      accessTokenScopeRule("api_key:read"),
	"GET /api/token/auto-groups": accessTokenScopeRule("api_key:read"),
	"GET /api/token/:id":         accessTokenScopeRule("api_key:read"),
	"POST /api/token/:id/key":    accessTokenScopeRule("api_key:reveal"),
	// Rotating a credential is browser-session only: a personal access token
	// must never replace the API key that its own scope already exposes.
	"POST /api/token/:id/key/rotate": accessTokenSessionRule,
	"POST /api/token/":               accessTokenScopeRule("api_key:write"),
	"PUT /api/token/":                accessTokenScopeRule("api_key:write"),
	"DELETE /api/token/:id":          accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch":          accessTokenScopeRule("api_key:write"),
	"POST /api/token/batch/keys":     accessTokenScopeRule("api_key:reveal"),

	// router/api-router.go: /api/redemption
	"GET /api/redemption/":           accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/export":     accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/batches":    accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/search":     accessTokenScopeRule("redemption:read"),
	"GET /api/redemption/:id":        accessTokenScopeRule("redemption:read"),
	"POST /api/redemption/":          accessTokenScopeRule("redemption:write"),
	"POST /api/redemption/batch":     accessTokenScopeRule("redemption:write"),
	"PUT /api/redemption/":           accessTokenScopeRule("redemption:write"),
	"DELETE /api/redemption/invalid": accessTokenScopeRule("redemption:write"),
	"DELETE /api/redemption/:id":     accessTokenScopeRule("redemption:write"),

	// router/api-router.go: /api/audit, /api/log, /api/data
	"GET /api/audit/self":                         accessTokenScopeRule("usage:read"),
	"GET /api/log/":                               accessTokenScopeRule("log:read"),
	"GET /api/log/errors":                         accessTokenSessionRule,
	"GET /api/log/errors/:fingerprint":            accessTokenSessionRule,
	"GET /api/log/request/:ref":                   accessTokenScopeRule("log:read"),
	"GET /api/log/request/:ref/raw":               accessTokenScopeRule("log:read"),
	"GET /api/log/request-id/:request_id":         accessTokenScopeRule("log:read"),
	"GET /api/log/session/:session_id":            accessTokenScopeRule("log:read"),
	"GET /api/log/session/:session_id/turn/:turn": accessTokenScopeRule("log:read"),
	"GET /api/log/stat":                           accessTokenScopeRule("log:read"),
	"GET /api/log/self/stat":                      accessTokenScopeRule("usage:read"),
	"GET /api/log/channel_affinity_usage_cache":   accessTokenScopeRule("log:read"),
	"GET /api/log/search":                         accessTokenScopeRule("log:read"),
	"GET /api/log/self":                           accessTokenScopeRule("usage:read"),
	"GET /api/log/self/search":                    accessTokenScopeRule("usage:read"),
	"GET /api/log/export":                         accessTokenScopeRule("log:read"),
	"GET /api/log/self/export":                    accessTokenScopeRule("usage:read"),
	"GET /api/data/":                              accessTokenScopeRule("log:read"),
	"GET /api/data/perf-metrics/summary":          accessTokenScopeRule("log:read"),
	"GET /api/data/users":                         accessTokenScopeRule("log:read"),
	"GET /api/data/self":                          accessTokenScopeRule("usage:read"),
	"GET /api/data/site-summary":                  accessTokenScopeRule("log:read"),
	"GET /api/data/flow":                          accessTokenScopeRule("log:read"),
	"GET /api/data/flow/self":                     accessTokenScopeRule("usage:read"),

	// router/api-router.go: /api/group, /api/prefill_group
	"GET /api/group/":               accessTokenScopeRule("group:read"),
	"POST /api/group/preview":       accessTokenScopeRule("group:read"),
	"GET /api/prefill_group/":       accessTokenScopeRule("group:read"),
	"POST /api/prefill_group/":      accessTokenScopeRule("group:write"),
	"PUT /api/prefill_group/":       accessTokenScopeRule("group:write"),
	"DELETE /api/prefill_group/:id": accessTokenScopeRule("group:write"),

	// router/api-router.go: /api/mj, /api/task
	"GET /api/mj/self":                 accessTokenScopeRule("usage:read"),
	"GET /api/mj/":                     accessTokenScopeRule("log:read"),
	"GET /api/task/self":               accessTokenScopeRule("usage:read"),
	"GET /api/task":                    accessTokenScopeRule("log:read"),
	"GET /api/task/:task_id/artifacts": accessTokenScopeRule("usage:read"),

	// router/api-router.go: /api/vendors, /api/models (admin)
	"POST /api/vendors/operations/preview":  accessTokenScopeRule("model:read"),
	"POST /api/vendors/operations":          accessTokenScopeRule("model:write"),
	"GET /api/vendors/":                     accessTokenScopeRule("model:read"),
	"GET /api/vendors/search":               accessTokenScopeRule("model:read"),
	"GET /api/vendors/:id":                  accessTokenScopeRule("model:read"),
	"POST /api/vendors/":                    accessTokenScopeRule("model:write"),
	"PUT /api/vendors/":                     accessTokenScopeRule("model:write"),
	"DELETE /api/vendors/:id":               accessTokenScopeRule("model:write"),
	"GET /api/models/sync_upstream/preview": accessTokenScopeRule("model:read"),
	"POST /api/models/sync_upstream":        accessTokenScopeRule("model:write"),
	"POST /api/models/delete":               accessTokenScopeRule("model:write"),
	"GET /api/models/missing":               accessTokenScopeRule("model:read"),
	"GET /api/models/":                      accessTokenScopeRule("model:read"),
	"GET /api/models/search":                accessTokenScopeRule("model:read"),
	"GET /api/models/:id":                   accessTokenScopeRule("model:read"),
	"POST /api/models/":                     accessTokenScopeRule("model:write"),
	"PUT /api/models/":                      accessTokenScopeRule("model:write"),
	"DELETE /api/models/:id":                accessTokenScopeRule("model:write"),

	// router/api-router.go: /api/deployments
	"GET /api/deployments/settings":                     accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/settings/test-connection":    accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/":                             accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/search":                       accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/test-connection":             accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/hardware-types":               accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/locations":                    accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/available-replicas":           accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/price-estimation":            accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/check-name":                   accessTokenScopeRule("deployment:read"),
	"POST /api/deployments/":                            accessTokenScopeRule("deployment:write"),
	"GET /api/deployments/:id":                          accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/logs":                     accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/containers":               accessTokenScopeRule("deployment:read"),
	"GET /api/deployments/:id/containers/:container_id": accessTokenScopeRule("deployment:read"),
	"PUT /api/deployments/:id":                          accessTokenScopeRule("deployment:write"),
	"PUT /api/deployments/:id/name":                     accessTokenScopeRule("deployment:write"),
	"POST /api/deployments/:id/extend":                  accessTokenScopeRule("deployment:write"),
	"DELETE /api/deployments/:id":                       accessTokenScopeRule("deployment:write"),

	// router/relay-router.go
	"GET /pg/channels":          accessTokenSessionRule,
	"GET /pg/channels/options":  accessTokenSessionRule,
	"GET /pg/channels/selected": accessTokenSessionRule,
	"POST /pg/chat/completions": accessTokenSessionRule,
}

var (
	permissionRouteRulesMu sync.RWMutex
	permissionRouteRules   = map[string]accessTokenRouteRule{}
)

// DeclareAccessTokenPermissionRoute records that the Casbin permission guarding
// a route is also the token scope it requires. It runs while routes are
// registered and panics on conflicting declarations.
func DeclareAccessTokenPermissionRoute(method, fullPath string, permission authz.Permission) {
	declareAccessTokenRouteRule(method+" "+fullPath, accessTokenScopeRule(service.AccessTokenScopeOf(permission)), false)
}

// DeclareAccessTokenPermissionAlternatives records that a route admits a token
// only when the token carries every one of the listed permissions. It is used
// for routes whose handler selects the permission by request content.
func DeclareAccessTokenPermissionAlternatives(method, fullPath string, permissions ...authz.Permission) {
	if len(permissions) == 0 {
		panic("permission alternatives must not be empty")
	}
	alternates := make([]string, 0, len(permissions))
	for _, permission := range permissions {
		alternates = append(alternates, service.AccessTokenScopeOf(permission))
	}
	slices.Sort(alternates)
	rule := accessTokenRouteRule{kind: accessTokenRuleScope, scope: alternates[0], alternates: alternates}
	declareAccessTokenRouteRule(method+" "+fullPath, rule, false)
}

// DeclareAccessTokenSessionRoute records a permission route that only a
// browser session may call. It may follow DeclareAccessTokenPermissionRoute on
// the same key, which tightens the rule to session-only; a second session
// declaration of the same key panics.
func DeclareAccessTokenSessionRoute(method, fullPath string) {
	declareAccessTokenRouteRule(method+" "+fullPath, accessTokenSessionRule, true)
}

func declareAccessTokenRouteRule(key string, rule accessTokenRouteRule, sessionOverride bool) {
	permissionRouteRulesMu.Lock()
	defer permissionRouteRulesMu.Unlock()
	// Several handlers may guard the same route with one permission; static
	// declarations keep their shape and declared permission routes accumulate
	// the scopes they asked for.
	if existing, ok := accessTokenRouteRules[key]; ok {
		// A static declaration is authoritative: a permission route declared
		// later on the same key (GET /api/option/ keeps option:read because the
		// handler selects per option) follows the static rule. A session request
		// must match a session static rule; repeating an identical session rule is
		// idempotent so a test or a second router build may register it again.
		if sessionOverride && existing.kind != accessTokenRuleSession {
			panic(fmt.Sprintf("access token route %s is declared twice", key))
		}
		return
	}
	if existing, ok := permissionRouteRules[key]; ok {
		switch {
		case len(rule.alternates) > 0 && len(existing.alternates) > 0 && slices.Equal(existing.alternates, rule.alternates):
			return
		case sessionOverride && existing.kind == accessTokenRuleScope && len(existing.alternates) == 0 && existing.scope != "":
		case sessionOverride && existing.kind == accessTokenRuleSession:
			// The same session rule registered again: keep one copy.
			return
		case !sessionOverride && len(rule.alternates) == 0 && existing.kind == rule.kind && existing.scope == rule.scope:
			return
		default:
			panic(fmt.Sprintf("access token route %s is declared twice", key))
		}
	}
	permissionRouteRules[key] = rule
}

// AccessTokenRouteRule returns the rule for "METHOD /full/path".
func AccessTokenRouteRule(key string) (accessTokenRouteRule, bool) {
	if rule, ok := accessTokenRouteRules[key]; ok {
		return rule, true
	}
	permissionRouteRulesMu.RLock()
	defer permissionRouteRulesMu.RUnlock()
	rule, ok := permissionRouteRules[key]
	return rule, ok
}

// AccessTokenRouteRuleKeys lists every declared route key, sorted.
func AccessTokenRouteRuleKeys() []string {
	permissionRouteRulesMu.RLock()
	var keys []string
	for key := range permissionRouteRules {
		if _, static := accessTokenRouteRules[key]; !static {
			keys = append(keys, key)
		}
	}
	permissionRouteRulesMu.RUnlock()
	keys = slices.AppendSeq(keys, maps.Keys(accessTokenRouteRules))
	slices.Sort(keys)
	return keys
}

// Scope returns the token scope the rule requires, or "" for any/session rules.
func (rule accessTokenRouteRule) Scope() string {
	return rule.scope
}

// Kind names the rule category: "scope", "any" or "session".
func (rule accessTokenRouteRule) Kind() string {
	switch rule.kind {
	case accessTokenRuleScope:
		return "scope"
	case accessTokenRuleAny:
		return "any"
	case accessTokenRuleSession:
		return "session"
	}
	return ""
}
