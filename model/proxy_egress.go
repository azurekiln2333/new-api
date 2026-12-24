package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	SyncTopicEgress               = "egress"
	egressPolicyLockType          = "egress_policy_v1"
	EgressEndpointKindClusterNode = "cluster_node"
	EgressEndpointKindProxy       = "proxy"
	EgressEndpointKindMihomoNode  = "mihomo_node"
)

var (
	ErrEgressInvalid   = errors.New("Invalid egress data")
	ErrEgressConflict  = errors.New("Egress configuration changed")
	ErrEgressInUse     = errors.New("Egress group is in use")
	ErrEgressForbidden = errors.New("Root browser session is required for egress policy changes")
)

// EgressEndpoint is a stable exit identity independent of region groups. Runtime
// health and relay addresses remain in their authoritative source rows.
type EgressEndpoint struct {
	Id          int    `gorm:"primaryKey" json:"id"`
	Kind        string `gorm:"type:varchar(24);not null;index:idx_egress_endpoint_source,priority:1" json:"kind"`
	SourceKey   string `gorm:"type:varchar(128);not null;index:idx_egress_endpoint_source,priority:2" json:"source_key"`
	IdentityKey string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Enabled     bool   `gorm:"not null" json:"enabled"`
	CreatedAt   int64  `gorm:"not null;bigint" json:"created_at"`
	UpdatedAt   int64  `gorm:"not null;bigint" json:"updated_at"`
}

// EgressGroup owns a named region/policy collection. Revision fences stale UI edits.
// Groups created by a node subscription carry its ID so re-import only syncs
// that subscription's own groups and leaves manual groups untouched.
type EgressGroup struct {
	Id                   int    `gorm:"primaryKey" json:"id"`
	Name                 string `gorm:"type:varchar(100);not null" json:"name"`
	NameKey              string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Description          string `gorm:"type:varchar(255);not null" json:"description"`
	Enabled              bool   `gorm:"not null" json:"enabled"`
	Revision             int64  `gorm:"not null;bigint" json:"revision"`
	CreatedAt            int64  `gorm:"not null;bigint" json:"created_at"`
	UpdatedAt            int64  `gorm:"not null;bigint" json:"updated_at"`
	SourceSubscriptionId int    `gorm:"not null;default:0;index" json:"source_subscription_id"`
	SourceName           string `gorm:"type:varchar(100);not null;default:''" json:"source_name"`
	SourceNameKey        string `gorm:"type:char(64);not null;default:''" json:"-"`
	// Kind, Selected and Direct hold the Clash group behavior synced from a
	// subscription. Manual groups keep empty defaults.
	Kind     string `gorm:"type:varchar(32);not null;default:''" json:"kind"`
	Selected string `gorm:"type:varchar(255);not null;default:''" json:"selected"`
	Direct   bool   `gorm:"not null;default:false" json:"direct"`
	// Use lists the proxy-providers a synced group draws members from.
	Use string `gorm:"type:text" json:"use"`
}

// EgressGroupMember is only the relationship. Endpoint identity and runtime
// observations are never duplicated here.
type EgressGroupMember struct {
	GroupId    int   `gorm:"primaryKey;autoIncrement:false;uniqueIndex:ux_egress_group_member,priority:1;index" json:"group_id"`
	EndpointId int   `gorm:"primaryKey;autoIncrement:false;uniqueIndex:ux_egress_group_member,priority:2;index" json:"endpoint_id"`
	CreatedAt  int64 `gorm:"not null;bigint" json:"created_at"`
}

// EgressGroupInput uses pointers to distinguish an omitted update field from an
// explicit empty value. In particular nil EndpointIDs preserves membership and
// a non-nil empty slice clears it.
type EgressGroupInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Enabled     *bool   `json:"enabled"`
	EndpointIDs *[]int  `json:"endpoint_ids"`
	// Kind is the Clash group type (select, url-test, fallback, load-balance)
	// for groups synced from a node subscription.
	Kind string `json:"kind"`
	// Selected is the selected member name for select groups.
	Selected string `json:"selected"`
	// Direct marks that the current choice is the built-in DIRECT target.
	Direct bool `json:"direct"`
}

func egressIdentityKey(kind, sourceKey string) string {
	digest := sha256.Sum256([]byte(kind + "\x00" + sourceKey))
	return hex.EncodeToString(digest[:])
}

// EgressGroupNameKey returns the persisted identity key for a group name: the
// same case-insensitive trimmed rule the unique index enforces. The import
// sync uses it to detect manual group name collisions.
func EgressGroupNameKey(name string) string {
	return egressIdentityKey("group", normalizedEgressGroupName(name))
}

