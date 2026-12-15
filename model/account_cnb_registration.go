package model

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// CNBRegistration is the live binding, not a replacement for the encrypted
// import document. AccountID is an existing local ID, never a remote selector.
type CNBRegistration struct {
	AccountID      int    `gorm:"primaryKey;autoIncrement:false"`
	Org            string `gorm:"type:varchar(200);not null"`
	OrgKey         string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Repo           string `gorm:"type:varchar(400);not null"`
	SourceHash     string `gorm:"type:char(64);not null" json:"-"`
	Verifier       string `gorm:"type:char(64);not null;uniqueIndex" json:"-"`
	Generation     int64  `gorm:"not null"`
	Endpoint       string `gorm:"type:varchar(128);not null"`
	Revision       int64  `gorm:"not null"`
	RegisteredAt   int64  `gorm:"not null"`
	CallbackCount  int64  `gorm:"not null"`
	RelayReceipts  string `gorm:"type:text;not null" json:"-"`
	PublishPending bool   `gorm:"not null" json:"-"`
	ProbePending   bool   `gorm:"not null" json:"-"`
}

// CNBRegistrationNotice is an immutable, secret-free snapshot for the binding
// and probe workers. Both versions are needed: rotation need not move the URI.
type CNBRegistrationNotice struct {
	AccountID  int
	Org        string
	Endpoint   string
	Revision   int64
	Generation int64
}

func (row CNBRegistration) notice() CNBRegistrationNotice {
	return CNBRegistrationNotice{AccountID: row.AccountID, Org: row.Org, Endpoint: row.Endpoint,
		Revision: row.Revision, Generation: row.Generation}
}

// CallbackCount is per credential generation and advances even on keepalives.
// Enrollment must observe a new callback, not just a pre-existing endpoint.
type CNBRegistrationObservation struct {
	CNBRegistrationNotice
	RegisteredAt  int64
	CallbackCount int64
}

func (row CNBRegistration) observation() CNBRegistrationObservation {
	return CNBRegistrationObservation{CNBRegistrationNotice: row.notice(), RegisteredAt: row.RegisteredAt, CallbackCount: row.CallbackCount}
}

// CNBRegistrationGrant is only a pre-body authentication snapshot. It cannot
// authorize a write without a second comparison against the locked binding.
type CNBRegistrationGrant struct {
	accountID  int
	generation int64
	verifier   string
	ip         string
}

func AuthenticateCNBRegistration(ctx context.Context, verifier, ip string) (CNBRegistrationGrant, error) {
	if DB == nil || len(verifier) != 64 {
		return CNBRegistrationGrant{}, ErrAccountStorage
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var row CNBRegistration
	result := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).
		Select("account_id", "generation", "verifier").Where("verifier = ?", verifier).Limit(1).Find(&row)
	if result.Error != nil {
		return CNBRegistrationGrant{}, ErrAccountStorage
	}
	var stored [64]byte
	copy(stored[:], row.Verifier)
	if subtle.ConstantTimeCompare(stored[:], []byte(verifier)) != 1 || row.AccountID <= 0 || row.Generation <= 0 {
		return CNBRegistrationGrant{}, ErrAccountConflict
	}
	return CNBRegistrationGrant{accountID: row.AccountID, generation: row.Generation, verifier: verifier, ip: ip}, nil
}

// The native source decoder belongs to service. It projects only validated
// metadata and checks for credential echoes without disclosing the document.
type CNBSourceIdentity func(account *Account, endpoint string) (org, repo string, err error)

func cnbDigest(value string) string {
	sum := sha256.Sum256([]byte(value))
	return hex.EncodeToString(sum[:])
}

// All writers lock in account -> integration order. A no-row write reserves
// the SQLite writer before the first read even on a deferred connection.
func withCNBRegistration(ctx context.Context, accountID int, provision bool, apply func(*gorm.DB, *Account, *CNBRegistration) error) error {
	if DB == nil {
		return ErrAccountStorage
	}
	if accountID <= 0 {
		return ErrAccountConflict
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&CNBRegistration{}).Where("1 = 0").UpdateColumn("account_id", gorm.Expr("account_id")).Error; err != nil {
				return ErrAccountStorage
			}
		}
		var account Account
		if err := lockForUpdate(tx).Select("id", "platform", "type", "credentials").First(&account, accountID).Error; err != nil {
			return err
		}
		if account.Platform != "cnb" || account.Type != "apikey" || account.Credentials == "" {
			return ErrAccountConflict
		}
		var row CNBRegistration
		err := lockForUpdate(tx).Where("account_id = ?", accountID).Take(&row).Error
		if provision && errors.Is(err, gorm.ErrRecordNotFound) {
			row.AccountID = accountID
		} else if err != nil {
			return err
		} else if row.Generation <= 0 || (!provision && row.SourceHash != cnbDigest(account.Credentials)) {
			return ErrAccountConflict
		}
		return apply(tx, &account, &row)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrAccountInvalid), errors.Is(err, ErrUserSessionInactive):
		return err
	case errors.Is(err, ErrAccountConflict), errors.Is(err, gorm.ErrRecordNotFound), isDuplicateKeyError(err):
		return ErrAccountConflict
	default:
		return ErrAccountStorage
	}
}

