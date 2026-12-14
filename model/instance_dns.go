package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const CloudflareTokenPurpose = "cloudflare.dns.token"
const DefaultTraceURL = "https://1.1.1.1/cdn-cgi/trace"

var ErrDNSConflict = errors.New("Cloudflare configuration changed")

type InstanceDNSSettings struct {
	ID              int    `gorm:"primaryKey;autoIncrement:false" json:"-"`
	Enabled         bool   `json:"enabled"`
	ZoneID          string `gorm:"type:varchar(32)" json:"zone_id"`
	RecordName      string `gorm:"type:varchar(253)" json:"record_name"`
	TraceURL        string `gorm:"type:text" json:"trace_url"`
	ProbeMode       string `gorm:"type:varchar(24)" json:"probe_mode"`
	Port            int    `json:"port"`
	Revision        string `gorm:"type:varchar(64)" json:"revision"`
	BindingID       string `gorm:"type:varchar(64)" json:"-"`
	RetryAfter      int64  `json:"-"`
	SealedToken     string `gorm:"type:text" json:"-"`
	TokenConfigured bool   `gorm:"-" json:"token_configured"`
}

type InstanceDNSState struct {
	NodeName      string `gorm:"type:varchar(128);primaryKey" json:"node_name"`
	BindingID     string `gorm:"type:varchar(64)" json:"-"`
	Marker        string `gorm:"type:varchar(100)" json:"-"`
	RetiredID     string `gorm:"type:varchar(64)" json:"-"`
	RetiredIP     string `gorm:"type:varchar(15)" json:"-"`
	RetiredMarker string `gorm:"type:varchar(100)" json:"-"`
	ManualActor   int    `json:"-"`
	RecordID      string `gorm:"type:varchar(64)" json:"-"`
	ManagedIP     string `gorm:"type:varchar(15)" json:"managed_ip"`
	ObservedIP    string `gorm:"type:varchar(15)" json:"-"`
	BootID        string `gorm:"type:varchar(64)" json:"-"`
	Health        string `gorm:"type:varchar(32)" json:"health"`
	DNS           string `gorm:"type:varchar(32)" json:"dns"`
	LastCheck     int64  `json:"last_check"`
	Successes     int    `json:"-"`
	Failures      int    `json:"-"`
	ManualOut     bool   `json:"manual_out"`
	Version       int64  `json:"version"`
	PendingID     string `gorm:"type:varchar(64)" json:"-"`
	PendingAction string `gorm:"type:varchar(16)" json:"-"`
	PendingIP     string `gorm:"type:varchar(15)" json:"-"`
	PendingRecord string `gorm:"type:varchar(64)" json:"-"`
}

func ReadInstanceDNS(ctx context.Context) (InstanceDNSSettings, error) {
	var settings InstanceDNSSettings
	err := DB.WithContext(ctx).Where("id = ?", 1).Take(&settings).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return InstanceDNSSettings{ID: 1, ProbeMode: "origin_ca", Port: 443, TraceURL: DefaultTraceURL}, nil
	}
	settings.TokenConfigured = settings.SealedToken != ""
	return settings, err
}

// InstanceDNSChange serializes management actions with the scheduler. Never
// perform a network request while holding the settings row lock.
func InstanceDNSChange(ctx context.Context, revision string, auth *AuthFlowAuthorization, draft AuditEventDraft, change func(*gorm.DB, *InstanceDNSSettings) error) error {
	if auth == nil || auth.ContextHash == "" || auth.ProofID <= 0 || auth.UserID != draft.ActorUserId || draft.ActorRole != common.RoleRootUser || draft.AuthMethod != "session" || draft.EventId == "" || auth.Scope != draft.Action {
		return ErrUserSessionInactive
	}
	return DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := ValidateAuthSessionWithTx(tx, auth.AuthSessionIdentity); err != nil {
			return err
		}
		var actor User
		if err := tx.Select("id", "role").First(&actor, auth.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&InstanceDNSSettings{ID: 1, ProbeMode: "origin_ca", Port: 443, TraceURL: DefaultTraceURL}).Error; err != nil {
			return err
		}
		var current InstanceDNSSettings
		if err := lockForUpdate(tx).First(&current, 1).Error; err != nil {
			return err
		}
		if current.Revision != revision {
			return ErrDNSConflict
		}
		if err := change(tx, &current); err != nil {
			return err
		}
		_, err := EnqueueAuditEventTx(tx, draft)
		return err
	})
}

type InstanceRotation struct {
	InstanceDNSState
	Enabled   bool   `json:"enabled"`
	ProbeMode string `json:"probe_mode"`
	Port      int    `json:"port"`
	Revision  string `json:"revision"`
}

func (s InstanceDNSSettings) Rotation(node string, state InstanceDNSState) *InstanceRotation {
	if state.BindingID != s.BindingID || state.NodeName == "" {
		state = InstanceDNSState{NodeName: node, Health: "unknown", DNS: "pending"}
	}
	if !s.Enabled {
		state.DNS = "disabled"
		state.Health = "unknown"
	}
	return &InstanceRotation{InstanceDNSState: state, Enabled: s.Enabled, ProbeMode: s.ProbeMode, Port: s.Port, Revision: s.Revision}
}

func InstanceDNSOverview(ctx context.Context) (InstanceDNSSettings, map[string]InstanceDNSState, error) {
	settings, err := ReadInstanceDNS(ctx)
	if err != nil || settings.BindingID == "" {
		return settings, nil, err
	}
	var rows []InstanceDNSState
	if err := DB.WithContext(ctx).Where("binding_id = ?", settings.BindingID).Find(&rows).Error; err != nil {
		return settings, nil, err
	}
	states := make(map[string]InstanceDNSState, len(rows))
	for _, row := range rows {
		states[row.NodeName] = row
	}
	return settings, states, nil
}

