// Proxy management HTTP surface: root-only list/detail, CRUD, batch, import and
// export, subscription inventory, probe/quality, and mihomo settings/sync.
//
// Every mutating route is bound to one single-use `proxy.manage` proof whose
// context names the action and the exact row IDs, so a proof issued for one
// action or row cannot authorize another. Read routes need no proof but stay
// restricted to a live root browser session: access tokens never reach them.
//
// ProxyView carries no password envelope, subscription URL, node config or
// mihomo secret. Every displayed string is scrubbed against the row's own
// decrypted credentials before projection.
package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const (
	// Request-body ceilings. Escaped JSON can be several times the raw value, so
	// the reader limit stays above each field's own decoded cap.
	managedProxyBodyLimit     = 32 << 10
	managedProxyBatchBodyLim  = 4 << 20
	managedProxyBatchLimit    = 1 << 20
	managedProxyImportBodyLim = 8 << 20
	managedClashBodyLimit     = 8 << 20
	managedClashRequestLimit  = 5 << 20
)

// managedProxyView is the only shape a non-export response returns. `availability`
// and `sync_status` drive translated frontend text; `selectable` is computed per
// response and is not a durable reservation.
type managedProxyView struct {
	ID                 int               `json:"id"`
	Name               string            `json:"name"`
	Protocol           string            `json:"protocol"`
	Host               string            `json:"host"`
	Port               int               `json:"port"`
	Status             string            `json:"status"`
	ExpiresAt          int64             `json:"expires_at"`
	ExpiryWarnDays     int               `json:"expiry_warn_days"`
	ExpiringSoon       bool              `json:"expiring_soon"`
	FallbackMode       string            `json:"fallback_mode"`
	BackupProxyID      *int              `json:"backup_proxy_id"`
	NodeID             *int              `json:"node_id"`
	BoundAccountCount  int64             `json:"bound_account_count"`
	UsernameConfigured bool              `json:"username_configured"`
	PasswordConfigured bool              `json:"password_configured"`
	CredentialsMasked  map[string]string `json:"credentials_masked"`
	Selectable         bool              `json:"selectable"`
	Availability       string            `json:"availability"`
	SyncStatus         string            `json:"sync_status"`
	LastLatencyMs      *int64            `json:"last_latency_ms"`
	LastExitIP         string            `json:"last_exit_ip"`
	LastCountry        string            `json:"last_country"`
	LastCountryCode    string            `json:"last_country_code"`
	LastRegion         string            `json:"last_region"`
	LastCity           string            `json:"last_city"`
	LastCheckedAt      int64             `json:"last_checked_at"`
	LastProbeStatus    string            `json:"last_probe_status"`
	CreatedTime        int64             `json:"created_time"`
	UpdatedTime        int64             `json:"updated_time"`
}

type managedProxyPage struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
}

func proxyRequestFailure(c *gin.Context, status int, message string) {
	common.ApiErrorStatus(c, status, common.NewMessage(message))
}

// requireProxyBrowserSession accepts only a live root dashboard session. An
// access token resolves to no SessionID and fails here even when a route-level
// rule would otherwise admit it.
func requireProxyBrowserSession(c *gin.Context) (service.AuthIdentity, bool) {
	identity, ok := middleware.GetSessionAuthIdentity(c)
	if !ok || c.GetBool("use_access_token") || identity.SessionID == "" ||
		c.GetInt("role") != common.RoleRootUser || identity.UserID != c.GetInt("id") {
		proxyRequestFailure(c, http.StatusForbidden, "A dashboard login session is required")
		return service.AuthIdentity{}, false
	}
	return identity, true
}

// requireProxyProof consumes the single-use proof for one action and row set.
// The proof commits before the business change, so a failed action never
// restores it.
func requireProxyProof(c *gin.Context, action string, ids []int) (service.AuthIdentity, bool) {
	identity, ok := requireProxyBrowserSession(c)
	if !ok {
		return service.AuthIdentity{}, false
	}
	ids = slices.Compact(slices.Sorted(slices.Values(ids)))
	if ids == nil {
		ids = []int{}
	}
	payload, err := common.Marshal(service.ProxyManagementContext{Action: action, IDs: ids})
	if err != nil {
		proxyRequestFailure(c, http.StatusInternalServerError, "Please try again later.")
		return service.AuthIdentity{}, false
	}
	operation := service.VerificationOperation{Scope: service.VerificationScopeProxyManage, Context: payload}
	if middleware.RequireSecurityProof(c, operation) == nil {
		return service.AuthIdentity{}, false
	}
	return identity, true
}