func normalizedEgressGroupName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func validateEgressEndpoint(kind, sourceKey string) error {
	if !slices.Contains([]string{EgressEndpointKindClusterNode, EgressEndpointKindProxy, EgressEndpointKindMihomoNode}, kind) ||
		sourceKey == "" || len(sourceKey) > 128 || !utf8.ValidString(sourceKey) || strings.TrimSpace(sourceKey) != sourceKey || strings.ContainsRune(sourceKey, '\x00') {
		return ErrEgressInvalid
	}
	if kind == EgressEndpointKindClusterNode {
		return nil
	}
	id, err := strconv.ParseInt(sourceKey, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != sourceKey {
		return ErrEgressInvalid
	}
	return nil
}

// egressEndpointKindAllowed reports which endpoint kinds a group may hold.
// Runtime routing still only forwards cluster nodes; proxy and mihomo_node
// endpoints are egress exits selectable for channels and accounts.
func egressEndpointKindAllowed(kind string) bool {
	return slices.Contains([]string{EgressEndpointKindClusterNode, EgressEndpointKindProxy, EgressEndpointKindMihomoNode}, kind)
}

type EgressRuntimeSnapshot struct {
	Endpoints             []EgressEndpoint
	Groups                []EgressGroup
	Members               []EgressGroupMember
	Channels              []Channel
	Instances             []*SystemInstance
	NodeDomains           map[string]string
	ClusterSecretEnvelope string
	Revision              int64
	LoadedAt              int64
}

var egressRuntimeSnapshot atomic.Pointer[EgressRuntimeSnapshot]

func lockEgressPolicy(tx *gorm.DB) error {
	anchor := SystemTaskLock{Type: egressPolicyLockType, TaskID: "egress-policy", LockedBy: "management"}
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "type"}}, DoNothing: true}).Create(&anchor).Error; err != nil {
		return err
	}
	var current SystemTaskLock
	return lockForUpdate(tx).Where("type = ?", egressPolicyLockType).Take(&current).Error
}

func LockEgressPolicyTx(tx *gorm.DB) error {
	if tx == nil {
		return ErrProxyStorage
	}
	return lockEgressPolicy(tx)
}

func ValidateEgressRootSessionTx(tx *gorm.DB, identity AuthSessionIdentity) error {
	if tx == nil || identity.UserID <= 0 || identity.SessionID == "" {
		return ErrEgressForbidden
	}
	if _, token := ParseAccessTokenSessionID(identity.SessionID); token {
		return ErrEgressForbidden
	}
	if err := ValidateAuthSessionWithTx(tx, identity); err != nil {
		return ErrEgressForbidden
	}
	var actor User
	if tx.Select("id", "role").First(&actor, identity.UserID).Error != nil || actor.Role != common.RoleRootUser {
		return ErrEgressForbidden
	}
	return nil
}

func BumpEgressSyncTopicTx(tx *gorm.DB) error {
	if tx == nil {
		return ErrProxyStorage
	}
	return bumpSyncTopic(tx, SyncTopicEgress)
}

func EgressPolicyWritePreLock(tx *gorm.DB) error {
	return LockEgressPolicyTx(tx)
}

type egressAuditContext struct {
	Identity AuthSessionIdentity
	Draft    AuditEventDraft
}

func egressTransaction(ctx context.Context, apply func(*gorm.DB) error, management ...egressAuditContext) error {
	return runEgressTransaction(ctx, apply, management...)
}

func egressReferenceTransaction(ctx context.Context, apply func(*gorm.DB) error, management ...egressAuditContext) error {
	return runEgressTransaction(ctx, apply, management...)
}

func runEgressTransaction(ctx context.Context, apply func(*gorm.DB) error, management ...egressAuditContext) error {
	if DB == nil || apply == nil {
		return ErrProxyStorage
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if tx.Model(&EgressEndpoint{}).Where("1 = 0").UpdateColumn("id", gorm.Expr("id")).Error != nil {
				return ErrProxyStorage
			}
		}
		if err := lockEgressPolicy(tx); err != nil {
			return ErrProxyStorage
		}
		if len(management) > 1 {
			return ErrEgressInvalid
		}
		if len(management) == 1 {
			obligation := management[0]
			if obligation.Draft.EventId == "" {
				return ErrEgressInvalid
			}
			if err := ValidateEgressRootSessionTx(tx, obligation.Identity); err != nil {
				return err
			}
			if err := apply(tx); err != nil {
				return err
			}
			if _, err := EnqueueAuditEventTx(tx, obligation.Draft); err != nil {
				return ErrProxyStorage
			}
			return nil
		}
		return apply(tx)
	})
	switch {
	case err == nil, errors.Is(err, ErrProxyStorage), errors.Is(err, ErrEgressInvalid), errors.Is(err, ErrEgressConflict), errors.Is(err, ErrEgressInUse), errors.Is(err, ErrUserSessionInactive),
		errors.Is(err, gorm.ErrRecordNotFound), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	default:
		return ErrProxyStorage
	}
}

// RegisterEgressEndpoint idempotently creates an exit identity and never
// changes an existing administrator-controlled enabled flag.
func RegisterEgressEndpoint(ctx context.Context, kind, sourceKey string) (*EgressEndpoint, bool, error) {
	if err := validateEgressEndpoint(kind, sourceKey); err != nil {
		return nil, false, err
	}
	var endpoint EgressEndpoint
	created := false
	if DB == nil {
		return nil, false, ErrProxyStorage
	}
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		var err error
		endpoint, created, err = RegisterEgressEndpointTx(tx, kind, sourceKey)
		return err
	})
	if err != nil {
		return nil, false, err
	}
	return &endpoint, created, nil
}

