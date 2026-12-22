package controller

import (
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

type egressPage struct {
	Items    any   `json:"items"`
	Total    int64 `json:"total"`
	Page     int   `json:"page"`
	PageSize int   `json:"page_size"`
}

type egressEndpointView struct {
	ID                string   `json:"id"`
	Kind              string   `json:"kind"`
	SourceKey         string   `json:"source_key"`
	Name              string   `json:"name"`
	GroupIDs          []string `json:"group_ids"`
	Enabled           bool     `json:"enabled"`
	Online            bool     `json:"online"`
	Eligible          bool     `json:"eligible"`
	UnavailableReason string   `json:"unavailable_reason"`
	RelayURL          string   `json:"relay_url"`
	ExitIP            *string  `json:"exit_ip"`
	Region            *string  `json:"region"`
	LatencyMs         *int64   `json:"latency_ms"`
	CheckedAt         *int64   `json:"checked_at"`
	LastCheckedAt     *int64   `json:"last_checked_at"`
	LastSuccessAt     *int64   `json:"last_success_at"`
	ProbeState        string   `json:"probe_state"`
	FailureReason     string   `json:"failure_reason"`
	FailureDetail     string   `json:"failure_detail"`
	ObservedBy        string   `json:"observed_by"`
	IsLocal           bool     `json:"is_local"`
	InstanceOnline    bool     `json:"instance_online"`
	BoundChannelCount int64    `json:"bound_channel_count"`
}

type egressGroupResponse struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Description       string   `json:"description"`
	Enabled           bool     `json:"enabled"`
	Revision          int64    `json:"revision"`
	EndpointIDs       []string `json:"endpoint_ids"`
	EligibleCount     int      `json:"eligible_count"`
	BoundChannelCount int64    `json:"bound_channel_count"`
}

type egressGroupMutationRequest struct {
	ExpectedRevision int64     `json:"expected_revision"`
	Name             *string   `json:"name"`
	Description      *string   `json:"description"`
	Enabled          *bool     `json:"enabled"`
	EndpointIDs      *[]string `json:"endpoint_ids"`
}

func parseEgressEndpointIDs(raw *[]string) (*[]int, error) {
	if raw == nil {
		return nil, nil
	}
	if len(*raw) > 1000 {
		return nil, model.ErrEgressInvalid
	}
	ids := make([]int, 0, len(*raw))
	for _, value := range *raw {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed <= 0 || strconv.FormatInt(parsed, 10) != value || int64(int(parsed)) != parsed {
			return nil, model.ErrEgressInvalid
		}
		ids = append(ids, int(parsed))
	}
	return &ids, nil
}

type egressRuntime struct {
	Online         bool
	Eligible       bool
	Reason         string
	RelayURL       string
	ExitIP         *string
	Region         *string
	LatencyMs      *int64
	CheckedAt      *int64
	LastCheckedAt  *int64
	LastSuccessAt  *int64
	State          string
	FailureReason  string
	FailureDetail  string
	ObservedBy     string
	IsLocal        bool
	InstanceOnline bool
}

func (runtime *egressRuntime) applyProbe(observation service.NodeEgressProbeObservation) {
	runtime.Eligible, runtime.Reason = observation.Eligible, observation.Reason
	runtime.LatencyMs, runtime.CheckedAt = observation.LatencyMs, observation.CheckedAt
	runtime.LastCheckedAt, runtime.LastSuccessAt = observation.CheckedAt, observation.LastSuccessAt
	runtime.State, runtime.FailureReason, runtime.FailureDetail = observation.State, observation.FailureReason, observation.FailureDetail
	runtime.ObservedBy = observation.ObservedBy
	if runtime.State == "" {
		runtime.State = service.NodeEgressProbeStateUnknown
	}
}

func parseEgressGroupID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return 0, false
	}
	return id, true
}

func parseEgressEndpointID(c *gin.Context) (int, bool) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return 0, false
	}
	return id, true
}