func proxyActionAudit(c *gin.Context, action string, params map[string]any) model.AuditEventDraft {
	return buildAuditDraft(snapshotAuditActor(c), "proxy."+action, params)
}

// recordProxyActionAudit persists the event for actions whose rows do not commit
// their audit inside a model transaction (probe, export, mihomo, node toggle).
func recordProxyActionAudit(c *gin.Context, action string, params map[string]any) error {
	_, err := model.RecordManagementAuditDurable(c.Request.Context(), proxyActionAudit(c, action, params))
	return err
}

func proxyWriteError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, model.ErrProxyInvalid), errors.Is(err, service.ErrClashSubscriptionInvalid):
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
	case errors.Is(err, model.ErrProxyNodeNotFound), errors.Is(err, gorm.ErrRecordNotFound):
		proxyRequestFailure(c, http.StatusNotFound, "Proxy was not found")
	case errors.Is(err, model.ErrProxyInUse):
		proxyRequestFailure(c, http.StatusConflict, "Proxy is in use by accounts or other proxies")
	case errors.Is(err, model.ErrProxyConflict), errors.Is(err, model.ErrProxyMihomoBusy), errors.Is(err, service.ErrMihomoSync):
		proxyRequestFailure(c, http.StatusConflict, "Proxy configuration changed; reload and try again")
	case errors.Is(err, model.ErrProxyMihomoDisabled):
		proxyRequestFailure(c, http.StatusConflict, "mihomo is not enabled")
	case errors.Is(err, model.ErrUserSessionInactive):
		proxyRequestFailure(c, http.StatusUnauthorized, "The current session is no longer active")
	case errors.Is(err, common.ErrSecretBoxInvalid), errors.Is(err, common.ErrSecretBoxUnconfigured):
		proxyRequestFailure(c, http.StatusConflict, "Stored proxy credentials cannot be opened")
	case errors.Is(err, context.Canceled):
		proxyRequestFailure(c, http.StatusRequestTimeout, "Proxy operation was cancelled")
	case errors.Is(err, context.DeadlineExceeded):
		proxyRequestFailure(c, http.StatusGatewayTimeout, "Proxy operation timed out")
	case errors.Is(err, service.ErrManagedProxyUnavailable):
		proxyRequestFailure(c, http.StatusBadGateway, "Proxy is unavailable")
	default:
		proxyRequestFailure(c, http.StatusInternalServerError, "Please try again later.")
	}
}

// proxyAvailability derives selectable state from the rows already loaded for
// this response. A missing or corrupt runtime setting yields "unavailable"; it
// never falls back to direct.
//
// The node path deliberately compares the durable state directly instead of
// running the runtime gate, which reserves a write transaction per row. During a
// sync the node row is already `pending`, so a row cannot be reported selectable
// while its listener credentials are being rotated.
func proxyAvailability(proxy *model.Proxy, now int64, settings *model.ProxyMihomoSettings, node *model.ProxyNode) (bool, string, string) {
	if proxy.Status != "active" {
		return false, "disabled", ""
	}
	if proxy.IsExpired(now) {
		return false, "expired", ""
	}
	if proxy.NodeId == nil {
		return true, "ready", ""
	}
	if settings == nil {
		return false, "unavailable", "failed"
	}
	if !settings.Enabled() {
		return false, "mihomo_not_enabled", "disabled"
	}
	if node == nil || node.Id != *proxy.NodeId {
		return false, "unavailable", "failed"
	}
	if !node.Supported {
		return false, "node_unsupported", node.SyncStatus
	}
	if node.SyncError != "" || node.SyncStatus == "failed" {
		return false, "node_failed", "failed"
	}
	if !node.Enabled {
		return false, "disabled", node.SyncStatus
	}
	if node.SyncStatus != "synced" || node.ListenerPort == nil {
		return false, "node_pending", node.SyncStatus
	}
	if proxy.Protocol != "socks5" || proxy.Host != settings.ListenHost || proxy.Port != *node.ListenerPort || proxy.Username == "" {
		return false, "node_pending", node.SyncStatus
	}
	return true, "ready", node.SyncStatus
}

// proxyProbeState loads the node runtime once per response instead of once per row.
type proxyProbeState struct {
	settings *model.ProxyMihomoSettings
	nodes    map[int]*model.ProxyNode
}