// RegisterEgressEndpointTx is RegisterEgressEndpoint inside the caller's
// transaction, used by node enable and import so endpoints commit with nodes.
func RegisterEgressEndpointTx(tx *gorm.DB, kind, sourceKey string) (EgressEndpoint, bool, error) {
	if tx == nil {
		return EgressEndpoint{}, false, ErrProxyStorage
	}
	if err := validateEgressEndpoint(kind, sourceKey); err != nil {
		return EgressEndpoint{}, false, err
	}
	var endpoint EgressEndpoint
	created := false
	now := time.Now().Unix()
	identity := egressIdentityKey(kind, sourceKey)
	candidate := EgressEndpoint{Kind: kind, SourceKey: sourceKey, IdentityKey: identity, Enabled: true, CreatedAt: now, UpdatedAt: now}
	result := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "identity_key"}}, DoNothing: true}).Create(&candidate)
	if result.Error != nil {
		return EgressEndpoint{}, false, ErrProxyStorage
	}
	created = result.RowsAffected == 1
	if created && bumpSyncTopic(tx, SyncTopicEgress) != nil {
		return EgressEndpoint{}, false, ErrProxyStorage
	}

	// The conflict-safe insert does not abort PostgreSQL's transaction. A
	// locking read is a current read under MySQL REPEATABLE READ, so both
	// dialects return the winning row without a stale transaction snapshot.
	if err := lockForUpdate(tx).Where("identity_key = ?", identity).Take(&endpoint).Error; err != nil {
		return EgressEndpoint{}, false, ErrProxyStorage
	}
	if endpoint.Kind != kind || endpoint.SourceKey != sourceKey {
		return EgressEndpoint{}, false, ErrEgressConflict
	}
	return endpoint, created, nil
}

// RegisterSystemInstanceEgressEndpoints projects runtime identities in bounded
// pages. It never removes stale identities or changes administrator state.
func RegisterSystemInstanceEgressEndpoints(ctx context.Context) error {
	if DB == nil {
		return ErrProxyStorage
	}
	var cursor string
	for {
		var instances []SystemInstance
		query := DB.WithContext(ctx).Select("node_name").Order("node_name").Limit(100)
		if cursor != "" {
			query = query.Where("node_name > ?", cursor)
		}
		if query.Find(&instances).Error != nil {
			return ErrProxyStorage
		}
		for _, instance := range instances {
			if _, _, err := RegisterEgressEndpoint(ctx, EgressEndpointKindClusterNode, instance.NodeName); err != nil {
				return err
			}
		}
		if len(instances) < 100 {
			return nil
		}
		cursor = instances[len(instances)-1].NodeName
	}
}

func PublishEgressRuntimeSnapshot(ctx context.Context) error {
	if DB == nil {
		return ErrProxyStorage
	}
	snapshot := &EgressRuntimeSnapshot{
		LoadedAt:    time.Now().Unix(),
		Endpoints:   make([]EgressEndpoint, 0),
		Groups:      make([]EgressGroup, 0),
		Members:     make([]EgressGroupMember, 0),
		Channels:    make([]Channel, 0),
		Instances:   make([]*SystemInstance, 0),
		NodeDomains: make(map[string]string),
	}
	if err := DB.WithContext(ctx).Order("id").Find(&snapshot.Endpoints).Error; err != nil {
		return ErrProxyStorage
	}
	if err := DB.WithContext(ctx).Order("id").Find(&snapshot.Groups).Error; err != nil {
		return ErrProxyStorage
	}
	if err := DB.WithContext(ctx).Order("group_id, endpoint_id").Find(&snapshot.Members).Error; err != nil {
		return ErrProxyStorage
	}
	if err := DB.WithContext(ctx).Select("id", "setting", "status").Order("id").Find(&snapshot.Channels).Error; err != nil {
		return ErrProxyStorage
	}
	if err := DB.WithContext(ctx).Order("node_name").Find(&snapshot.Instances).Error; err != nil {
		return ErrProxyStorage
	}
	if DB.WithContext(ctx).Migrator().HasTable(&Option{}) {
		domains, err := loadNodeRelayDomainsTx(DB.WithContext(ctx))
		if err != nil {
			return ErrProxyStorage
		}
		snapshot.NodeDomains = domains
		envelope, err := loadNodeRelayClusterSecretEnvelopeTx(DB.WithContext(ctx))
		if err != nil {
			return ErrProxyStorage
		}
		snapshot.ClusterSecretEnvelope = envelope
	}
	revisions, err := GetLatestSyncRevisions()
	if err != nil {
		return ErrProxyStorage
	}
	snapshot.Revision = revisions[SyncTopicEgress]
	egressRuntimeSnapshot.Store(snapshot)
	return nil
}

