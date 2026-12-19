package model

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	SystemInstanceStatusOnline = "online"
	SystemInstanceStatusStale  = "stale"

	SystemInstanceStaleAfterSeconds int64 = 90
)

type SystemInstance struct {
	NodeName   string `json:"node_name" gorm:"type:varchar(128);primaryKey"`
	Info       string `json:"info" gorm:"type:text"`
	StartedAt  int64  `json:"started_at" gorm:"bigint;index"`
	LastSeenAt int64  `json:"last_seen_at" gorm:"bigint;index"`
	// UpdateCapable mirrors whether the reporting node has a valid manual updater
	// configured. It is written by Go code on every heartbeat and must not use a
	// GORM boolean default tag.
	UpdateCapable bool  `json:"update_capable" gorm:"not null;default:0"`
	CreatedAt     int64 `json:"created_at" gorm:"bigint;index"`
	UpdatedAt     int64 `json:"updated_at" gorm:"bigint;index"`

	// SessionSigningKey and its timestamp are written only by the durable auth heartbeat.
	SessionSigningKey            string `json:"-" gorm:"type:varchar(64);column:session_signing_key"`
	SessionSigningKeyHeartbeatAt int64  `json:"-" gorm:"type:bigint;not null;default:0;column:session_signing_key_heartbeat_at"`

	// Disabled blocks every edge-node call under this instance name (R74).
	// A disabled entry stays in the list; it is only removable once disabled
	// or offline (see CanRemoveSystemInstance). The column default keeps the
	// upgrade safe: adding a NOT NULL column without a default is rejected by
	// SQLite and PostgreSQL for tables that already hold rows.
	Disabled bool `json:"disabled" gorm:"not null;default:false"`
}

type SystemInstanceResponse struct {
	Rotation          *InstanceRotation `json:"rotation,omitempty"`
	NodeName          string            `json:"node_name"`
	Status            string            `json:"status"`
	StaleAfterSeconds int64             `json:"stale_after_seconds"`
	StartedAt         int64             `json:"started_at"`
	LastSeenAt        int64             `json:"last_seen_at"`
	UpdateCapable     bool              `json:"update_capable"`
	Disabled          bool              `json:"disabled"`
	Info              any               `json:"info"`
}

func (instance *SystemInstance) BeforeCreate(_ *gorm.DB) error {
	now := common.GetTimestamp()
	if instance.CreatedAt == 0 {
		instance.CreatedAt = now
	}
	if instance.UpdatedAt == 0 {
		instance.UpdatedAt = now
	}
	return nil
}

func UpsertSystemInstance(nodeName string, info any, startedAt int64, lastSeenAt int64) error {
	infoText, err := marshalSystemInstanceInfo(info)
	if err != nil {
		return err
	}
	if lastSeenAt <= 0 {
		lastSeenAt = common.GetTimestamp()
	}
	instance := &SystemInstance{
		NodeName: nodeName, Info: infoText, StartedAt: startedAt,
		LastSeenAt: lastSeenAt, UpdatedAt: lastSeenAt,
	}
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "node_name"}},
		DoUpdates: clause.AssignmentColumns([]string{"info", "started_at", "last_seen_at", "updated_at"}),
	}).Create(instance).Error
}

// Heartbeat failure causes. Each wraps the authorization sentinel so callers
// keep errors.Is(err, ErrUserSessionInactive/Invalid) while an operator log can
// name the branch without printing driver text or stored values.
var (
	errHeartbeatInputInvalid  = fmt.Errorf("%w: heartbeat input invalid", ErrUserSessionInvalid)
	errHeartbeatInfoEncode    = fmt.Errorf("%w: heartbeat info cannot be encoded", ErrUserSessionInvalid)
	errHeartbeatNodeNameEmpty = errors.New("system instance node name is empty")
	errHeartbeatKeyRetired    = fmt.Errorf("%w: signing key retired", ErrUserSessionInactive)
	errHeartbeatInstanceNewer = fmt.Errorf("%w: another instance with a newer start time owns this node", ErrUserSessionInactive)
	errHeartbeatLeaseConflict = fmt.Errorf("%w: read lease owned by another node or key", ErrUserSessionInactive)
)

