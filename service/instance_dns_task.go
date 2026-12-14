package service

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

type instanceDNSHandler struct{}

func (instanceDNSHandler) Type() string            { return InstanceDNSTaskType }
func (instanceDNSHandler) Interval() time.Duration { return time.Minute }
func (instanceDNSHandler) NewPayload() any         { return nil }
func (instanceDNSHandler) Enabled() bool {
	return common.IsMasterNode && instanceRotationEnabled.Load()
}
func (instanceDNSHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	settings, states, err := model.InstanceDNSOverview(ctx)
	if err == nil && settings.Enabled && settings.RetryAfter <= common.GetTimestamp() {
		cycle := instanceDNSCycle{cloudflareDNS: newCloudflareDNS(settings), lease: model.InstanceDNSLease{TaskID: task.TaskID, RunnerID: runnerID, Revision: settings.Revision}, states: states}
		err = cycle.run(ctx, common.GetTimestamp(), probeInstance)
	}
	if err != nil {
		failSystemTask(task, runnerID, errCloudflare)
		return
	}
	if err := model.FinishSystemTask(task.TaskID, runnerID, model.SystemTaskStatusSucceeded, nil, ""); err != nil {
		logSystemTaskLockError(ctx, task, err)
	}
}

type instanceDNSCycle struct {
	*cloudflareDNS
	lease  model.InstanceDNSLease
	states map[string]model.InstanceDNSState
	remote map[string]cloudflareRecord
}

type instanceProbe func(context.Context, model.InstanceDNSSettings, string, string, string) string

// An unknown address, duplicate IP or mismatched identity freezes automatic
// removal. A missing heartbeat for a managed record is a real failed check.
func observeInstance(state *model.InstanceDNSState, ip, boot, health string, now int64) {
	if health != "stale" && (ip != state.ObservedIP || boot != state.BootID) {
		state.ObservedIP, state.BootID = ip, boot
		state.Successes, state.Failures = 0, 0
	}
	state.Health = health
	// An immediate retry must break the opposite streak without counting a
	// second observation of the same outcome inside the one-minute window.
	recent := now-state.LastCheck < 60
	switch health {
	case "healthy":
		state.Failures = 0
		if recent && state.Successes > 0 {
			return
		}
		state.Successes = min(state.Successes+1, 2)
	case "stale", "unreachable", "unhealthy", "tls_failed":
		state.Successes = 0
		if recent && state.Failures > 0 {
			return
		}
		state.Failures = min(state.Failures+1, 3)
	default:
		state.Successes, state.Failures = 0, 0
	}
	state.LastCheck = now
}