func egressRuntimeByNode(instances []*model.SystemInstance, now int64) map[string]egressRuntime {
	result := make(map[string]egressRuntime, len(instances))
	localNodeName := common.GetNodeIdentity().Name
	for _, instance := range instances {
		if instance == nil {
			continue
		}
		runtime := egressRuntime{Reason: "unknown", State: service.NodeEgressProbeStateUnknown}
		runtime.Online = instance.LastSeenAt > 0 && now >= instance.LastSeenAt && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
		runtime.IsLocal = instance.NodeName == localNodeName
		runtime.InstanceOnline = instance.LastSeenAt > 0 && instance.LastSeenAt <= now+service.NodeEgressClockSkewSeconds && now-instance.LastSeenAt <= model.SystemInstanceStaleAfterSeconds
		domainOrigin := service.NodeRelayDomain(instance.NodeName)
		if domainOrigin != "" {
			runtime.RelayURL = domainOrigin
			domainInfo := &service.SystemInstanceEgressInfo{RelayURL: domainOrigin, Ready: true, ProtocolVersion: service.NodeEgressProtocolVersion}
			observation := service.NodeEgressProbeState(instance, domainInfo, now)
			runtime.applyProbe(observation)
		} else {
			var info service.SystemInstanceInfo
			if instance.Info != "" && common.UnmarshalJsonStr(instance.Info, &info) == nil && info.Egress != nil {
				origin, err := service.NodeRelayOrigin(info.Egress.RelayURL)
				if err == nil {
					runtime.RelayURL = origin
					if info.Egress.Ready && info.Egress.ProtocolVersion == service.NodeEgressProtocolVersion {
						runtime.applyProbe(service.NodeEgressProbeState(instance, info.Egress, now))
					} else {
						runtime.Reason = "not_configured"
					}
				} else {
					runtime.Reason = "not_configured"
				}
			}
		}
		if !runtime.Online {
			runtime.Eligible, runtime.Reason = false, "stale"
		} else if runtime.RelayURL == "" {
			if instance.NodeName == localNodeName && service.IsLocalNodeSelfEligible(instances, localNodeName, now) {
				runtime.Eligible, runtime.Reason = true, ""
			} else {
				runtime.Eligible, runtime.Reason = false, "missing_relay_url"
			}
		}
		if runtime.State == "" && runtime.IsLocal && runtime.RelayURL == "" {
			// The local background round records its Redis self check under an
			// empty relay address; show that record instead of an empty row.
			runtime.applyProbe(service.NodeEgressProbeState(instance, &service.SystemInstanceEgressInfo{}, now))
		}
		if runtime.Reason != "" {
			runtime.State = service.NodeEgressProbeStateUnknown
			if runtime.Eligible {
				runtime.State = service.NodeEgressProbeStateOnline
			}
		}
		result[instance.NodeName] = runtime
	}
	return result
}

func egressEndpointViewFor(endpoint model.EgressEndpoint, runtimeByNode map[string]egressRuntime, bound int64, groupIDs []int) egressEndpointView {
	runtime := egressRuntime{Reason: "unknown"}
	if endpoint.Kind == model.EgressEndpointKindClusterNode {
		if observed, exists := runtimeByNode[endpoint.SourceKey]; exists {
			runtime = observed
		}
	}
	if !endpoint.Enabled {
		runtime.Eligible = false
		runtime.Reason = "disabled"
	}
	groupIDStrings := make([]string, 0, len(groupIDs))
	for _, groupID := range groupIDs {
		groupIDStrings = append(groupIDStrings, strconv.Itoa(groupID))
	}
	return egressEndpointView{
		ID: strconv.Itoa(endpoint.Id), Kind: endpoint.Kind, SourceKey: endpoint.SourceKey, Name: endpoint.SourceKey,
		GroupIDs: groupIDStrings, Enabled: endpoint.Enabled, Online: runtime.Online, Eligible: endpoint.Enabled && runtime.Eligible,
		UnavailableReason: runtime.Reason, RelayURL: runtime.RelayURL, ExitIP: runtime.ExitIP, Region: runtime.Region,
		LatencyMs: runtime.LatencyMs, CheckedAt: runtime.CheckedAt, LastCheckedAt: runtime.LastCheckedAt, LastSuccessAt: runtime.LastSuccessAt,
		ProbeState: runtime.State, FailureReason: runtime.FailureReason, FailureDetail: runtime.FailureDetail,
		ObservedBy: runtime.ObservedBy, IsLocal: runtime.IsLocal, InstanceOnline: runtime.InstanceOnline,
		BoundChannelCount: bound,
	}
}