// CreateHeartbeatNodeNameError wraps the node-name lookup failure with the
// heartbeat cause so the reporter log can name it without printing driver text
// or falling back to database_error. Callers keep the original error chain.
func CreateHeartbeatNodeNameError(err error) error {
	return fmt.Errorf("%w: %w", errHeartbeatNodeNameEmpty, err)
}

// HeartbeatFailureCause maps a heartbeat error to a short, safe category for
// server logs. It never returns driver text: a failed insert can embed the
// statement and its bound values.
func HeartbeatFailureCause(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, errHeartbeatInputInvalid):
		return "invalid_input"
	case errors.Is(err, errHeartbeatInfoEncode):
		return "info_encode_failed"
	case errors.Is(err, errHeartbeatNodeNameEmpty):
		return "node_name_missing"
	case errors.Is(err, errHeartbeatKeyRetired), errors.Is(err, errSessionSigningKeyRetired):
		return "key_retired"
	case errors.Is(err, errHeartbeatInstanceNewer):
		return "newer_instance"
	case errors.Is(err, errHeartbeatLeaseConflict):
		return "lease_conflict"
	case errors.Is(err, ErrUserSessionInactive):
		return "inactive"
	case errors.Is(err, ErrUserSessionInvalid):
		return "invalid"
	default:
		return "database_error"
	}
}

// ReportSystemInstanceHeartbeat is the authentication-authority heartbeat.
// Unlike the general status upsert, its freshness is assigned by database time
// and committed with the current node/key identity under the signing-key head.
func ReportSystemInstanceHeartbeat(nodeName string, info any, startedAt int64) error {
	return reportSystemInstanceHeartbeat(nodeName, info, startedAt, false)
}

// ReportSystemInstanceHeartbeatWithCapabilities is ReportSystemInstanceHeartbeat
// plus the node's non-secret manual updater capability flag.
func ReportSystemInstanceHeartbeatWithCapabilities(nodeName string, info any, startedAt int64, updateCapable bool) error {
	return reportSystemInstanceHeartbeat(nodeName, info, startedAt, updateCapable)
}

