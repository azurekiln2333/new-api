package controller

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type proxyClusterNodeView struct {
	Name     string                      `json:"name"`
	Domain   string                      `json:"domain"`
	Online   bool                        `json:"online"`
	IsMaster bool                        `json:"is_master"`
	IsLocal  bool                        `json:"is_local"`
	Status   string                      `json:"status"`
	Phase    string                      `json:"phase,omitempty"`
	Applied  int                         `json:"applied"`
	Reason   *service.LocalMihomoReason  `json:"reason,omitempty"`
	Skipped  []service.LocalMihomoReason `json:"skipped,omitempty"`
}

type proxyClusterView struct {
	LocalEnabled bool                   `json:"local_enabled"`
	Nodes        []proxyClusterNodeView `json:"nodes"`
}

func buildProxyClusterView(ctx context.Context) (*proxyClusterView, error) {
	localEnabled, err := model.LocalMihomoEnabled(ctx)
	if err != nil {
		return nil, err
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		return nil, err
	}
	domains, err := model.LoadNodeRelayDomains(ctx)
	if err != nil {
		return nil, err
	}
	now := common.GetTimestamp()
	localNodeName := common.GetNodeIdentity().Name
	localStatus := service.CurrentLocalMihomoStatus()
	nodes := make([]proxyClusterNodeView, 0, len(instances))
	for _, instance := range instances {
		if instance == nil || strings.TrimSpace(instance.NodeName) == "" {
			continue
		}
		online := instance.LastSeenAt > 0 && now >= instance.LastSeenAt && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
		status := service.LocalMihomoStatusDisabled
		applied := 0
		phase := ""
		var reason *service.LocalMihomoReason
		var skipped []service.LocalMihomoReason
		deployStartedAt := int64(0)
		isMaster := service.LocalMihomoMasterFrom(instance.Info)
		if instance.NodeName == localNodeName && online {
			status = localStatus.Status
			applied = localStatus.Applied
			phase = localStatus.Phase
			reason = localStatus.Reason
			skipped = localStatus.Skipped
			deployStartedAt = localStatus.DeployStartedAt
		} else {
			var info service.SystemInstanceInfo
			if instance.Info != "" && common.UnmarshalJsonStr(instance.Info, &info) == nil && info.Mihomo != nil {
				status = info.Mihomo.Status
				applied = info.Mihomo.Applied
				phase = info.Mihomo.Phase
				reason = info.Mihomo.Reason
				skipped = info.Mihomo.Skipped
				deployStartedAt = info.Mihomo.DeployStartedAt
			} else if localEnabled && online {
				status = service.LocalMihomoStatusPending
			}
		}
		if !localEnabled {
			status = service.LocalMihomoStatusDisabled
			applied = 0
			phase = ""
			reason = nil
		} else if !online {
			status = service.LocalMihomoStatusUnavailable
			applied = 0
			phase = ""
			reason = nil
		} else if localEnabled && status == service.LocalMihomoStatusPending && reason == nil {
			// An online instance that has not progressed its deployment for a
			// minute is no longer assumed to be working; name it unresponsive
			// so the progress table stops spinning on it. The clock starts at
			// the deployment phase timestamp, not the instance heartbeat.
			if deployStartedAt > 0 && now-deployStartedAt > service.LocalMihomoUnresponsiveAfterSeconds {
				status = service.LocalMihomoStatusUnresponsive
			}
		}
		if !slices.Contains([]string{
			service.LocalMihomoStatusDisabled,
			service.LocalMihomoStatusPending,
			service.LocalMihomoStatusReady,
			service.LocalMihomoStatusFailed,
			service.LocalMihomoStatusUnavailable,
			service.LocalMihomoStatusUnresponsive,
		}, status) {
			status = service.LocalMihomoStatusUnavailable
		}
		if status != service.LocalMihomoStatusFailed {
			reason = nil
		}
		if status != service.LocalMihomoStatusPending {
			phase = ""
		}
		if status != service.LocalMihomoStatusReady {
			applied = 0
			if status != service.LocalMihomoStatusUnresponsive {
				skipped = nil
			}
		}
		domain := domains[instance.NodeName]
		domain = strings.TrimPrefix(domain, "https://")
		nodes = append(nodes, proxyClusterNodeView{
			Name:     instance.NodeName,
			Domain:   domain,
			Online:   online,
			IsMaster: isMaster,
			IsLocal:  instance.NodeName == localNodeName,
			Status:   status,
			Phase:    phase,
			Applied:  max(0, applied),
			Reason:   reason,
			Skipped:  skipped,
		})
	}
	slices.SortFunc(nodes, func(a, b proxyClusterNodeView) int {
		if a.IsMaster != b.IsMaster {
			if a.IsMaster {
				return -1
			}
			return 1
		}
		if a.IsLocal != b.IsLocal {
			if a.IsLocal {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Name, b.Name)
	})
	return &proxyClusterView{LocalEnabled: localEnabled, Nodes: nodes}, nil
}

func GetProxyCluster(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	view, err := buildProxyClusterView(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func SetProxyClusterMihomo(c *gin.Context) {
	var request struct {
		Enabled *bool `json:"enabled"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil || request.Enabled == nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid proxy data")
		return
	}
	// Enabling, disabling and retrying the engine is a routine settings action
	// authorized by the root browser session alone, so a failed instance's
	// Retry never re-triggers step-up verification.
	identity, ok := requireProxyBrowserSession(c)
	if !ok {
		return
	}
	if err := model.SetClusterLocalMihomoEnabled(c.Request.Context(), *request.Enabled, identity,
		proxyActionAudit(c, "mihomo_deploy", map[string]any{"enabled": *request.Enabled})); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	_ = service.PublishNodeEgressRuntimeSnapshot(c.Request.Context())
	// The switch is saved; the local kernel start and the push run in the
	// background so the request returns right away and the dialog can close.
	// Other instances converge through their own reconcilers on the sync topic.
	service.ReconcileLocalMihomoAsync()
	view, err := buildProxyClusterView(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	common.ApiSuccess(c, view)
}

func UpdateEgressEndpointDomain(c *gin.Context) {
	id, ok := parseEgressEndpointID(c)
	if !ok {
		return
	}
	var request struct {
		Domain *string `json:"domain"`
	}
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil || request.Domain == nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	identity, ok := requireProxyBrowserSession(c)
	if !ok {
		return
	}
	normalized, err := model.SetEgressEndpointDomain(c.Request.Context(), id, *request.Domain, identity,
		proxyActionAudit(c, "egress_endpoint_domain", map[string]any{"endpoint_id": id, "configured": strings.TrimSpace(*request.Domain) != ""}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	_ = service.PublishNodeEgressRuntimeSnapshot(c.Request.Context())
	common.ApiSuccess(c, gin.H{"domain": strings.TrimPrefix(normalized, "https://"), "relay_url": normalized})
}
