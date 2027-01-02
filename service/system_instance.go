package service

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const systemInstanceReportInterval = 30 * time.Second

var systemInstanceReporterOnce sync.Once

// systemInstanceReportMu orders the heartbeat and the writes after a sync, so
// an older snapshot never lands after a newer one.
var systemInstanceReportMu sync.Mutex

type SystemInstanceInfo struct {
	BootID               string                    `json:"boot_id,omitempty"`
	SchemaVersion        int                       `json:"schema_version"`
	Node                 common.NodeIdentity       `json:"node"`
	Role                 SystemInstanceRoleInfo    `json:"role"`
	Runtime              SystemInstanceRuntimeInfo `json:"runtime"`
	Host                 SystemInstanceHostInfo    `json:"host"`
	Resources            SystemInstanceResources   `json:"resources"`
	Egress               *SystemInstanceEgressInfo `json:"egress,omitempty"`
	Mihomo               *SystemInstanceMihomoInfo `json:"mihomo,omitempty"`
	SecretBoxFingerprint string                    `json:"secret_box_fingerprint,omitempty"`
	// EgressDigestVersion tells senders which forwarding digest this node can
	// verify. Unknown fields are ignored by older nodes, so the field can ship
	// before any receiver handles it; a value of 0 is the legacy exact-revision
	// contract.
	EgressDigestVersion int `json:"egress_digest_version,omitempty"`
	// Sync is what this node has applied of each sync topic.
	Sync  map[string]NodeSyncTopicState `json:"sync,omitempty"`
	Extra map[string]any                `json:"extra,omitempty"`
}

// SystemInstanceEgressInfo publishes only the explicit dedicated relay origin.
// Readiness describes the local receiver; observers must separately probe it.
// Purposes lists the channel request purposes this node can carry as a bound
// egress node; a sender only uses a purpose the target advertises, so a node
// running an older protocol is never sent a control with a new field.
type SystemInstanceEgressInfo struct {
	RelayURL        string   `json:"relay_url"`
	Ready           bool     `json:"ready"`
	ProtocolVersion int      `json:"protocol_version"`
	Purposes        []string `json:"purposes,omitempty"`
}

type SecretBoxNodeStatus struct {
	Mismatched []string `json:"mismatched_nodes"`
	Unreported []string `json:"unreported_nodes"`
}

// GetSecretBoxNodeStatus compares live instance heartbeats with the local
// write-key fingerprint. Stale nodes do not participate in the comparison.
func GetSecretBoxNodeStatus(current string, now int64) (SecretBoxNodeStatus, error) {
	instances, err := model.ListSystemInstances()
	if err != nil {
		return SecretBoxNodeStatus{}, err
	}
	status := SecretBoxNodeStatus{Mismatched: []string{}, Unreported: []string{}}
	for _, instance := range instances {
		if now-instance.LastSeenAt > model.SystemInstanceStaleAfterSeconds {
			continue
		}
		var info struct {
			Fingerprint string `json:"secret_box_fingerprint"`
		}
		if common.UnmarshalJsonStr(instance.Info, &info) != nil || info.Fingerprint == "" {
			status.Unreported = append(status.Unreported, instance.NodeName)
			continue
		}
		if current != "" && info.Fingerprint != current {
			status.Mismatched = append(status.Mismatched, instance.NodeName)
		}
	}
	slices.Sort(status.Mismatched)
	slices.Sort(status.Unreported)
	return status, nil
}

type SystemInstanceRoleInfo struct {
	IsMaster bool `json:"is_master"`
}

type SystemInstanceRuntimeInfo struct {
	Version   string `json:"version"`
	GOOS      string `json:"goos"`
	GOARCH    string `json:"goarch"`
	StartedAt int64  `json:"started_at"`
}

type SystemInstanceHostInfo struct {
	instanceAddress
	Hostname string `json:"hostname"`
}

type SystemInstanceResources struct {
	CPU     SystemInstanceResourceUsage  `json:"cpu"`
	Memory  SystemInstanceResourceUsage  `json:"memory"`
	Storage SystemInstanceStorageMetrics `json:"storage"`
	// Monitoring records whether the CPU/memory monitor was enabled on the
	// sampling node when this record was written. It is a pointer so an older
	// payload that omits the key is distinguishable from an explicit false, and
	// it is never derived from the reading process's own configuration.
	Monitoring *bool `json:"monitoring,omitempty"`
}

// SystemInstanceResourceUsage is one sampled percentage plus whether the
// sampling node actually measured it. Available is additive and optional so
// older payloads (which omit it) still decode; a false/absent Available means
// the percentage carries no meaning and readers must render it as unknown
// rather than as 0% usage.
type SystemInstanceResourceUsage struct {
	UsagePercent float64 `json:"usage_percent"`
	Available    bool    `json:"available"`
}

type SystemInstanceStorageMetrics struct {
	TotalBytes  uint64  `json:"total_bytes"`
	UsedBytes   uint64  `json:"used_bytes"`
	FreeBytes   uint64  `json:"free_bytes"`
	UsedPercent float64 `json:"used_percent"`
	// Available reports whether the disk figures above were measured. Disk is
	// sampled independently of the CPU/memory monitor, so this can be true
	// while CPU and memory are unavailable.
	Available bool `json:"available"`
}