func GetEgressEndpoints(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	page, size, ok := parseManagedPage(c, 20)
	if !ok {
		return
	}
	kind := strings.TrimSpace(c.Query("kind"))
	groupID := 0
	if raw := c.Query("group_id"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 {
			proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
			return
		}
		groupID = parsed
	}
	keyword := strings.TrimSpace(c.Query("keyword"))
	endpoints, total, err := model.ListEgressEndpoints(c.Request.Context(), kind, groupID, keyword, (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	bindingCounts, _, err := model.GetEgressBindingCounts(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	runtimeByNode := egressRuntimeByNode(instances, common.GetTimestamp())
	instanceOrder := make(map[string]int, len(instances))
	for index, instance := range instances {
		if instance != nil {
			instanceOrder[instance.NodeName] = index
		}
	}
	slices.SortStableFunc(endpoints, func(left, right model.EgressEndpoint) int {
		leftOrder, leftInstance := instanceOrder[left.SourceKey]
		rightOrder, rightInstance := instanceOrder[right.SourceKey]
		if leftInstance == rightInstance {
			return left.Id - right.Id
		}
		if !leftInstance {
			return 1
		}
		if !rightInstance {
			return -1
		}
		return leftOrder - rightOrder
	})
	items := make([]egressEndpointView, 0, len(endpoints))
	for i := range endpoints {
		groupIDs, err := model.EgressEndpointGroupIDs(c.Request.Context(), endpoints[i].Id)
		if err != nil {
			proxyWriteError(c, err)
			return
		}
		items = append(items, egressEndpointViewFor(endpoints[i], runtimeByNode, bindingCounts.Endpoint[endpoints[i].Id], groupIDs))
	}
	common.ApiSuccess(c, egressPage{Items: items, Total: total, Page: page, PageSize: size})
}

func buildEgressGroupResponse(c *gin.Context, group model.EgressGroup, runtimeByNode map[string]egressRuntime, bindingCounts model.EgressBindingCountSnapshot) (*egressGroupResponse, error) {
	endpointIDs, err := model.EgressGroupEndpointIDs(c.Request.Context(), group.Id)
	if err != nil {
		return nil, err
	}
	view := &egressGroupResponse{ID: strconv.Itoa(group.Id), Name: group.Name, Description: group.Description, Enabled: group.Enabled,
		Revision: group.Revision, EndpointIDs: make([]string, 0, len(endpointIDs)), BoundChannelCount: bindingCounts.Group[group.Id]}
	for _, endpointID := range endpointIDs {
		view.EndpointIDs = append(view.EndpointIDs, strconv.Itoa(endpointID))
		endpoint, err := model.GetEgressEndpoint(c.Request.Context(), endpointID)
		if err != nil {
			return nil, err
		}
		if endpoint.Kind == model.EgressEndpointKindClusterNode && endpoint.Enabled {
			runtime := runtimeByNode[endpoint.SourceKey]
			if runtime.Eligible {
				view.EligibleCount++
			}
		}
	}
	return view, nil
}

func GetEgressGroups(c *gin.Context) {
	if _, ok := requireProxyBrowserSession(c); !ok {
		return
	}
	page, size, ok := parseManagedPage(c, 20)
	if !ok {
		return
	}
	groups, total, err := model.ListEgressGroups(c.Request.Context(), (page-1)*size, size)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	bindingCounts, _, err := model.GetEgressBindingCounts(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	runtimeByNode := egressRuntimeByNode(instances, common.GetTimestamp())
	items := make([]egressGroupResponse, 0, len(groups))
	for i := range groups {
		view, err := buildEgressGroupResponse(c, groups[i], runtimeByNode, bindingCounts)
		if err != nil {
			proxyWriteError(c, err)
			return
		}
		items = append(items, *view)
	}
	common.ApiSuccess(c, egressPage{Items: items, Total: total, Page: page, PageSize: size})
}

func CreateEgressGroup(c *gin.Context) {
	var request egressGroupMutationRequest
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	endpointIDs, err := parseEgressEndpointIDs(request.EndpointIDs)
	if err != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	identity, ok := requireProxyProof(c, "egress_group_create", nil)
	if !ok {
		return
	}
	group, err := model.CreateEgressGroup(c.Request.Context(), model.EgressGroupInput{
		Name: request.Name, Description: request.Description, Enabled: request.Enabled, EndpointIDs: endpointIDs,
	}, identity, proxyActionAudit(c, "egress_group_create", nil))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	writeEgressGroupResponse(c, *group)
}

func UpdateEgressGroup(c *gin.Context) {
	id, ok := parseEgressGroupID(c)
	if !ok {
		return
	}
	var request egressGroupMutationRequest
	if common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, managedProxyBodyLimit), &request) != nil || request.ExpectedRevision <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	endpointIDs, err := parseEgressEndpointIDs(request.EndpointIDs)
	if err != nil {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	identity, ok := requireProxyProof(c, "egress_group_update", []int{id})
	if !ok {
		return
	}
	group, err := model.UpdateEgressGroup(c.Request.Context(), id, request.ExpectedRevision, model.EgressGroupInput{
		Name: request.Name, Description: request.Description, Enabled: request.Enabled, EndpointIDs: endpointIDs,
	}, identity, proxyActionAudit(c, "egress_group_update", map[string]any{"group_id": id}))
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	writeEgressGroupResponse(c, *group)
}

func DeleteEgressGroup(c *gin.Context) {
	id, ok := parseEgressGroupID(c)
	if !ok {
		return
	}
	revision, err := strconv.ParseInt(c.Query("expected_revision"), 10, 64)
	if err != nil || revision <= 0 {
		proxyRequestFailure(c, http.StatusBadRequest, "Invalid egress data")
		return
	}
	identity, ok := requireProxyProof(c, "egress_group_delete", []int{id})
	if !ok {
		return
	}
	if err := model.DeleteEgressGroup(c.Request.Context(), id, revision, identity, proxyActionAudit(c, "egress_group_delete", map[string]any{"group_id": id})); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"deleted": true})
}

func TestEgressEndpoint(c *gin.Context) {
	id, ok := parseEgressEndpointID(c)
	if !ok {
		return
	}
	if _, ok := requireProxyProof(c, "egress_endpoint_test", []int{id}); !ok {
		return
	}
	endpoint, err := model.GetEgressEndpoint(c.Request.Context(), id)
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	instances, err := model.ListSystemInstances()
	if err != nil {
		proxyWriteError(c, err)
		return
	}
	observation := service.NodeEgressProbeObservation{Reason: "unknown", State: service.NodeEgressProbeStateUnknown}
	if !endpoint.Enabled {
		observation.Reason = "disabled"
	} else if endpoint.Kind == model.EgressEndpointKindClusterNode {
		for _, instance := range instances {
			if instance.NodeName != endpoint.SourceKey {
				continue
			}
			var info service.SystemInstanceInfo
			_ = common.UnmarshalJsonStr(instance.Info, &info)
			if service.NodeRelayDomain(instance.NodeName) == "" && (info.Egress == nil || info.Egress.RelayURL == "") {
				if localObs, ok := service.LocalEgressSelfProbe(instances, instance); ok {
					observation = localObs
					break
				}
			}
			observation = service.ProbeNodeEgress(c.Request.Context(), instance, info.Egress)
			break
		}
	}
	if err := recordProxyActionAudit(c, "egress_endpoint_test", map[string]any{"endpoint_id": id, "success": observation.Eligible, "reason": observation.Reason}); err != nil {
		proxyWriteError(c, err)
		return
	}
	markAuditLogged(c)
	common.ApiSuccess(c, gin.H{"eligible": observation.Eligible, "latency_ms": observation.LatencyMs, "checked_at": observation.CheckedAt, "unavailable_reason": observation.Reason,
		"last_checked_at": observation.CheckedAt, "last_success_at": observation.LastSuccessAt, "probe_state": observation.State,
		"failure_reason": observation.FailureReason, "failure_detail": observation.FailureDetail, "observed_by": observation.ObservedBy})
}

func writeEgressGroupResponse(c *gin.Context, group model.EgressGroup) bool {
	instances, err := model.ListSystemInstances()
	if err != nil {
		proxyWriteError(c, err)
		return false
	}
	bindingCounts, _, err := model.GetEgressBindingCounts(c.Request.Context())
	if err != nil {
		proxyWriteError(c, err)
		return false
	}
	response, err := buildEgressGroupResponse(c, group, egressRuntimeByNode(instances, common.GetTimestamp()), bindingCounts)
	if err != nil {
		proxyWriteError(c, err)
		return false
	}
	common.ApiSuccess(c, response)
	return true
}