func CurrentEgressRuntimeSnapshot() *EgressRuntimeSnapshot {
	return egressRuntimeSnapshot.Load()
}

func validateEgressPolicyReferences(tx *gorm.DB, settings dto.ChannelSettings) error {
	if err := settings.NormalizeEgressNodePolicy(); err != nil {
		return ErrEgressInvalid
	}
	if settings.EgressNodeMode == "" || settings.EgressNodeMode == dto.EgressNodeModeDirect {
		return nil
	}
	if len(settings.EgressNodeRefs) == 0 {
		return ErrEgressInvalid
	}
	groups := make(map[int]EgressGroup)
	for _, ref := range settings.EgressNodeRefs {
		kind, rawID, ok := strings.Cut(ref, ":")
		if !ok {
			return ErrEgressInvalid
		}
		id64, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id64 <= 0 || int64(int(id64)) != id64 {
			return ErrEgressInvalid
		}
		id := int(id64)
		switch kind {
		case "member":
			var endpoint EgressEndpoint
			if err := tx.First(&endpoint, id).Error; err != nil || !endpoint.Enabled || endpoint.Kind != EgressEndpointKindClusterNode {
				return ErrEgressInvalid
			}
		case "group":
			var group EgressGroup
			if err := tx.First(&group, id).Error; err != nil || !group.Enabled {
				return ErrEgressInvalid
			}
			groups[id] = group
		default:
			return ErrEgressInvalid
		}
	}
	for groupID := range groups {
		var members []EgressGroupMember
		if err := tx.Where("group_id = ?", groupID).Find(&members).Error; err != nil || len(members) == 0 {
			return ErrEgressInvalid
		}
		for _, member := range members {
			var endpoint EgressEndpoint
			if err := tx.First(&endpoint, member.EndpointId).Error; err != nil || !endpoint.Enabled || endpoint.Kind != EgressEndpointKindClusterNode {
				return ErrEgressInvalid
			}
		}
	}
	return nil
}

func ValidateEgressNodePolicyReferencesTx(tx *gorm.DB, settings dto.ChannelSettings) error {
	if tx == nil {
		return ErrEgressInvalid
	}
	return validateEgressPolicyReferences(tx, settings)
}

func validateChannelEgressPolicyForInsert(tx *gorm.DB, channels []Channel, identity *AuthSessionIdentity) error {
	var restricted []dto.ChannelSettings
	for i := range channels {
		settings, err := ReadChannelEgressSettings(channels[i].Setting)
		if err != nil {
			return err
		}
		if settings.EgressNodeMode == dto.EgressNodeModeInclude || settings.EgressNodeMode == dto.EgressNodeModeExclude {
			restricted = append(restricted, settings)
		}
	}
	if len(restricted) == 0 {
		return nil
	}
	if identity == nil {
		return ErrEgressForbidden
	}
	if err := LockEgressPolicyTx(tx); err != nil {
		return ErrProxyStorage
	}
	if err := ValidateEgressRootSessionTx(tx, *identity); err != nil {
		return err
	}
	for _, settings := range restricted {
		if err := ValidateEgressNodePolicyReferencesTx(tx, settings); err != nil {
			return err
		}
	}
	return nil
}

func EgressChannelPolicyChangedTx(tx *gorm.DB, baseline, stored *Channel, identity *AuthSessionIdentity) error {
	if tx == nil || baseline == nil || stored == nil {
		return ErrEgressInvalid
	}
	changed, err := EgressPolicyChanged(baseline.Setting, stored.Setting)
	if err != nil {
		return err
	}
	if !changed {
		return nil
	}
	if identity == nil {
		return ErrEgressForbidden
	}
	if err := ValidateEgressRootSessionTx(tx, *identity); err != nil {
		return err
	}
	settings, err := ReadChannelEgressSettings(stored.Setting)
	if err != nil {
		return err
	}
	return ValidateEgressNodePolicyReferencesTx(tx, settings)
}

func ValidateChannelEgressPolicyForInsertTx(tx *gorm.DB, channels []Channel, identity AuthSessionIdentity) error {
	return validateChannelEgressPolicyForInsert(tx, channels, &identity)
}

func ReadChannelEgressSettings(setting *string) (dto.ChannelSettings, error) {
	var settings dto.ChannelSettings
	if setting != nil && *setting != "" {
		if err := common.UnmarshalJsonStr(*setting, &settings); err != nil {
			return dto.ChannelSettings{}, ErrEgressInvalid
		}
	}
	if err := settings.NormalizeEgressNodePolicy(); err != nil {
		return dto.ChannelSettings{}, ErrEgressInvalid
	}
	return settings, nil
}

func EgressPolicyChanged(before, after *string) (bool, error) {
	beforeSettings, err := ReadChannelEgressSettings(before)
	if err != nil {
		return false, err
	}
	afterSettings, err := ReadChannelEgressSettings(after)
	if err != nil {
		return false, err
	}
	beforeMode, afterMode := beforeSettings.EgressNodeMode, afterSettings.EgressNodeMode
	if beforeMode == "" {
		beforeMode = dto.EgressNodeModeDirect
	}
	if afterMode == "" {
		afterMode = dto.EgressNodeModeDirect
	}
	return beforeMode != afterMode || !slices.Equal(beforeSettings.EgressNodeRefs, afterSettings.EgressNodeRefs), nil
}