func loadProxyProbeState(ctx context.Context, rows []model.Proxy) (*proxyProbeState, error) {
	state := &proxyProbeState{nodes: map[int]*model.ProxyNode{}}
	nodeIDs := make([]int, 0, len(rows))
	for i := range rows {
		if rows[i].NodeId != nil {
			nodeIDs = append(nodeIDs, *rows[i].NodeId)
		}
	}
	if len(nodeIDs) == 0 {
		return state, nil
	}
	settings, err := model.GetProxyMihomoSettings(ctx)
	if err != nil {
		// A corrupt or unreadable setting must not fail the whole list; every
		// node-backed row reports `unavailable` instead.
		return state, nil
	}
	state.settings = settings
	nodes, err := model.GetProxyNodes(ctx, nodeIDs)
	if err != nil {
		return nil, err
	}
	for i := range nodes {
		state.nodes[nodes[i].Id] = &nodes[i]
	}
	return state, nil
}

func proxyView(ctx context.Context, proxy *model.Proxy, bound int64, state *proxyProbeState) (*managedProxyView, error) {
	if proxy == nil || proxy.Id <= 0 {
		return nil, model.ErrProxyInvalid
	}
	if state == nil {
		loaded, err := loadProxyProbeState(ctx, []model.Proxy{*proxy})
		if err != nil {
			return nil, err
		}
		state = loaded
	}
	password, err := proxy.OpenPassword()
	if err != nil {
		return nil, common.ErrSecretBoxInvalid
	}
	usernameConfigured, passwordConfigured := proxy.Username != "", len(password) > 0
	secrets := []string{proxy.Username, string(password)}
	clear(password)
	var node *model.ProxyNode
	if proxy.NodeId != nil {
		node = state.nodes[*proxy.NodeId]
	}
	selectable, availability, syncStatus := proxyAvailability(proxy, time.Now().Unix(), state.settings, node)
	var latency *int64
	if proxy.LastLatencyMs != nil {
		value := *proxy.LastLatencyMs
		latency = &value
	}
	masked := make(map[string]string, 2)
	if usernameConfigured {
		masked["username"] = "set"
	}
	if passwordConfigured {
		masked["password"] = "set"
	}
	return &managedProxyView{
		ID: proxy.Id, Name: redactProxySecrets(proxy.Name, secrets), Protocol: proxy.Protocol,
		Host: redactProxySecrets(proxy.Host, secrets), Port: proxy.Port, Status: proxy.Status,
		ExpiresAt: proxy.ExpiresAt, ExpiryWarnDays: proxy.ExpiryWarnDays,
		ExpiringSoon: proxy.IsExpiringSoon(time.Now().Unix()), FallbackMode: proxy.FallbackMode,
		BackupProxyID: proxy.BackupProxyId, NodeID: proxy.NodeId, BoundAccountCount: bound,
		UsernameConfigured: usernameConfigured, PasswordConfigured: passwordConfigured, CredentialsMasked: masked,
		Selectable: selectable, Availability: availability, SyncStatus: syncStatus, LastLatencyMs: latency,
		LastExitIP: redactProxySecrets(proxy.LastExitIp, secrets), LastCountry: redactProxySecrets(proxy.LastCountry, secrets),
		LastCountryCode: redactProxySecrets(proxy.LastCountryCode, secrets), LastRegion: redactProxySecrets(proxy.LastRegion, secrets),
		LastCity: redactProxySecrets(proxy.LastCity, secrets), LastCheckedAt: proxy.LastCheckedAt,
		LastProbeStatus: safeProxyProbeStatus(proxy.LastProbeStatus), CreatedTime: proxy.CreatedTime, UpdatedTime: proxy.UpdatedTime,
	}, nil
}

// safeProxyProbeStatus keeps the stored column a fixed class, never provider prose.
func safeProxyProbeStatus(value string) string {
	if slices.Contains([]string{"", "pass", "fail", "configuration", "controller", "listener", "cancelled", "changed",
		"timeout", "dns", "tls", "network", "response", "unavailable", "upstream"}, value) {
		return value
	}
	return "unavailable"
}

func parseProxyID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return 0, false
	}
	return id, true
}

func parseManagedPage(c *gin.Context, defaultSize int) (int, int, bool) {
	page, size := 1, defaultSize
	if raw := c.Query("p"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 {
			proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
			return 0, 0, false
		}
		page = value
	}
	if raw := c.Query("page_size"); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 100 {
			proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
			return 0, 0, false
		}
		size = value
	}
	if page-1 > int(^uint(0)>>1)/size {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return 0, 0, false
	}
	return page, size, true
}