func SaveInstanceDNS(ctx context.Context, next InstanceDNSSettings, unbind bool, auth *AuthFlowAuthorization, draft AuditEventDraft) (InstanceDNSSettings, error) {
	err := InstanceDNSChange(ctx, next.Revision, auth, draft, func(tx *gorm.DB, current *InstanceDNSSettings) error {
		changed := current.ZoneID != next.ZoneID || current.RecordName != next.RecordName
		if unbind {
			if current.Enabled {
				return ErrDNSConflict
			}
			var pending, managed int64
			if err := tx.Model(&InstanceDNSState{}).Where("binding_id = ? AND pending_id <> ?", current.BindingID, "").Count(&pending).Error; err != nil {
				return err
			}
			if pending != 0 {
				return ErrDNSConflict
			}
			if err := tx.Model(&InstanceDNSState{}).Where("binding_id = ? AND (record_id <> ? OR retired_id <> ?)", current.BindingID, "", "").Count(&managed).Error; err != nil {
				return err
			}
			if managed > 0 {
				// Removing credentials does not remove Cloudflare records. Keep
				// their ownership tied to this zone and name across token changes.
				next = *current
				next.SealedToken = ""
			} else {
				if err := tx.Where("binding_id = ?", current.BindingID).Delete(&InstanceDNSState{}).Error; err != nil {
					return err
				}
				next = InstanceDNSSettings{ProbeMode: "origin_ca", Port: 443, TraceURL: DefaultTraceURL}
			}
		} else {
			if current.BindingID != "" && changed {
				return ErrDNSConflict
			}
			next.BindingID = current.BindingID
			next.RetryAfter = current.RetryAfter
			if next.BindingID == "" {
				next.BindingID = common.NewRequestId()
			}
			if next.SealedToken == "" {
				next.SealedToken = current.SealedToken
			}
			if next.SealedToken == "" {
				return ErrDNSConflict
			}
		}
		next.ID = 1
		next.Revision = common.NewRequestId()
		next.TokenConfigured = next.SealedToken != ""
		return tx.Select("*").Updates(&next).Error
	})
	return next, err
}

func SetInstanceManualOut(ctx context.Context, node, revision string, version int64, out bool, auth *AuthFlowAuthorization, draft AuditEventDraft) (*InstanceRotation, error) {
	var result *InstanceRotation
	err := InstanceDNSChange(ctx, revision, auth, draft, func(tx *gorm.DB, s *InstanceDNSSettings) error {
		if !s.Enabled {
			return ErrDNSConflict
		}
		var instance SystemInstance
		if err := tx.Select("node_name", "last_seen_at", "started_at").Where("node_name = ?", node).Take(&instance).Error; err != nil || instance.NodeName != node {
			return ErrDNSConflict
		}
		var row InstanceDNSState
		err := lockForUpdate(tx).Where("node_name = ?", node).Take(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			row = InstanceDNSState{NodeName: node, BindingID: s.BindingID, Health: "unknown"}
		} else if err != nil {
			return err
		}
		if row.BindingID != s.BindingID || row.Version != version || row.NodeName != node {
			return ErrDNSConflict
		}
		if !out {
			now := common.GetTimestamp()
			if !row.ManualOut || row.Health != "healthy" || row.PendingID != "" || row.LastCheck < instance.StartedAt ||
				now-row.LastCheck > SystemInstanceStaleAfterSeconds || now-instance.LastSeenAt > SystemInstanceStaleAfterSeconds {
				return ErrDNSConflict
			}
		}
		row.ManualOut = out
		row.ManualActor = auth.UserID
		row.Version++
		row.Successes, row.Failures = 0, 0
		row.DNS = "pending"
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
		result = s.Rotation(node, row)
		return nil
	})
	return result, err
}

// InstanceDNSLease guards short database transactions only. A remote write
// always has a durable intent, so the next owner can reconcile a lost reply.
type InstanceDNSLease struct{ TaskID, RunnerID, Revision string }

func (l InstanceDNSLease) Commit(ctx context.Context, state *InstanceDNSState, draft *AuditEventDraft, retryAfter int64) error {
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var settings InstanceDNSSettings
		if err := lockForUpdate(tx).First(&settings, 1).Error; err != nil {
			return err
		}
		if !settings.Enabled || settings.Revision != l.Revision {
			return ErrDNSConflict
		}
		var lease SystemTaskLock
		if err := lockForUpdate(tx).Where("task_id = ? AND locked_by = ? AND locked_until > ?", l.TaskID, l.RunnerID, common.GetTimestamp()).Take(&lease).Error; err != nil {
			return err
		}
		if retryAfter > settings.RetryAfter {
			if err := tx.Model(&settings).Update("retry_after", retryAfter).Error; err != nil {
				return err
			}
		}
		if state != nil {
			if state.BindingID != settings.BindingID {
				return ErrDNSConflict
			}
			next := *state
			next.Version++
			if state.Version == 0 {
				if err := tx.Create(&next).Error; err != nil {
					return err
				}
			} else {
				result := tx.Where("version = ? AND binding_id = ?", state.Version, state.BindingID).Select("*").Updates(&next)
				if result.Error != nil {
					return result.Error
				}
				if result.RowsAffected != 1 {
					return ErrDNSConflict
				}
			}
		}
		if draft != nil {
			if _, err := EnqueueAuditEventTx(tx, *draft); err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil && state != nil {
		state.Version++
	}
	return err
}