func ListEgressEndpoints(ctx context.Context, kind string, groupID int, keyword string, offset, limit int) ([]EgressEndpoint, int64, error) {
	if kind != "" && !slices.Contains([]string{EgressEndpointKindClusterNode, EgressEndpointKindProxy, EgressEndpointKindMihomoNode}, kind) || groupID < 0 || len(keyword) > 128 {
		return nil, 0, ErrEgressInvalid
	}
	if DB == nil {
		return nil, 0, ErrProxyStorage
	}
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&EgressEndpoint{})
	if kind != "" {
		query = query.Where("kind = ?", kind)
	}
	if groupID > 0 {
		query = query.Joins("JOIN egress_group_members ON egress_group_members.endpoint_id = egress_endpoints.id").Where("egress_group_members.group_id = ?", groupID)
	}
	if keyword != "" {
		query = query.Where("LOWER(source_key) LIKE ?", "%"+strings.ToLower(keyword)+"%")
	}
	var total int64
	if query.Count(&total).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	rows := make([]EgressEndpoint, 0)
	// A non-positive limit reads the whole directory: the console sorts the
	// complete list by the system-instances order before slicing a page.
	pageLimit := -1
	if limit > 0 {
		pageLimit = limit
	}
	if query.Select("egress_endpoints.*").Order("egress_endpoints.id").Offset(max(offset, 0)).Limit(pageLimit).Find(&rows).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	return rows, total, nil
}

func egressEndpointReferencedByChannelTx(tx *gorm.DB, endpointID int) (bool, error) {
	var channels []Channel
	if err := tx.Select("id", "setting").Where("setting IS NOT NULL AND setting <> ''").Find(&channels).Error; err != nil {
		return false, ErrProxyStorage
	}
	memberRef := "member:" + strconv.Itoa(endpointID)
	for i := range channels {
		var settings dto.ChannelSettings
		if channels[i].Setting == nil || common.UnmarshalJsonStr(*channels[i].Setting, &settings) != nil {
			return false, ErrEgressConflict
		}
		if slices.Contains(settings.EgressNodeRefs, memberRef) {
			return true, nil
		}
	}
	var groups []EgressGroupMember
	if err := tx.Where("endpoint_id = ?", endpointID).Find(&groups).Error; err != nil {
		return false, ErrProxyStorage
	}
	groupRefs := make(map[string]struct{}, len(groups))
	for _, membership := range groups {
		groupRefs["group:"+strconv.Itoa(membership.GroupId)] = struct{}{}
	}
	if len(groupRefs) == 0 {
		return false, nil
	}
	for i := range channels {
		var settings dto.ChannelSettings
		if channels[i].Setting == nil || common.UnmarshalJsonStr(*channels[i].Setting, &settings) != nil {
			return false, ErrEgressConflict
		}
		for _, ref := range settings.EgressNodeRefs {
			if _, exists := groupRefs[ref]; exists {
				return true, nil
			}
		}
	}
	return false, nil
}

func SetEgressEndpointEnabled(ctx context.Context, id int, enabled bool) error {
	if id <= 0 {
		return ErrEgressInvalid
	}
	return egressTransaction(ctx, func(tx *gorm.DB) error {
		var endpoint EgressEndpoint
		if err := lockForUpdate(tx).First(&endpoint, id).Error; err != nil {
			return err
		}
		if endpoint.Enabled == enabled {
			return nil
		}
		if !enabled {
			referenced, err := egressEndpointReferencedByChannelTx(tx, endpoint.Id)
			if err != nil {
				return err
			}
			if referenced {
				return ErrEgressInUse
			}
		}
		if tx.Model(&endpoint).Updates(map[string]any{"enabled": enabled, "updated_at": time.Now().Unix()}).Error != nil || bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	})
}

func normalizedEgressGroupKind(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "select", "url-test", "fallback", "load-balance":
		return strings.ToLower(strings.TrimSpace(kind))
	default:
		return ""
	}
}

func validateEgressGroupInput(input EgressGroupInput, requireName bool) (string, string, []int, error) {
	name, nameKey := "", ""
	if input.Name != nil {
		name = strings.TrimSpace(*input.Name)
		if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 100 || strings.ContainsRune(name, '\x00') {
			return "", "", nil, ErrEgressInvalid
		}
		nameKey = egressIdentityKey("group", normalizedEgressGroupName(name))
	} else if requireName {
		return "", "", nil, ErrEgressInvalid
	}
	if input.Description != nil && (!utf8.ValidString(*input.Description) || utf8.RuneCountInString(*input.Description) > 255 || strings.ContainsRune(*input.Description, '\x00')) {
		return "", "", nil, ErrEgressInvalid
	}
	var ids []int
	if input.EndpointIDs != nil {
		if len(*input.EndpointIDs) > 1000 || slices.ContainsFunc(*input.EndpointIDs, func(id int) bool { return id <= 0 }) {
			return "", "", nil, ErrEgressInvalid
		}
		ids = slices.Clone(*input.EndpointIDs)
		slices.Sort(ids)
		ids = slices.Compact(ids)
	}
	return name, nameKey, ids, nil
}