func (row *CNBRegistration) audit(tx *gorm.DB, actor *User, ip, outcome string) error {
	params, err := common.Marshal(map[string]any{
		"account_id": row.AccountID, "org": row.Org, "host": strings.TrimPrefix(row.Endpoint, "https://"),
		"generation": row.Generation, "revision": row.Revision, "outcome": outcome,
	})
	if err != nil {
		return ErrAccountStorage
	}
	draft := AuditEventDraft{EventId: common.GetUUID(), Category: AuditCategorySecurity, Success: true,
		Status: http.StatusOK, ParamsJson: string(params), Action: "account.cnb.register", AuthMethod: "cnb_registration",
		Method: http.MethodPost, Route: "/api/account/cnb/register", Ip: ip, Content: "CNB workspace registration"}
	if actor != nil {
		draft.Action, draft.AuthMethod, draft.Content = "account.cnb.rotate", "session", "CNB registration credential rotation"
		draft.ActorUserId, draft.ActorUsername, draft.ActorRole = actor.Id, actor.Username, actor.Role
		draft.Method, draft.Route = "", ""
	}
	if _, err := EnqueueAuditEventTx(tx, draft); err != nil {
		return ErrAccountStorage
	}
	return nil
}

// RotateCNBRegistration never enrolls an imported token. Expected generation
// zero creates the binding; subsequent changes are explicit compare-and-swaps.
func RotateCNBRegistration(ctx context.Context, authorization *AuthFlowAuthorization, accountID int, expected int64, verifier string, inspect CNBSourceIdentity) (CNBRegistrationNotice, error) {
	if authorization == nil || authorization.ProofID <= 0 || authorization.Scope != "admin.account.manage" ||
		strings.HasPrefix(authorization.SessionID, AccessTokenSessionPrefix) || len(verifier) != 64 || inspect == nil {
		return CNBRegistrationNotice{}, ErrUserSessionInactive
	}
	var notice CNBRegistrationNotice
	err := withCNBRegistration(ctx, accountID, true, func(tx *gorm.DB, account *Account, row *CNBRegistration) error {
		if row.Generation != expected || expected == math.MaxInt64 || row.Verifier == verifier {
			return ErrAccountConflict
		}
		if err := ValidateAuthSessionWithTx(tx, authorization.AuthSessionIdentity); err != nil {
			return ErrUserSessionInactive
		}
		var actor User
		if err := lockForUpdate(tx).Select("id", "username", "role").First(&actor, authorization.UserID).Error; err != nil || actor.Role != common.RoleRootUser {
			return ErrUserSessionInactive
		}
		org, repo, err := inspect(account, row.Endpoint)
		if err != nil {
			return err
		}
		if expected != 0 && (row.Org != org || row.Repo != repo) {
			return ErrAccountConflict
		}
		// Only the explicit admin operation inspects other encrypted imports.
		// Never pick a winner by row order; never scan on a public callback.
		var others []Account
		err = tx.Select("id", "platform", "type", "credentials").Where("platform = ? AND id <> ?", "cnb", accountID).
			FindInBatches(&others, 64, func(_ *gorm.DB, _ int) error {
				for i := range others {
					other, _, err := inspect(&others[i], "")
					if err != nil {
						return err
					}
					if strings.EqualFold(other, org) {
						return ErrAccountConflict
					}
				}
				return nil
			}).Error
		if err != nil {
			return err
		}
		// Index a fixed-size normalized key, independent of DB collation and
		// the legacy MySQL index width for a 200-character utf8mb4 slug.
		row.Org, row.OrgKey, row.Repo = org, cnbDigest(strings.ToLower(org)), repo
		row.SourceHash = cnbDigest(account.Credentials)
		row.Verifier, row.Generation = verifier, expected+1
		row.RelayReceipts, row.CallbackCount = "{}", 0
		row.PublishPending, row.ProbePending = row.Endpoint != "", row.Endpoint != ""
		if expected == 0 {
			err = tx.Create(row).Error
		} else {
			err = tx.Model(row).Select("source_hash", "verifier", "generation", "relay_receipts", "callback_count", "publish_pending", "probe_pending").Updates(row).Error
		}
		if err != nil {
			return err
		}
		notice = row.notice()
		return row.audit(tx, &actor, "", "rotated")
	})
	if err != nil {
		return CNBRegistrationNotice{}, err
	}
	return notice, nil
}

// A receipt is scoped to this account and credential generation. The locked
// rotation resets the entire bounded set, never just a node-local cache.
type CNBRelayReceipt struct {
	Source   string
	Revision int64
}

