package model

import (
	"encoding/hex"
	"errors"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// C4: the synchronous flagged-message list.
//
// A message confirmed as violating blocks the same content without an AI call.
// Because this list is global and sits on the relay hot path, admission is gated
// by evidence the caller cannot manufacture:
//
//   - A contextual or multi-turn finding is never admitted. It stays evidence on
//     its session and turn and only contributes to suspicion. Otherwise an
//     abusive session could poison the list with a benign continuation such as
//     "continue" and block ordinary users who send those same words.
//   - An automatic admission needs a self-contained verdict AND the minimum
//     length below. The verdict comes from the guarded reviewer's trusted result,
//     never from a boolean the relay passes in, so this function does not accept
//     "trust me" input: it accepts a verdict that carries the reviewer identity
//     that produced it.
//   - A root-confirmed admission requires a live root actor. A caller-supplied
//     user id is not authority; the caller must pass an actor resolved from the
//     authenticated request, and only RoleRootUser qualifies.
//
// The table stores one-way fingerprints. Message text is never stored, returned
// or logged here; the fingerprint is the identity the R10 message hashing
// supplies and this file deliberately knows nothing about how it was computed.
const (
	// PrehashSourceReviewer is an admission produced by the guarded reviewer's
	// self-contained verdict.
	PrehashSourceReviewer = "reviewer"
	// PrehashSourceRoot is an admission an authenticated root administrator made.
	PrehashSourceRoot = "root"

	// PrehashMinimumSelfContainedRunes is the shortest self-contained message a
	// trusted verdict may add. It is a policy floor that keeps short
	// acknowledgements out of the global list, not a measured threshold.
	PrehashMinimumSelfContainedRunes = 64
)

var (
	ErrPrehashNotSelfContained   = errors.New("prehash admission requires a self-contained verdict")
	ErrPrehashTooShort           = errors.New("prehash admission requires a message above the minimum length")
	ErrPrehashFingerprintInvalid = errors.New("prehash fingerprint is invalid")
	ErrPrehashSourceInvalid      = errors.New("prehash admission source is invalid")
	ErrPrehashRootRequired       = errors.New("prehash admission requires a root administrator")
)

// PrehashBlockedMessage is one globally blocked message identity. It carries no
// message text, no credential and no session identity.
type PrehashBlockedMessage struct {
	Fingerprint     string `json:"-" gorm:"column:fingerprint;type:varchar(64);primaryKey"`
	Category        string `json:"category" gorm:"column:category;type:varchar(64);not null"`
	Source          string `json:"source" gorm:"column:source;type:varchar(16);not null"`
	EvidenceEventID string `json:"evidence_event_id,omitempty" gorm:"column:evidence_event_id;type:varchar(64)"`
	ConfirmedBy     int    `json:"-" gorm:"column:confirmed_by;type:int;not null;default:0"`
	CreatedAt       int64  `json:"created_at" gorm:"column:created_at;bigint;not null;index"`
}

func (PrehashBlockedMessage) TableName() string {
	return "prehash_blocked_messages"
}

// PrehashReviewerVerdict is the guarded reviewer's trusted classification of one
// message. It exists so the gate reads a verdict object rather than a bare
// boolean: a caller that has no reviewer verdict cannot construct this.
type PrehashReviewerVerdict struct {
	SelfContained bool
	Length        int
	Category      string
}

// PrehashAdmission is one request to add a message identity to the global list.
// Source selects which evidence the gate requires; the other fields are ignored.
type PrehashAdmission struct {
	Fingerprint string
	Source      string

	// Required for PrehashSourceReviewer.
	Verdict PrehashReviewerVerdict

	// Required for PrehashSourceRoot: the actor resolved from the authenticated
	// request, not a value the caller may invent.
	ActorRole   int
	ActorUserID int

	EvidenceEventID string
	Now             int64
}

// AdmitPrehashMessage adds one identity after applying the gate that matches the
// admission source.
func AdmitPrehashMessage(admission PrehashAdmission) error {
	fingerprint := admission.Fingerprint
	if !validPrehashFingerprint(fingerprint) {
		return ErrPrehashFingerprintInvalid
	}
	var category string
	var confirmedBy int
	switch admission.Source {
	case PrehashSourceReviewer:
		if !admission.Verdict.SelfContained {
			return ErrPrehashNotSelfContained
		}
		if admission.Verdict.Length < PrehashMinimumSelfContainedRunes {
			return ErrPrehashTooShort
		}
		category = admission.Verdict.Category
	case PrehashSourceRoot:
		// A root confirmation is authoritative only for an actual root actor.
		// Any other role, including an administrator, needs the reviewer path.
		if admission.ActorRole < common.RoleRootUser || admission.ActorUserID <= 0 {
			return ErrPrehashRootRequired
		}
		category = admission.Verdict.Category
		confirmedBy = admission.ActorUserID
	default:
		return ErrPrehashSourceInvalid
	}
	if DB == nil {
		return errors.New("database is not initialized")
	}
	now := admission.Now
	if now <= 0 {
		now = common.GetTimestamp()
	}
	row := PrehashBlockedMessage{
		Fingerprint:     fingerprint,
		Category:        truncatePrehashField(category, 64),
		Source:          admission.Source,
		EvidenceEventID: truncatePrehashField(admission.EvidenceEventID, 64),
		ConfirmedBy:     confirmedBy,
		CreatedAt:       now,
	}
	// A repeated confirmation is not an error and must not move the original
	// timestamps: the first decision keeps its provenance.
	return DB.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "fingerprint"}},
		DoNothing: true,
	}).Create(&row).Error
}