func CreateEgressGroup(ctx context.Context, input EgressGroupInput, identity AuthSessionIdentity, audit AuditEventDraft) (*EgressGroup, error) {
	name, nameKey, endpointIDs, err := validateEgressGroupInput(input, true)
	if err != nil {
		return nil, err
	}
	group := &EgressGroup{}
	err = egressTransaction(ctx, func(tx *gorm.DB) error {
		now := time.Now().Unix()
		enabled := true
		if input.Enabled != nil {
			enabled = *input.Enabled
		}
		description := ""
		if input.Description != nil {
			description = *input.Description
		}
		group = &EgressGroup{Name: name, NameKey: nameKey, Description: description,
			Enabled: enabled, Revision: 1, CreatedAt: now, UpdatedAt: now,
			Kind: normalizedEgressGroupKind(input.Kind), Selected: strings.TrimSpace(input.Selected), Direct: input.Direct}
		if err := tx.Create(group).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) || isDuplicateKeyError(err) {
				return ErrEgressConflict
			}
			return ErrProxyStorage
		}
		if err := replaceEgressGroupMembers(tx, group.Id, endpointIDs, now); err != nil {
			return err
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	}, egressAuditContext{Identity: identity, Draft: audit})
	if err != nil {
		return nil, err
	}
	return group, nil
}

func replaceEgressGroupMembers(tx *gorm.DB, groupID int, endpointIDs []int, now int64) error {
	if len(endpointIDs) > 0 {
		var endpoints []EgressEndpoint
		if tx.Where("id IN ?", endpointIDs).Find(&endpoints).Error != nil {
			return ErrProxyStorage
		}
		if len(endpoints) != len(endpointIDs) || slices.ContainsFunc(endpoints, func(endpoint EgressEndpoint) bool {
			return !endpoint.Enabled || !egressEndpointKindAllowed(endpoint.Kind)
		}) {
			return ErrEgressInvalid
		}
	}
	if tx.Where("group_id = ?", groupID).Delete(&EgressGroupMember{}).Error != nil {
		return ErrProxyStorage
	}
	for _, endpointID := range endpointIDs {
		if tx.Create(&EgressGroupMember{GroupId: groupID, EndpointId: endpointID, CreatedAt: now}).Error != nil {
			return ErrProxyStorage
		}
	}
	return nil
}

// EgressEndpointKind returns the kind of one endpoint, or ErrEgressInvalid.
func GetEgressEndpointKind(tx *gorm.DB, endpointID int) (string, error) {
	var endpoint EgressEndpoint
	if err := tx.Select("id", "kind", "enabled").First(&endpoint, endpointID).Error; err != nil {
		return "", err
	}
	if !endpoint.Enabled {
		return "", ErrEgressInvalid
	}
	return endpoint.Kind, nil
}

func channelReferencesEgressGroup(tx *gorm.DB, groupID int) (bool, error) {
	channels := make([]Channel, 0)
	if err := tx.Select("id", "setting").Where("setting IS NOT NULL AND setting <> ''").Find(&channels).Error; err != nil {
		return false, ErrProxyStorage
	}
	reference := "group:" + strconv.Itoa(groupID)
	for i := range channels {
		var settings struct {
			Refs []string `json:"egress_node_refs"`
		}
		if channels[i].Setting == nil || common.UnmarshalJsonStr(*channels[i].Setting, &settings) != nil {
			return false, ErrEgressConflict
		}
		if slices.Contains(settings.Refs, reference) {
			return true, nil
		}
	}
	return false, nil
}

func UpdateEgressGroup(ctx context.Context, id int, expectedRevision int64, input EgressGroupInput, identity AuthSessionIdentity, audit AuditEventDraft) (*EgressGroup, error) {
	if id <= 0 || expectedRevision <= 0 || input.Name == nil && input.Description == nil && input.Enabled == nil && input.EndpointIDs == nil {
		return nil, ErrEgressInvalid
	}
	name, nameKey, endpointIDs, err := validateEgressGroupInput(input, false)
	if err != nil {
		return nil, err
	}
	var group EgressGroup
	err = egressReferenceTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&group, id).Error; err != nil {
			return err
		}
		if group.Revision != expectedRevision {
			return ErrEgressConflict
		}
		bound, err := channelReferencesEgressGroup(tx, group.Id)
		if err != nil {
			return err
		}
		if bound && (input.Enabled != nil && !*input.Enabled || input.EndpointIDs != nil && len(endpointIDs) == 0) {
			return ErrEgressInUse
		}
		if input.Name != nil {
			group.Name, group.NameKey = name, nameKey
		}
		if input.Description != nil {
			group.Description = *input.Description
		}
		if input.Enabled != nil {
			group.Enabled = *input.Enabled
		}
		if input.Selected != "" {
			if _, ok := validateEgressSelected(input.Selected); !ok {
				return ErrEgressInvalid
			}
			group.Selected, group.Direct = strings.TrimSpace(input.Selected), input.Direct
		}
		group.Revision++
		group.UpdatedAt = time.Now().Unix()
		if err := tx.Save(&group).Error; err != nil {
			if errors.Is(err, gorm.ErrDuplicatedKey) || isDuplicateKeyError(err) {
				return ErrEgressConflict
			}
			return ErrProxyStorage
		}
		if input.EndpointIDs != nil {
			if err := replaceEgressGroupMembers(tx, group.Id, endpointIDs, group.UpdatedAt); err != nil {
				return err
			}
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	}, egressAuditContext{Identity: identity, Draft: audit})
	if err != nil {
		return nil, err
	}
	return &group, nil
}