func GetManagedProxies(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	page, size, ok := parseManagedPage(c, 20)
	if !ok {
		return
	}
	protocol, status := strings.TrimSpace(c.Query("protocol")), strings.TrimSpace(c.Query("status"))
	keyword := strings.TrimSpace(c.Query("keyword"))
	if len(keyword) > 100 ||
		protocol != "" && !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, protocol) ||
		status != "" && !slices.Contains([]string{"active", "disabled"}, status) {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	rows, total, err := model.ListProxies(c.Request.Context(), model.ProxyFilter{Keyword: keyword, Protocol: protocol, Status: status}, (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	state, err := loadProxyProbeState(c.Request.Context(), rows)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	ids := make([]int, 0, len(rows))
	for i := range rows {
		ids = append(ids, rows[i].Id)
	}
	counts, err := model.ManagedProxyAccountCounts(c.Request.Context(), ids)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	items := make([]managedProxyView, 0, len(rows))
	for i := range rows {
		item, err := proxyView(c.Request.Context(), &rows[i], counts[rows[i].Id], state)
		if err != nil {
			proxyWriteError(c, err)
			return
		}
		items = append(items, *item)
	}
	common.ApiSuccess(c, managedProxyPage{Items: items, Total: total, Page: page, PageSize: size})
}

func GetManagedProxy(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	proxy, err := model.GetProxy(c.Request.Context(), id)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	counts, err := model.ManagedProxyAccountCounts(c.Request.Context(), []int{id})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	view, err := proxyView(c.Request.Context(), proxy, counts[id], nil)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func CreateManagedProxy(c *gin.Context) {
	var input model.ProxyInput
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &input) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "create", []int{})
	if !ok {
		return
	}
	rows, err := model.MutateManagedProxies(c.Request.Context(), identity, "create", []int{}, []model.ProxyInput{input},
		proxyActionAudit(c, "create", map[string]any{"count": 1}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	view, err := proxyView(c.Request.Context(), &rows[0], 0, nil)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, view)
}

func UpdateManagedProxy(c *gin.Context) {
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	var input model.ProxyInput
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &input) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "update", []int{id})
	if !ok {
		return
	}
	rows, err := model.MutateManagedProxies(c.Request.Context(), identity, "update", []int{id}, []model.ProxyInput{input},
		proxyActionAudit(c, "update", map[string]any{"id": id}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	counts, err := model.ManagedProxyAccountCounts(c.Request.Context(), []int{id})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	view, err := proxyView(c.Request.Context(), &rows[0], counts[id], nil)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, view)
}

func DeleteManagedProxy(c *gin.Context) {
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	identity, ok := requireProxyProof(c, "delete", []int{id})
	if !ok {
		return
	}
	if _, err := model.MutateManagedProxies(c.Request.Context(), identity, "delete", []int{id}, nil,
		proxyActionAudit(c, "delete", map[string]any{"id": id})); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, 1)
}