// MatchPrehashMessage reports whether a message identity is globally blocked.
// The relay calls this before any review request; an empty fingerprint never
// matches, so a request without message identity is never blocked by accident.
func MatchPrehashMessage(fingerprint string) (PrehashBlockedMessage, bool, error) {
	if !validPrehashFingerprint(fingerprint) || DB == nil {
		return PrehashBlockedMessage{}, false, nil
	}
	var entry PrehashBlockedMessage
	err := DB.Where("fingerprint = ?", fingerprint).Take(&entry).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return PrehashBlockedMessage{}, false, nil
	}
	if err != nil {
		return PrehashBlockedMessage{}, false, err
	}
	return entry, true, nil
}

// ListPrehashMessages returns the newest entries for the Risk control list.
func ListPrehashMessages(limit int) ([]PrehashBlockedMessage, error) {
	if DB == nil {
		return nil, errors.New("database is not initialized")
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	entries := make([]PrehashBlockedMessage, 0, limit)
	err := DB.Order("created_at DESC").Limit(limit).Find(&entries).Error
	return entries, err
}

// DeletePrehashMessages removes the given identities for an authenticated root
// actor. Deleting a fingerprint that is not listed is not an error, so an
// operator can retry a stale selection.
func DeletePrehashMessages(fingerprints []string, actorRole int) (int64, error) {
	if actorRole < common.RoleRootUser {
		return 0, ErrPrehashRootRequired
	}
	if DB == nil {
		return 0, errors.New("database is not initialized")
	}
	cleaned := make([]string, 0, len(fingerprints))
	for _, fingerprint := range fingerprints {
		if validPrehashFingerprint(fingerprint) && !slices.Contains(cleaned, fingerprint) {
			cleaned = append(cleaned, fingerprint)
		}
	}
	if len(cleaned) == 0 {
		return 0, nil
	}
	result := DB.Where("fingerprint IN ?", cleaned).Delete(&PrehashBlockedMessage{})
	return result.RowsAffected, result.Error
}

// ClearPrehashMessages removes every entry for an authenticated root actor.
func ClearPrehashMessages(actorRole int) (int64, error) {
	if actorRole < common.RoleRootUser {
		return 0, ErrPrehashRootRequired
	}
	if DB == nil {
		return 0, errors.New("database is not initialized")
	}
	result := DB.Where("fingerprint <> ?", "").Delete(&PrehashBlockedMessage{})
	return result.RowsAffected, result.Error
}

func truncatePrehashField(value string, max int) string {
	value = strings.TrimSpace(value)
	runes := []rune(value)
	if len(runes) <= max {
		return value
	}
	return string(runes[:max])
}

func validPrehashFingerprint(fingerprint string) bool {
	if len(fingerprint) != hex.EncodedLen(32) {
		return false
	}
	var decoded [32]byte
	_, err := hex.Decode(decoded[:], []byte(fingerprint))
	return err == nil
}
