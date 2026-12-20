package controller

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type proxyClusterNodeView struct {
	Name    string `json:"name"`
	Domain  string `json:"domain"`
	Online  bool   `json:"online"`
	Status  string `json:"status"`
	Applied int    `json:"applied"`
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
		if instance.NodeName == localNodeName && online {
			status = localStatus.Status
			applied = localStatus.Applied
		} else {
			var info service.SystemInstanceInfo
			if instance.Info != "" && common.UnmarshalJsonStr(instance.Info, &info) == nil && info.Mihomo != nil {
				status = info.Mihomo.Status
				applied = info.Mihomo.Applied
			} else if localEnabled && online {
				status = service.LocalMihomoStatusPending
			}
		}
		if !localEnabled {
			status = service.LocalMihomoStatusDisabled
			applied = 0
		} else if !online {
			status = service.LocalMihomoStatusUnavailable
			applied = 0
		}
		if !slices.Contains([]string{
			service.LocalMihomoStatusDisabled,
			service.LocalMihomoStatusPending,
			service.LocalMihomoStatusReady,
			service.LocalMihomoStatusFailed,
			service.LocalMihomoStatusUnavailable,
		}, status) {
			status = service.LocalMihomoStatusUnavailable
		}
		domain := domains[instance.NodeName]
		domain = strings.TrimPrefix(domain, "https://")
		nodes = append(nodes, proxyClusterNodeView{
			Name:    instance.NodeName,
			Domain:  domain,
			Online:  online,
			Status:  status,
			Applied: max(0, applied),
		})
	}
	slices.SortFunc(nodes, func(a, b proxyClusterNodeView) int { return strings.Compare(a.Name, b.Name) })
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
	identity, ok := requireProxyProof(c, "mihomo_deploy", []int{})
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
	reconcileCtx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Second)
	service.ReconcileLocalMihomoNow(reconcileCtx)
	cancel()
	service.TriggerLocalMihomoReconcile()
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
	identity, ok := requireProxyProof(c, "egress_endpoint_domain", []int{id})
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