func DeleteManagedProxies(c *gin.Context) {
	var request struct {
		IDs []int `json:"ids"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil ||
		len(request.IDs) == 0 || len(request.IDs) > 1000 || slices.ContainsFunc(request.IDs, func(id int) bool { return id <= 0 }) {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	ids := slices.Compact(slices.Sorted(slices.Values(request.IDs)))
	identity, ok := requireProxyProof(c, "batch_delete", ids)
	if !ok {
		return
	}
	if _, err := model.MutateManagedProxies(c.Request.Context(), identity, "batch_delete", ids, nil,
		proxyActionAudit(c, "batch_delete", map[string]any{"count": len(ids)})); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, len(ids))
}

func GetManagedProxyStats(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	proxy, err := model.GetProxy(c.Request.Context(), id)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	stats, err := model.GetManagedProxyAccountStats(c.Request.Context(), id)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	state, err := loadProxyProbeState(c.Request.Context(), []model.Proxy{*proxy})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	var node *model.ProxyNode
	if proxy.NodeId != nil {
		node = state.nodes[*proxy.NodeId]
	}
	_, availability, _ := proxyAvailability(proxy, time.Now().Unix(), state.settings, node)
	var latency *int64
	if proxy.LastLatencyMs != nil {
		value := *proxy.LastLatencyMs
		latency = &value
	}
	common.ApiSuccess(c, gin.H{
		"total_accounts": stats.Total, "active_accounts": stats.Active,
		"availability": availability, "last_latency_ms": latency, "last_checked_at": proxy.LastCheckedAt,
	})
}

func GetManagedProxyAccounts(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	if _, err := model.GetProxy(c.Request.Context(), id); err != nil {
		proxyWriteError(c, err)
		return
	}
	page, size, ok := parseManagedPage(c, 20)
	if !ok {
		return
	}
	proxyID := id
	rows, total, err := model.ListAccounts(c.Request.Context(), model.AccountFilter{ProxyId: &proxyID}, (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	items := make([]*service.AccountView, 0, len(rows))
	for i := range rows {
		view, err := service.AccountManagementView(&rows[i])
		if err != nil {
			proxyWriteError(c, err)
			return
		}
		items = append(items, view)
	}
	common.ApiSuccess(c, managedProxyPage{Items: items, Total: total, Page: page, PageSize: size})
}

func TestManagedProxy(c *gin.Context)         { runManagedProxyProbe(c, false) }
func CheckManagedProxyQuality(c *gin.Context) { runManagedProxyProbe(c, true) }

func runManagedProxyProbe(c *gin.Context, quality bool) {
	id, ok := parseProxyID(c)
	if !ok {
		return
	}
	action := "test"
	if quality {
		action = "quality"
	}
	if _, ok := requireProxyProof(c, action, []int{id}); !ok {
		return
	}
	proxy, err := model.GetProxy(c.Request.Context(), id)
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The proof named a row that no longer exists: the context is stale,
			// not the route. Answer 409 so a missing route stays distinguishable.
			proxyRequestFailure(c, http.StatusConflict, "Proxy configuration changed; reload and try again")
			return
		}
		proxyWriteError(c, err)
		return
	}
	prober := service.ProxyProber{}
	var result any
	var snapshot model.ProxyProbeSnapshot
	if quality {
		qualityResult, err := prober.CheckQuality(c.Request.Context(), proxy)
		if err != nil {
			proxyWriteError(c, err)
			return
		}
		encoded, err := common.Marshal(qualityResult)
		if err != nil {
			proxyWriteError(c, model.ErrProxyStorage)
			return
		}
		status := "pass"
		if qualityResult.FailedCount > 0 {
			status = "fail"
		}
		snapshot = model.ProxyProbeSnapshot{Success: true, ExitIP: qualityResult.ExitIP, Country: qualityResult.Country,
			CountryCode: qualityResult.CountryCode, CheckedAt: qualityResult.CheckedAt, Status: status, Quality: string(encoded)}
		result = qualityResult
	} else {
		probeResult, err := prober.Probe(c.Request.Context(), proxy)
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				proxyWriteError(c, err)
				return
			}
			status := "unavailable"
			var probeErr *service.ProxyProbeError
			if errors.As(err, &probeErr) {
				status = probeErr.Class
			}
			if saveErr := model.SaveProxyProbeResult(c.Request.Context(), proxy,
				model.ProxyProbeSnapshot{CheckedAt: time.Now().Unix(), Status: status}); saveErr != nil {
				proxyWriteError(c, saveErr)
				return
			}
			if auditErr := recordProxyActionAudit(c, action, map[string]any{"proxy_id": id, "success": false, "class": status}); auditErr != nil {
				proxyWriteError(c, auditErr)
				return
			}
			markAuditLogged(c)
			proxyRequestFailure(c, http.StatusBadGateway, "Proxy probe failed")
			return
		}
		snapshot = model.ProxyProbeSnapshot{Success: probeResult.Success, LatencyMs: probeResult.LatencyMs, ExitIP: probeResult.ExitIP,
			Country: probeResult.Country, CountryCode: probeResult.CountryCode, Region: probeResult.Region, City: probeResult.City,
			CheckedAt: probeResult.CheckedAt, Status: "pass"}
		result = probeResult
	}
	if err := model.SaveProxyProbeResult(c.Request.Context(), proxy, snapshot); err != nil {
		proxyWriteError(c, err)
		return
	}
	if err := recordProxyActionAudit(c, action, map[string]any{"proxy_id": id, "success": true}); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

func GetManagedProxySubscriptions(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	page, size, ok := parseManagedPage(c, 100)
	if !ok {
		return
	}
	rows, total, err := model.ListProxySubscriptions(c.Request.Context(), (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		var groups []service.ClashProxyGroup
		if common.UnmarshalJsonStr(rows[i].Groups, &groups) != nil {
			proxyWriteError(c, model.ErrProxyStorage)
			return
		}
		if groups == nil {
			groups = []service.ClashProxyGroup{}
		}
		items = append(items, gin.H{"id": rows[i].Id, "name": rows[i].Name, "source": rows[i].Source,
			"node_count": rows[i].NodeCount, "groups": groups, "last_fetched_at": rows[i].LastFetchedAt})
	}
	common.ApiSuccess(c, managedProxyPage{Items: items, Total: total, Page: page, PageSize: size})
}

func GetManagedProxyNodes(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	subscriptionID, err := strconv.Atoi(c.Param("id"))
	if err != nil || subscriptionID <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	if _, err := model.GetProxySubscription(c.Request.Context(), subscriptionID); err != nil {
		proxyWriteError(c, err)
		return
	}
	page, size, ok := parseManagedPage(c, 100)
	if !ok {
		return
	}
	rows, total, err := model.ListProxyNodes(c.Request.Context(), subscriptionID, (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	items := make([]gin.H, 0, len(rows))
	for i := range rows {
		node := &rows[i]
		configuration, openErr := node.OpenConfig()
		if openErr != nil {
			// Keep pagination stable when one stored envelope is unreadable. No
			// database-derived node fields are safe to display without its secrets.
			items = append(items, unavailableManagedProxyNodeView(node.Id))
			continue
		}
		view := managedProxyNodeView(node, configuration)
		clear(configuration)
		items = append(items, view)
	}
	common.ApiSuccess(c, managedProxyPage{Items: items, Total: total, Page: page, PageSize: size})
}

func proxyConfigSecrets(configuration []byte) ([]string, bool) {
	if common.GetJsonType(common.RawMessage(configuration)) != "object" {
		return nil, false
	}
	var mapping map[string]any
	if common.Unmarshal(configuration, &mapping) != nil || mapping == nil {
		return nil, false
	}
	type configValue struct {
		value     any
		sensitive bool
		key       string
	}
	pending := make([]configValue, 0, len(mapping))
	for key, value := range mapping {
		pending = append(pending, configValue{value: value, sensitive: sensitiveProxyConfigKey(key), key: key})
	}
	secrets := make([]string, 0, 8)
	for len(pending) > 0 {
		last := len(pending) - 1
		entry := pending[last]
		pending = pending[:last]
		switch value := entry.value.(type) {
		case map[string]any:
			for key, nested := range value {
				pending = append(pending, configValue{value: nested, sensitive: entry.sensitive || sensitiveProxyConfigKey(key), key: key})
			}
		case []any:
			for _, nested := range value {
				pending = append(pending, configValue{value: nested, sensitive: entry.sensitive, key: entry.key})
			}
		case string:
			if !entry.sensitive || value == "" {
				continue
			}
			secrets = append(secrets, value)
			key := strings.ToLower(entry.key)
			if strings.Contains(key, "auth") || strings.Contains(key, "header") || strings.Contains(key, "apikey") {
				parts := strings.Fields(value)
				if len(parts) > 1 && slices.Contains([]string{"bearer", "basic", "token"}, strings.ToLower(parts[0])) {
					secrets = append(secrets, parts[1:]...)
				}
			}
		}
	}
	return secrets, true
}

func sensitiveProxyConfigKey(key string) bool {
	key = strings.ToLower(key)
	key = strings.NewReplacer("-", "", "_", "", " ", "").Replace(key)
	for _, fragment := range []string{"password", "passwd", "pwd", "username", "uuid", "token", "secret", "credential", "auth", "private", "key", "headers", "header", "apikey", "accesskey", "clientkey", "url", "uri", "cookie"} {
		if strings.Contains(key, fragment) {
			return true
		}
	}
	return false
}

// redactProxySecrets replaces longer secrets first so one value cannot leave a
// suffix of a longer credential behind.
func redactProxySecrets(value string, secrets []string) string {
	if value == "" || len(secrets) == 0 {
		return value
	}
	ordered := slices.Clone(secrets)
	slices.SortFunc(ordered, func(left, right string) int {
		if len(left) != len(right) {
			return len(right) - len(left)
		}
		return strings.Compare(left, right)
	})
	for _, secret := range ordered {
		if secret != "" {
			value = strings.ReplaceAll(value, secret, "[redacted]")
		}
	}
	return value
}

func GetManagedMihomoSettings(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	settings, err := model.GetProxyMihomoSettings(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	common.ApiSuccess(c, settings)
}

func UpdateManagedMihomoSettings(c *gin.Context) {
	var input model.ProxyMihomoSettingsInput
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &input) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "mihomo_settings", []int{})
	if !ok {
		return
	}
	settings, err := model.UpdateProxyMihomoSettingsWithAudit(c.Request.Context(), identity, input, func(settings *model.ProxyMihomoSettings) model.AuditEventDraft {
		return proxyActionAudit(c, "mihomo_settings", map[string]any{"secret_configured": settings.SecretConfigured})
	})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, settings)
}

func SetManagedProxyNodeEnabled(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8<<10), &request) != nil || request.Enabled == nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "node_enable", []int{id})
	if !ok {
		return
	}
	node, err := model.GetProxyNode(c.Request.Context(), id)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	if *request.Enabled {
		configuration, openErr := node.OpenConfig()
		if openErr != nil {
			proxyRequestFailure(c, http.StatusConflict, "Stored proxy configuration is unavailable")
			return
		}
		_, valid := proxyConfigSecrets(configuration)
		clear(configuration)
		if !valid {
			proxyRequestFailure(c, http.StatusConflict, "Stored proxy configuration is unavailable")
			return
		}
	}
	enabled := *request.Enabled
	node, err = model.SetProxyNodeEnabledWithAudit(c.Request.Context(), identity, id, enabled, func(*model.ProxyNode) model.AuditEventDraft {
		return proxyActionAudit(c, "node_enable", map[string]any{"node_id": id, "enabled": enabled})
	})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	configuration, openErr := node.OpenConfig()
	view := unavailableManagedProxyNodeView(node.Id)
	if openErr == nil {
		view = managedProxyNodeView(node, configuration)
		clear(configuration)
	}
	markAuditLogged(c)
	common.ApiSuccess(c, view)
}

// managedProxyNodeView returns a scrubbed summary, never the sealed node config.
func managedProxyNodeView(node *model.ProxyNode, configuration []byte) gin.H {
	secrets, ok := proxyConfigSecrets(configuration)
	if !ok {
		return unavailableManagedProxyNodeView(node.Id)
	}
	return gin.H{"id": node.Id, "name": redactProxySecrets(node.Name, secrets),
		"type": redactProxySecrets(node.Type, secrets), "server": redactProxySecrets(node.Server, secrets), "port": node.Port,
		"supported": node.Supported, "unsupported_reason": redactProxySecrets(node.UnsupportedReason, secrets), "enabled": node.Enabled,
		"sync_status": redactProxySecrets(node.SyncStatus, secrets), "sync_error": redactProxySecrets(node.SyncError, secrets), "listener_port": node.ListenerPort}
}

func unavailableManagedProxyNodeView(id int) gin.H {
	return gin.H{"id": id, "name": "Unavailable", "type": "", "server": "", "port": 0,
		"supported": false, "unsupported_reason": "Configuration unavailable", "enabled": false,
		"sync_status": "failed", "sync_error": "unavailable", "listener_port": nil}
}

func SyncManagedMihomo(c *gin.Context) {
	identity, ok := requireProxyProof(c, "mihomo_sync", []int{})
	if !ok {
		return
	}
	var applied int
	var enabled bool
	result, err := (service.MihomoClient{}).SyncWithAudit(c.Request.Context(), identity,
		func(status string) model.AuditEventDraft {
			return proxyActionAudit(c, "mihomo_sync", map[string]any{"enabled": true, "applied": applied, "status": status})
		},
		func(string) {
			enabled = true
		})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	_ = enabled
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

// BatchCreateManagedProxies accepts one proxy URL per line. Every line is
// validated before any row is written, and one durable audit event covers the
// whole batch, so a failure cannot leave half the list created.
func BatchCreateManagedProxies(c *gin.Context) {
	var request struct {
		Data string `json:"data"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBatchBodyLim), &request) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	inputs, skipped, err := parseManagedProxyLines(request.Data)
	if err != nil || len(inputs) == 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "batch_create", []int{})
	if !ok {
		return
	}
	rows, err := model.MutateManagedProxies(c.Request.Context(), identity, "batch_create", []int{}, inputs,
		proxyActionAudit(c, "batch_create", map[string]any{"count": len(inputs)}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"created": len(rows), "skipped": skipped})
}