func (cycle *instanceDNSCycle) checkNodes(ctx context.Context, now int64, probe instanceProbe) error {
	instances, err := model.ListSystemInstances()
	if err != nil {
		return err
	}
	type observation struct{ node, ip, boot, status string }
	samples := make([]observation, 0, len(instances))
	counts := map[string]int{}
	seen := map[string]bool{}
	for _, instance := range instances {
		var info SystemInstanceInfo
		sample := observation{node: instance.NodeName}
		seen[sample.node] = true
		switch {
		case now-instance.LastSeenAt > model.SystemInstanceStaleAfterSeconds:
			sample.status = "stale"
		case common.UnmarshalJsonStr(instance.Info, &info) != nil:
			sample.status = "unknown"
		case !publicIPv4(info.Host.IP) || info.BootID == "":
			sample.status = "unconfigured"
		default:
			sample.ip, sample.boot = info.Host.IP, info.BootID
			counts[sample.ip]++
		}
		samples = append(samples, sample)
	}
	for node, state := range cycle.states {
		if !seen[node] && (state.RecordID != "" || state.PendingID != "" || state.RetiredID != "") {
			samples = append(samples, observation{node: node, status: "stale"})
		}
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 4)
	for i := range samples {
		sample := &samples[i]
		if sample.status != "" {
			continue
		}
		if counts[sample.ip] > 1 {
			sample.status = "duplicate"
			continue
		}
		if ctx.Err() != nil {
			break
		}
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			sample.status = probe(ctx, cycle.settings, sample.node, sample.boot, sample.ip)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, sample := range samples {
		state := cycle.states[sample.node]
		if state.NodeName == "" {
			state = model.InstanceDNSState{NodeName: sample.node, BindingID: cycle.settings.BindingID, DNS: "pending"}
		}
		observeInstance(&state, sample.ip, sample.boot, sample.status, now)
		if err := cycle.lease.Commit(ctx, &state, nil, 0); err != nil {
			return err
		}
		cycle.states[sample.node] = state
	}
	return nil
}

func (cycle *instanceDNSCycle) run(ctx context.Context, now int64, probe instanceProbe) error {
	if err := cycle.checkNodes(ctx, now, probe); err != nil {
		return err
	}
	var err error
	cycle.remote, err = cycle.records(ctx)
	if err != nil {
		if cycle.retryAfter > 0 {
			if saveErr := cycle.lease.Commit(ctx, nil, nil, cycle.retryAfter); saveErr != nil {
				return saveErr
			}
		}
		return err
	}
	// Reconcile uncertain replies before planning any additional changes.
	for node, row := range cycle.states {
		if row.PendingID != "" {
			if err := cycle.reconcile(ctx, &row); err != nil {
				return err
			}
			cycle.states[node] = row
		}
	}
	for node, row := range cycle.states {
		if row.RecordID != "" {
			if _, found := cycle.remote[row.RecordID]; !found {
				row.RecordID, row.ManagedIP, row.Marker = "", "", ""
			} else if !cycle.owns(row.RecordID, row.ManagedIP, row.Marker) {
				row.DNS = "conflict"
				if err := cycle.store(ctx, &row); err != nil {
					return err
				}
				continue
			}
		}
		switch {
		case row.RecordID != "" && row.ManagedIP == row.ObservedIP:
			row.DNS = "pending"
			if !row.ManualOut && row.Health == "healthy" && row.Successes >= 2 {
				row.DNS = "active"
			}
		case !row.ManualOut && row.Health == "healthy" && row.Successes >= 2 && row.RetiredID == "":
			if cycle.hasAddress(row.ObservedIP) {
				row.DNS = "conflict"
				break
			}
			if err := cycle.mutate(ctx, &row, "create", "", row.ObservedIP); err != nil {
				return err
			}
			cycle.states[node] = row
			continue
		case row.ManualOut && row.RecordID == "":
			row.DNS = "removed"
		default:
			row.DNS = "pending"
		}
		if err := cycle.store(ctx, &row); err != nil {
			return err
		}
	}
	for _, row := range cycle.states {
		if row.RetiredID != "" {
			if err := cycle.remove(ctx, &row, row.RetiredID, row.RetiredIP, row.RetiredMarker); err != nil {
				return err
			}
		}
		if row.RecordID != "" && (row.ManualOut || row.Failures >= 3 && (row.ObservedIP == row.ManagedIP || row.Health == "stale")) {
			if err := cycle.remove(ctx, &row, row.RecordID, row.ManagedIP, row.Marker); err != nil {
				return err
			}
		}
	}
	return nil
}

func (cycle *instanceDNSCycle) store(ctx context.Context, row *model.InstanceDNSState) error {
	if err := cycle.lease.Commit(ctx, row, nil, 0); err != nil {
		return err
	}
	cycle.states[row.NodeName] = *row
	return nil
}
func (cycle *instanceDNSCycle) owns(id, ip, marker string) bool {
	record, ok := cycle.remote[id]
	return ok && id != "" && marker != "" && record.ID == id && record.Type == "A" && record.Name == cycle.settings.RecordName && record.Proxied && record.Content == ip && record.Comment == marker
}
func (cycle *instanceDNSCycle) hasAddress(ip string) bool {
	for _, record := range cycle.remote {
		if record.Content == ip {
			return true
		}
	}
	return false
}
func (cycle *instanceDNSCycle) hasHealthyAlternative(id string) bool {
	for _, other := range cycle.states {
		if other.RecordID != id && !other.ManualOut && other.Health == "healthy" && other.Successes >= 2 && other.ObservedIP == other.ManagedIP && cycle.owns(other.RecordID, other.ManagedIP, other.Marker) {
			return true
		}
	}
	return false
}
func (cycle *instanceDNSCycle) remove(ctx context.Context, row *model.InstanceDNSState, id, ip, marker string) error {
	records, err := cycle.records(ctx)
	if err != nil {
		if cycle.retryAfter > 0 {
			_ = cycle.lease.Commit(ctx, nil, nil, cycle.retryAfter)
		}
		return err
	}
	cycle.remote = records
	if _, found := records[id]; !found && id == row.RetiredID {
		row.RetiredID, row.RetiredIP, row.RetiredMarker = "", "", ""
		return cycle.store(ctx, row)
	}
	if !cycle.owns(id, ip, marker) {
		row.DNS = "conflict"
		return cycle.store(ctx, row)
	}
	if !cycle.hasHealthyAlternative(id) {
		row.DNS = "last_healthy"
		return cycle.store(ctx, row)
	}
	if err := cycle.mutate(ctx, row, "delete", id, ip); err != nil {
		return err
	}
	cycle.states[row.NodeName] = *row
	return nil
}

func (cycle *instanceDNSCycle) mutate(ctx context.Context, row *model.InstanceDNSState, action, id, ip string) error {
	row.PendingID, row.PendingAction, row.PendingIP, row.PendingRecord = rand.Text(), action, ip, id
	row.DNS = "pending"
	if err := cycle.store(ctx, row); err != nil {
		return err
	}
	var result struct {
		Success bool             `json:"success"`
		Result  cloudflareRecord `json:"result"`
	}
	var err error
	if action == "create" {
		record := cloudflareRecord{Type: "A", Name: cycle.settings.RecordName, Content: ip, Proxied: true, TTL: 1, Comment: "new-api:" + row.PendingID}
		body, encodeErr := common.Marshal(record)
		if encodeErr != nil {
			return encodeErr
		}
		err = cycle.request(ctx, http.MethodPost, "", body, &result)
		if err == nil && result.Success {
			if result.Result.ID == "" || result.Result.Comment != record.Comment {
				err = errCloudflare
			} else {
				cycle.remote[result.Result.ID] = result.Result
			}
		}
	} else {
		err = cycle.request(ctx, http.MethodDelete, "/"+url.PathEscape(id), nil, &result)
		if err == nil && result.Success && result.Result.ID == id {
			delete(cycle.remote, id)
		} else if err == nil && result.Success {
			// An empty or mismatched receipt cannot establish the outcome.
			// Reconcile against a fresh inventory, never the pre-write list.
			cycle.remote, err = cycle.records(ctx)
			if _, present := cycle.remote[id]; present {
				err = errCloudflare
			}
		}
	}
	if err != nil || !result.Success {
		// Keep the operation marker until the next full read. A timeout can
		// occur after the provider has already committed the requested change.
		row.DNS = "error"
		draft := cycle.operationAudit(*row, *row, "uncertain")
		if saveErr := cycle.lease.Commit(ctx, row, &draft, cycle.retryAfter); saveErr != nil {
			return saveErr
		}
		return errCloudflare
	}
	return cycle.reconcile(ctx, row)
}

func (cycle *instanceDNSCycle) operationAudit(row, after model.InstanceDNSState, outcome string) model.AuditEventDraft {
	success := outcome == "applied"
	status := http.StatusOK
	if !success {
		status = http.StatusBadGateway
	}
	recordID := row.PendingRecord
	if row.PendingAction == "create" && success {
		recordID = after.RecordID
	}
	params, _ := common.Marshal(map[string]any{
		"operation_id": row.PendingID, "node_name": row.NodeName,
		"zone_id": cycle.settings.ZoneID, "record_name": cycle.settings.RecordName, "record_id": recordID,
		"previous_ip": row.ManagedIP, "target_ip": row.PendingIP, "remaining_ip": after.ManagedIP,
		"manual_out": row.ManualOut, "health": row.Health, "outcome": outcome,
	})
	draft := model.AuditEventDraft{EventId: common.NewRequestId(), Category: model.AuditCategoryOperation, Action: "instance_dns." + row.PendingAction, AuthMethod: "system", RequestId: row.PendingID, ParamsJson: string(params), Success: success, Status: status, Content: "Cloudflare DNS " + row.PendingAction + " " + outcome}
	if row.ManualOut {
		draft.ActorUserId = row.ManualActor
	}
	return draft
}

func (cycle *instanceDNSCycle) reconcile(ctx context.Context, row *model.InstanceDNSState) error {
	before := *row
	applied := false
	switch row.PendingAction {
	case "create":
		marker := "new-api:" + row.PendingID
		for id, record := range cycle.remote {
			if record.Comment != marker {
				continue
			}
			if applied || !cycle.owns(id, row.PendingIP, marker) {
				return errCloudflare
			}
			row.RetiredID, row.RetiredIP, row.RetiredMarker = row.RecordID, row.ManagedIP, row.Marker
			row.RecordID, row.ManagedIP, row.Marker = id, row.PendingIP, marker
			row.DNS = "active"
			applied = true
		}
	case "delete":
		if _, found := cycle.remote[row.PendingRecord]; !found {
			if row.RecordID == row.PendingRecord {
				row.RecordID, row.ManagedIP, row.Marker = "", "", ""
				row.DNS = "removed"
			} else if row.RetiredID == row.PendingRecord {
				row.RetiredID, row.RetiredIP, row.RetiredMarker = "", "", ""
				row.DNS = "active"
			} else {
				return errCloudflare
			}
			applied = true
		}
	default:
		return errCloudflare
	}
	outcome := "applied"
	if !applied {
		row.DNS = "error"
		outcome = "not_applied"
	}
	draft := cycle.operationAudit(before, *row, outcome)
	row.PendingID, row.PendingAction, row.PendingIP, row.PendingRecord = "", "", "", ""
	return cycle.lease.Commit(ctx, row, &draft, 0)
}