func DeleteEgressGroup(ctx context.Context, id int, expectedRevision int64, identity AuthSessionIdentity, audit AuditEventDraft) error {
	if id <= 0 || expectedRevision <= 0 {
		return ErrEgressInvalid
	}
	return egressReferenceTransaction(ctx, func(tx *gorm.DB) error {
		var group EgressGroup
		if err := lockForUpdate(tx).First(&group, id).Error; err != nil {
			return err
		}
		if group.Revision != expectedRevision {
			return ErrEgressConflict
		}
		bound, err := channelReferencesEgressGroup(tx, group.Id)
		if err != nil {
			return err
		}
		if bound {
			return ErrEgressInUse
		}
		if tx.Where("group_id = ?", group.Id).Delete(&EgressGroupMember{}).Error != nil || tx.Delete(&group).Error != nil {
			return ErrProxyStorage
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	}, egressAuditContext{Identity: identity, Draft: audit})
}

// selectEgressGroupMember records the selected member of a select group.
// Only the first choice from a client wins; every node reads the same stored
// value, so a switch is cluster-wide and survives restart.
func SelectEgressGroupMember(ctx context.Context, groupID int, member string, direct bool) (*EgressGroup, error) {
	if groupID <= 0 {
		return nil, ErrEgressInvalid
	}
	if _, ok := validateEgressSelected(member); !ok {
		return nil, ErrEgressInvalid
	}
	var group EgressGroup
	err := egressTransaction(ctx, func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).First(&group, groupID).Error; err != nil {
			return err
		}
		if group.Kind != "select" {
			return ErrEgressInvalid
		}
		trimmed := strings.TrimSpace(member)
		if direct && !strings.EqualFold(trimmed, "DIRECT") {
			return ErrEgressInvalid
		}
		if group.SourceSubscriptionId > 0 && !egressSelectMemberAllowedTx(tx, group, trimmed) {
			return ErrEgressInvalid
		}
		if group.Selected == trimmed && group.Direct == direct {
			return nil
		}
		// A DIRECT choice never makes a landing chain dial out directly; the
		// group records it so callers can surface it as 直连 and refuse to route.
		group.Selected, group.Direct = trimmed, direct
		group.Revision++
		group.UpdatedAt = time.Now().Unix()
		if tx.Save(&group).Error != nil {
			return ErrProxyStorage
		}
		if bumpSyncTopic(tx, SyncTopicEgress) != nil {
			return ErrProxyStorage
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &group, nil
}

// egressSelectMemberAllowedTx reports whether member is a valid choice for a
// synced select group: DIRECT, one of the source group's literal members, a
// nested group in the same subscription, or a name pulled from a provider.
func egressSelectMemberAllowedTx(tx *gorm.DB, group EgressGroup, member string) bool {
	if strings.EqualFold(member, "DIRECT") {
		return true
	}
	var subscription ProxySubscription
	if tx.Select("id", "groups").First(&subscription, group.SourceSubscriptionId).Error != nil {
		return false
	}
	var groups []struct {
		Name    string   `json:"name"`
		Proxies []string `json:"proxies"`
		Use     []string `json:"use"`
	}
	if common.UnmarshalJsonStr(subscription.Groups, &groups) != nil {
		return false
	}
	names := map[string]bool{}
	allGroups := map[string]bool{}
	for _, source := range groups {
		allGroups[source.Name] = true
	}
	for _, source := range groups {
		if strings.EqualFold(source.Name, group.SourceName) {
			for _, proxy := range source.Proxies {
				names[proxy] = true
			}
		}
	}
	if names[member] || allGroups[member] {
		return true
	}
	for _, source := range groups {
		if strings.EqualFold(source.Name, group.SourceName) && len(source.Use) > 0 {
			return true
		}
	}
	return false
}

// validateEgressSelected bounds a group's selected member name.
func validateEgressSelected(member string) (string, bool) {
	trimmed := strings.TrimSpace(member)
	if trimmed == "" || utf8.RuneCountInString(trimmed) > 255 || !utf8.ValidString(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", false
	}
	return trimmed, true
}

func ListEgressGroups(ctx context.Context, offset, limit int) ([]EgressGroup, int64, error) {
	if DB == nil || offset < 0 || limit < 0 {
		return nil, 0, ErrEgressInvalid
	}
	query := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Model(&EgressGroup{})
	var total int64
	if query.Count(&total).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	groups := make([]EgressGroup, 0)
	if query.Order("id").Offset(offset).Limit(max(1, min(limit, 100))).Find(&groups).Error != nil {
		return nil, 0, ErrProxyStorage
	}
	return groups, total, nil
}

func GetEgressEndpoint(ctx context.Context, id int) (*EgressEndpoint, error) {
	if id <= 0 || DB == nil {
		return nil, ErrEgressInvalid
	}
	var endpoint EgressEndpoint
	if err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).First(&endpoint, id).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, ErrProxyStorage
	}
	return &endpoint, nil
}