func reportSystemInstanceHeartbeat(nodeName string, info any, startedAt int64, updateCapable bool) error {
	nodeName = strings.TrimSpace(nodeName)
	if DB == nil || nodeName == "" || startedAt <= 0 {
		InvalidateUserSessionSigningKeyLease()
		return errHeartbeatInputInvalid
	}
	infoText, err := marshalSystemInstanceInfo(info)
	if err != nil {
		InvalidateUserSessionSigningKeyLease()
		return fmt.Errorf("%w: %w", errHeartbeatInfoEncode, err)
	}
	fingerprint := UserSessionSigningKeyFingerprint()
	store := DB
	userSessionSigningKeyLease.RLock()
	revision := userSessionSigningKeyLease.revision
	userSessionSigningKeyLease.RUnlock()
	err = store.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&SessionSigningKeyEpoch{
			Fingerprint: sessionSigningKeyHead,
		}).Error; err != nil {
			return err
		}
		if _, err := lockSessionSigningKeyEpoch(tx); err != nil {
			return err
		}
		now, err := sessionSigningKeyDBTime(tx)
		if err != nil {
			return err
		}
		root, err := loadSessionSigningKeyEpoch(tx, fingerprint, now)
		if err != nil {
			return err
		}
		if root.RetiredAt != 0 || root.RetiredReason != "" {
			return errHeartbeatKeyRetired
		}
		var prior SystemInstance
		err = tx.Where("node_name = ?", nodeName).Take(&prior).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err == nil && prior.StartedAt > startedAt {
			return errHeartbeatInstanceNewer
		}
		instance := &SystemInstance{
			NodeName: nodeName, Info: infoText, StartedAt: startedAt,
			LastSeenAt: now, UpdatedAt: now, UpdateCapable: updateCapable, SessionSigningKey: fingerprint,
			SessionSigningKeyHeartbeatAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "node_name"}},
			DoUpdates: clause.AssignmentColumns([]string{
				"info", "started_at", "last_seen_at", "updated_at", "update_capable", "session_signing_key", "session_signing_key_heartbeat_at",
			}),
		}).Create(instance).Error; err != nil {
			return err
		}
		leaseID := sessionSigningKeyReadLeaseID(nodeName, fingerprint)
		leaseRow, err := sessionSigningKeyIdentity(tx, leaseID, true)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			leaseRow = &SessionSigningKeyEpoch{Fingerprint: leaseID, Epoch: common.GetUUID(), IntroducedAt: now}
			err = tx.Create(leaseRow).Error
		}
		if err != nil {
			return err
		}
		if leaseRow.RetiredAt != 0 || leaseRow.RetiredReason != "" ||
			leaseRow.LeaseFingerprint != "" && leaseRow.LeaseFingerprint != fingerprint ||
			leaseRow.LeaseNodeName != "" && leaseRow.LeaseNodeName != nodeName {
			return errHeartbeatLeaseConflict
		}
		return tx.Model(leaseRow).Updates(map[string]any{
			"lease_fingerprint": fingerprint,
			"lease_node_name":   nodeName,
			"lease_until":       min(now+userSessionSigningKeyLeaseSeconds, now+SystemInstanceStaleAfterSeconds),
		}).Error
	})
	if err != nil {
		if nodeName == sessionSigningKeyNodeName() {
			InvalidateUserSessionSigningKeyLease()
		}
		return err
	}
	sessionSigningKeyReporterRecovered(store, nodeName, fingerprint, revision)
	// A committed heartbeat is a background path allowed to take the signing-key
	// authority head lock: it re-arms this node's local read lease so the next
	// request on this node does not fail closed while the background renewer
	// catches up. A renewal failure latches the reporter until the next
	// committed heartbeat.
	if nodeName == sessionSigningKeyNodeName() && fingerprint == UserSessionSigningKeyFingerprint() {
		if authorized, renewDue := sessionSigningKeyLeaseState(store, time.Now()); !authorized || renewDue {
			userSessionSigningKeyLease.renew.Lock()
			_ = renewUserSessionSigningKey(store)
			userSessionSigningKeyLease.renew.Unlock()
		}
	}
	return nil
}

func ListSystemInstances() ([]*SystemInstance, error) {
	var instances []*SystemInstance
	err := DB.Order("last_seen_at desc").Find(&instances).Error
	return instances, err
}

func DeleteStaleSystemInstances(now int64) (int64, error) {
	result := DB.Where("last_seen_at < ?", now-SystemInstanceStaleAfterSeconds).Delete(&SystemInstance{})
	return result.RowsAffected, result.Error
}

func DeleteStaleSystemInstance(nodeName string, now int64) (bool, error) {
	result := DB.Where("node_name = ? AND last_seen_at < ?", nodeName, now-SystemInstanceStaleAfterSeconds).Delete(&SystemInstance{})
	return result.RowsAffected > 0, result.Error
}

func (instance *SystemInstance) ToResponse(now int64) SystemInstanceResponse {
	status := SystemInstanceStatusOnline
	if now-instance.LastSeenAt > SystemInstanceStaleAfterSeconds {
		status = SystemInstanceStatusStale
	}
	info := decodeSystemInstanceInfo(instance.Info)
	if fields, ok := info.(map[string]any); ok {
		delete(fields, "boot_id")
		delete(fields, "secret_box_fingerprint")
	}
	return SystemInstanceResponse{
		NodeName:          instance.NodeName,
		Disabled:          instance.Disabled,
		Status:            status,
		StaleAfterSeconds: SystemInstanceStaleAfterSeconds,
		StartedAt:         instance.StartedAt,
		LastSeenAt:        instance.LastSeenAt,
		UpdateCapable:     instance.UpdateCapable,
		Info:              info,
	}
}

func marshalSystemInstanceInfo(v any) (string, error) {
	if v == nil {
		return "", nil
	}
	data, err := common.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func decodeSystemInstanceInfo(data string) any {
	if data == "" {
		return nil
	}
	var value any
	if err := common.UnmarshalJsonStr(data, &value); err != nil {
		return data
	}
	return value
}