func (row *CNBRegistration) recordRelay(receipt CNBRelayReceipt) (bool, error) {
	if receipt.Source == "" && receipt.Revision == 0 {
		return true, nil
	}
	if len(receipt.Source) != 36 || receipt.Revision <= 0 || receipt.Revision > 1<<53-1 {
		return false, ErrAccountInvalid
	}
	var receipts map[string]int64
	if len(row.RelayReceipts) > 4096 || common.UnmarshalJsonStr(row.RelayReceipts, &receipts) != nil || receipts == nil {
		return false, ErrAccountStorage
	}
	if last, found := receipts[receipt.Source]; found {
		if last >= receipt.Revision {
			return false, nil
		}
	} else if len(receipts) >= 32 {
		return false, ErrAccountInvalid
	}
	receipts[receipt.Source] = receipt.Revision
	encoded, err := common.Marshal(receipts)
	if err != nil {
		return false, ErrAccountStorage
	}
	row.RelayReceipts = string(encoded)
	return true, nil
}

func CommitCNBRegistration(ctx context.Context, grant CNBRegistrationGrant, endpoint string, receipt CNBRelayReceipt, inspect CNBSourceIdentity) (CNBRegistrationObservation, bool, error) {
	var result CNBRegistrationObservation
	var changed bool
	err := withCNBRegistration(ctx, grant.accountID, false, func(tx *gorm.DB, account *Account, row *CNBRegistration) error {
		if subtle.ConstantTimeCompare([]byte(row.Verifier), []byte(grant.verifier)) != 1 || row.Generation != grant.generation {
			return ErrAccountConflict
		}
		org, repo, err := inspect(account, endpoint)
		if err != nil {
			return err
		}
		if org != row.Org || repo != row.Repo {
			return ErrAccountConflict
		}
		apply, err := row.recordRelay(receipt)
		if err != nil {
			return err
		}
		if !apply {
			result = row.observation()
			return row.audit(tx, nil, grant.ip, "duplicate")
		}
		changed = row.Endpoint != endpoint
		if row.CallbackCount == math.MaxInt64 || (changed && row.Revision == math.MaxInt64) {
			return ErrAccountStorage
		}
		outcome := "keepalive"
		if changed {
			row.Endpoint, row.Revision = endpoint, row.Revision+1
			row.PublishPending, row.ProbePending = true, true
			outcome = "changed"
		}
		row.RegisteredAt = max(row.RegisteredAt, time.Now().Unix())
		row.CallbackCount++
		if err := tx.Model(row).Select("endpoint", "revision", "registered_at", "callback_count", "relay_receipts", "publish_pending", "probe_pending").Updates(row).Error; err != nil {
			return ErrAccountStorage
		}
		result = row.observation()
		return row.audit(tx, nil, grant.ip, outcome)
	})
	if err != nil {
		return CNBRegistrationObservation{}, false, err
	}
	return result, changed, nil
}

// CurrentCNBRegistrationObservation lets enrollment and publication consumers
// check current ownership and both fences without obtaining a verifier.
func CurrentCNBRegistrationObservation(ctx context.Context, accountID int) (CNBRegistrationObservation, error) {
	var observation CNBRegistrationObservation
	err := withCNBRegistration(ctx, accountID, false, func(_ *gorm.DB, _ *Account, row *CNBRegistration) error {
		observation = row.observation()
		return nil
	})
	return observation, err
}

// PendingCNBRegistrations supports recovery after a crash or a full wake-up
// queue. Revalidate against CurrentCNBRegistrationObservation before applying.
func PendingCNBRegistrations(ctx context.Context, afterID, limit int) ([]CNBRegistrationNotice, error) {
	if DB == nil {
		return nil, ErrAccountStorage
	}
	var notices []CNBRegistrationNotice
	err := DB.WithContext(ctx).Model(&CNBRegistration{}).Select("account_id", "org", "endpoint", "revision", "generation").
		Where("account_id > ? AND (publish_pending = ? OR probe_pending = ?)", max(0, afterID), true, true).
		Order("account_id").Limit(max(1, min(256, limit))).Find(&notices).Error
	if err != nil {
		return nil, ErrAccountStorage
	}
	return notices, nil
}

// Acknowledge only after both publication and probe have been applied for this
// exact snapshot. Delivery alone never clears the durable work.
func AcknowledgeCNBRegistration(ctx context.Context, notice CNBRegistrationNotice) error {
	return withCNBRegistration(ctx, notice.AccountID, false, func(tx *gorm.DB, _ *Account, row *CNBRegistration) error {
		if notice.Endpoint == "" || notice != row.notice() {
			return ErrAccountConflict
		}
		return tx.Model(row).Updates(map[string]any{"publish_pending": false, "probe_pending": false}).Error
	})
}