func EgressEndpointGroupIDs(ctx context.Context, endpointID int) ([]int, error) {
	if endpointID <= 0 || DB == nil {
		return nil, ErrEgressInvalid
	}
	ids := make([]int, 0)
	if err := DB.WithContext(ctx).Model(&EgressGroupMember{}).Where("endpoint_id = ?", endpointID).Order("group_id").Pluck("group_id", &ids).Error; err != nil {
		return nil, ErrProxyStorage
	}
	return ids, nil
}

type EgressBindingCountSnapshot struct {
	Endpoint map[int]int64
	Group    map[int]int64
}

// GetEgressBindingCounts counts distinct channel rows that refer to endpoints
// directly or through groups. It is a management projection; runtime selection
// never calls it.
func GetEgressBindingCounts(ctx context.Context) (EgressBindingCountSnapshot, int64, error) {
	counts := EgressBindingCountSnapshot{Endpoint: map[int]int64{}, Group: map[int]int64{}}
	if DB == nil {
		return counts, 0, ErrProxyStorage
	}
	var channels []Channel
	if err := DB.WithContext(ctx).Select("id", "setting").Where("setting IS NOT NULL AND setting <> ''").Find(&channels).Error; err != nil {
		return counts, 0, ErrProxyStorage
	}
	groupChannels := make(map[int]map[int]struct{})
	endpointChannels := make(map[int]map[int]struct{})
	for i := range channels {
		var payload struct {
			Refs []string `json:"egress_node_refs"`
		}
		if channels[i].Setting == nil || common.UnmarshalJsonStr(*channels[i].Setting, &payload) != nil {
			return counts, 0, ErrEgressConflict
		}
		seenEndpoints := map[int]struct{}{}
		seenGroups := map[int]struct{}{}
		for _, ref := range payload.Refs {
			kind, rawID, ok := strings.Cut(ref, ":")
			if !ok {
				continue
			}
			id, err := strconv.Atoi(rawID)
			if err != nil || id <= 0 {
				continue
			}
			switch kind {
			case "member":
				if _, exists := seenEndpoints[id]; !exists {
					seenEndpoints[id] = struct{}{}
					if endpointChannels[id] == nil {
						endpointChannels[id] = make(map[int]struct{})
					}
					endpointChannels[id][channels[i].Id] = struct{}{}
				}
			case "group":
				if _, exists := seenGroups[id]; !exists {
					seenGroups[id] = struct{}{}
					if groupChannels[id] == nil {
						groupChannels[id] = make(map[int]struct{})
					}
					groupChannels[id][channels[i].Id] = struct{}{}
				}
			}
		}
	}
	groupIDs := make([]int, 0, len(groupChannels))
	for groupID := range groupChannels {
		groupIDs = append(groupIDs, groupID)
	}
	if len(groupIDs) > 0 {
		var members []EgressGroupMember
		if err := DB.WithContext(ctx).Where("group_id IN ?", groupIDs).Find(&members).Error; err != nil {
			return counts, 0, ErrProxyStorage
		}
		for _, member := range members {
			for channelID := range groupChannels[member.GroupId] {
				if endpointChannels[member.EndpointId] == nil {
					endpointChannels[member.EndpointId] = make(map[int]struct{})
				}
				endpointChannels[member.EndpointId][channelID] = struct{}{}
			}
		}
	}
	for endpointID, channelIDs := range endpointChannels {
		counts.Endpoint[endpointID] = int64(len(channelIDs))
	}
	for groupID, channelIDs := range groupChannels {
		counts.Group[groupID] = int64(len(channelIDs))
	}
	return counts, int64(len(channels)), nil
}

// EgressGroupEndpointIDs returns unique endpoint identities in stable ID order.
func EgressGroupEndpointIDs(ctx context.Context, groupID int) ([]int, error) {
	if groupID <= 0 || DB == nil {
		return nil, ErrEgressInvalid
	}
	ids := make([]int, 0)
	if err := DB.WithContext(ctx).Model(&EgressGroupMember{}).Where("group_id = ?", groupID).Order("endpoint_id").Pluck("endpoint_id", &ids).Error; err != nil {
		return nil, ErrProxyStorage
	}
	return ids, nil
}