func parseManagedProxyLines(raw string) ([]model.ProxyInput, int, error) {
	if raw == "" || len(raw) > managedProxyBatchLimit {
		return nil, 0, model.ErrProxyInvalid
	}
	inputs := make([]model.ProxyInput, 0)
	skipped := 0
	seen := make(map[string]bool)
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parsed, err := common.ParseProxyURLStrict(line)
		if err != nil || parsed == nil || parsed.Port() == "" {
			return nil, 0, model.ErrProxyInvalid
		}
		port, err := strconv.Atoi(parsed.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, 0, model.ErrProxyInvalid
		}
		username, password := "", ""
		if parsed.User != nil {
			username = parsed.User.Username()
			password, _ = parsed.User.Password()
		}
		key := fmt.Sprintf("%s|%s|%d|%s|%s", parsed.Scheme, parsed.Hostname(), port, username, password)
		if seen[key] {
			skipped++
			continue
		}
		seen[key] = true
		inputs = append(inputs, model.ProxyInput{
			Name:     common.GetPointer(managedProxyName(parsed.Scheme, parsed.Hostname(), port, username, password)),
			Protocol: common.GetPointer(parsed.Scheme),
			Host:     common.GetPointer(parsed.Hostname()),
			Port:     common.GetPointer(port),
			Username: common.GetPointer(username),
			Password: common.GetPointer(password),
		})
	}
	if len(inputs) > 1000 {
		return nil, 0, model.ErrProxyInvalid
	}
	return inputs, skipped, nil
}