func StartSystemInstanceReporter() {
	systemInstanceReporterOnce.Do(func() {
		gopool.Go(watchInstanceAddress)
		reportSystemInstanceWithLog()
		gopool.Go(func() {
			ticker := time.NewTicker(systemInstanceReportInterval)
			defer ticker.Stop()
			for range ticker.C {
				reportSystemInstanceWithLog()
			}
		})
	})
}

func ReportCurrentSystemInstance() error {
	systemInstanceReportMu.Lock()
	defer systemInstanceReportMu.Unlock()
	identity := common.GetNodeIdentity()
	hostname, hostnameErr := os.Hostname()
	if strings.TrimSpace(identity.Name) == "" {
		if hostnameErr != nil || strings.TrimSpace(hostname) == "" {
			err := fmt.Errorf("system instance node name is empty")
			if hostnameErr != nil {
				err = fmt.Errorf("system instance node name is empty: %w", hostnameErr)
			}
			return model.CreateHeartbeatNodeNameError(err)
		}
		identity.Name = hostname
		identity.Source = common.NodeNameSourceHostname
		identity.ManuallyConfigured = false
		identity.ShouldConfigureManually = true
	}
	systemStatus := common.GetSystemStatus()
	diskInfo := common.GetDiskSpaceInfo()
	var monitoring *bool
	if !systemStatus.SampledAt.IsZero() {
		monitoring = &systemStatus.SampledEnabled
	}
	// Availability comes from the sample itself, never from this process's
	// current configuration: a remote node may run with different settings, and
	// re-enabling a monitor must not turn an old disabled zero sample into a
	// fabricated "0% in use". Legacy payloads omit the flags and fall back to a
	// conservative positive-only reading.
	info := SystemInstanceInfo{
		SchemaVersion: 1,
		Node:          identity,
		Role: SystemInstanceRoleInfo{
			IsMaster: common.IsMasterNode,
		},
		Runtime: SystemInstanceRuntimeInfo{
			Version:   common.Version,
			GOOS:      runtime.GOOS,
			GOARCH:    runtime.GOARCH,
			StartedAt: common.StartTime,
		},
		Host: SystemInstanceHostInfo{
			Hostname: hostname,
		},
		Resources: SystemInstanceResources{
			CPU: SystemInstanceResourceUsage{
				UsagePercent: systemStatus.CPUUsage,
				Available:    systemStatus.CPUValid(),
			},
			Memory: SystemInstanceResourceUsage{
				UsagePercent: systemStatus.MemoryUsage,
				Available:    systemStatus.MemoryValid(),
			},
			Storage: SystemInstanceStorageMetrics{
				TotalBytes:  diskInfo.Total,
				UsedBytes:   diskInfo.Used,
				FreeBytes:   diskInfo.Free,
				UsedPercent: diskInfo.UsedPercent,
				// Disk is sampled independently of the CPU/memory monitor; a
				// successful read of a positive total is the validity condition.
				Available: diskInfo.Total > 0,
			},
			Monitoring: monitoring,
		},
		Egress:              configuredNodeEgress(),
		EgressDigestVersion: NodeEgressDigestVersion,
		Mihomo:              currentSystemInstanceMihomoInfo(),
		Sync:                NodeSyncStates(),
	}
	if keys, err := common.SecretBoxKeyFingerprints(); err == nil {
		info.SecretBoxFingerprint = keys.Current
	}
	// Read the local override on every heartbeat, including before the watcher starts.
	info.Host.instanceAddress = configuredInstanceAddress()
	if info.Host.Source == "" && instanceRotationEnabled.Load() {
		if address := reportedAddress.Load(); address != nil && address.Source != "env" && address.Source != "invalid_override" {
			info.Host.instanceAddress = *address
		}
	}
	if instanceRotationEnabled.Load() && strings.TrimSpace(os.Getenv("SESSION_SECRET")) != "" {
		info.BootID = instanceBootID
	}
	return model.ReportSystemInstanceHeartbeatWithCapabilities(identity.Name, info, common.StartTime, NodeUpdateCapable())
}

func reportSystemInstanceWithLog() {
	// A background report can outlive a test that swapped and then restored a
	// nil model.DB; a panic here would take the whole test process down, so it
	// is contained to a warning.
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.LogWarn(context.Background(), common.LogText("system instance report panicked: %v", recovered))
		}
	}()
	if err := ReportCurrentSystemInstance(); err != nil {
		model.InvalidateUserSessionSigningKeyLease()
		// Name the failing branch only. The wrapped error can carry driver
		// text with the SQL statement and bound values, which never belong in
		// a process log line.
		logger.LogWarn(context.Background(), common.LogText("system instance report failed: %v", model.HeartbeatFailureCause(err)))
		return
	}
	registrationCtx, cancelRegistration := context.WithTimeout(context.Background(), 5*time.Second)
	if err := model.RegisterSystemInstanceEgressEndpoints(registrationCtx); err != nil {
		logger.LogWarn(context.Background(), "egress endpoint registration failed")
	}
	cancelRegistration()
	// A rotation can initially be deferred while an old instance's heartbeat
	// remains live. Retry on this existing schedule once the cluster converges.
	if _, err := model.RevokeStaleUserSessions(common.GetTimestamp()); err != nil {
		logger.LogWarn(context.Background(), common.LogText("session signing-key cleanup failed: %v", model.HeartbeatFailureCause(err)))
	}
}
