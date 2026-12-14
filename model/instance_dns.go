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
	SealedToken     string `gorm:"type:text" json:"-"`
	TokenConfigured bool   `gorm:"-" json:"token_configured"`
}

type InstanceDNSState struct {
	NodeName      string `gorm:"type:varchar(128);primaryKey" json:"node_name"`
	BindingID     string `gorm:"type:varchar(64)" json:"-"`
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
	RetryAfter    int64  `json:"-"`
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
	if auth == nil || auth.ProofID <= 0 || auth.UserID != draft.ActorUserId || draft.ActorRole != common.RoleRootUser || draft.AuthMethod != "session" || draft.EventId == "" || auth.Scope != draft.Action {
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