// A generated name must not embed the credential and must stay stable for the
// same connection tuple, so re-adding a proxy keeps the same display identity.
func managedProxyName(protocol, host string, port int, username, password string) string {
	digest := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%s", protocol, host, port, username, password)))
	return "Proxy " + hex.EncodeToString(digest[:8])
}

func ImportManagedProxies(c *gin.Context) {
	var payload service.ProxyDataPayload
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyImportBodyLim), &payload) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	if payload.Proxies == nil || payload.Accounts == nil || len(payload.Accounts) != 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	identity, ok := requireProxyProof(c, "import", []int{})
	if !ok {
		return
	}
	result, err := service.ImportManagedProxyData(c.Request.Context(), payload, identity,
		proxyActionAudit(c, "import", map[string]any{"proxy_count": len(payload.Proxies)}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}

func ExportManagedProxies(c *gin.Context) {
	var request struct {
		IDs []int `json:"ids"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil ||
		len(request.IDs) == 0 || len(request.IDs) > 1000 || slices.ContainsFunc(request.IDs, func(id int) bool { return id <= 0 }) {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	ids := slices.Compact(slices.Sorted(slices.Values(request.IDs)))
	if _, ok := requireProxyProof(c, "export", ids); !ok {
		return
	}
	payload, err := service.ExportManagedProxyData(c.Request.Context(), ids)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	if err := recordProxyActionAudit(c, "export", map[string]any{"count": len(ids)}); err != nil {
		proxyWriteError(c, err)
		return
	}
	encoded, err := common.Marshal(payload)
	if err != nil {
		proxyWriteError(c, model.ErrProxyStorage)
		return
	}
	markAuditLogged(c)
	c.Header("Content-Disposition", `attachment; filename="proxies.json"`)
	c.Data(http.StatusOK, "application/json; charset=utf-8", encoded)
}

// clashSubscriptionRequest decodes the console body. `data` stays a string here
// because encoding/json would require base64 for a []byte field.
type clashSubscriptionRequest struct {
	Name           string `json:"name"`
	Source         string `json:"source"`
	URL            string `json:"url"`
	Data           string `json:"data"`
	SubscriptionID int    `json:"subscription_id"`
}

func ImportManagedClash(c *gin.Context) {
	var request clashSubscriptionRequest
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedClashBodyLimit), &request) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	if len(request.Data) > managedClashRequestLimit {
		proxyRequestFailure(c, http.StatusRequestEntityTooLarge, "Invalid proxy data")
		return
	}
	ids := []int{}
	if request.SubscriptionID > 0 {
		ids = append(ids, request.SubscriptionID)
	}
	identity, ok := requireProxyProof(c, "subscription_import", ids)
	if !ok {
		return
	}
	result, err := service.ImportClashSubscriptionWithAudit(c.Request.Context(), identity, service.ClashSubscriptionImport{
		SubscriptionID: request.SubscriptionID, Name: request.Name, Source: request.Source,
		URL: request.URL, Data: []byte(request.Data),
	}, func(result *service.ClashImportResult) model.AuditEventDraft {
		return proxyActionAudit(c, "subscription_import", map[string]any{"subscription_id": result.SubscriptionID,
			"created": result.Created, "updated": result.Updated, "unsupported": len(result.Unsupported)})
	})
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, result)
}
