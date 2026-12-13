package model

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

// NoticeInteraction retains independent first-read and desired-like state for
// one user and content revision. Historical revisions remain after publication.
type NoticeInteraction struct {
	Id         int    `json:"id" gorm:"primaryKey"`
	NoticeHash string `json:"notice_hash" gorm:"type:varchar(64);not null;uniqueIndex:,composite:notice_user,priority:1"`
	UserId     int    `json:"user_id" gorm:"not null;uniqueIndex:,composite:notice_user,priority:2"`
	ReadAt     int64  `json:"read_at" gorm:"type:bigint;not null"`
	Liked      bool   `json:"liked" gorm:"not null"`
	UpdatedAt  int64  `json:"updated_at" gorm:"type:bigint;not null;autoCreateTime:false;autoUpdateTime:false"`
}

type NoticeStats struct {
	NoticeHash string `json:"notice_hash"`
	Reads      int64  `json:"reads"`
	Likes      int64  `json:"likes"`
	ReadByMe   bool   `json:"read_by_me"`
	LikedByMe  bool   `json:"liked_by_me"`
}

var (
	ErrNoticeNotFound         = errors.New("notice not found")
	ErrNoticeRevisionMismatch = errors.New("notice revision mismatch")
)

// NoticeContentHash uses ECMAScript String.trim whitespace, including BOM and
// excluding U+0085, so it agrees with the browser SHA-256 UTF-8 contract.
func NoticeContentHash(content string) string {
	content = strings.TrimFunc(content, func(r rune) bool {
		switch r {
		case 0x0009, 0x000a, 0x000b, 0x000c, 0x000d, 0x0020, 0x00a0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
			return true
		default:
			return r >= 0x2000 && r <= 0x200a
		}
	})
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// GetNoticeStats reads the committed Notice rather than a delayed process-local
// publication. No viewer identifiers are included in the public projection.
func GetNoticeStats(ctx context.Context, userID int) (NoticeStats, error) {
	return noticeInteractionSnapshot(ctx, userID, "", nil, false)
}

func MarkNoticeRead(ctx context.Context, hash string, userID int) (NoticeStats, error) {
	return noticeInteractionSnapshot(ctx, userID, hash, nil, true)
}

func SetNoticeLike(ctx context.Context, hash string, userID int, liked bool) (NoticeStats, error) {
	return noticeInteractionSnapshot(ctx, userID, hash, &liked, true)
}

func noticeInteractionSnapshot(ctx context.Context, userID int, expectedHash string, liked *bool, write bool) (NoticeStats, error) {
	if userID < 0 || (write && userID == 0) {
		return NoticeStats{}, common.NewMessage("Invalid parameters")
	}
	var result NoticeStats
	err := DB.WithContext(ctx).Session(&gorm.Session{Logger: logger.Discard}).Transaction(func(tx *gorm.DB) error {
		// Reserve the SQLite writer before reading the revision so a concurrent
		// option update cannot invalidate this transaction's read snapshot.
		if write && common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			if err := tx.Model(&Option{}).Where(map[string]any{"key": "Notice"}).UpdateColumn("value", gorm.Expr("value")).Error; err != nil {
				return err
			}
		}
		query := tx
		if write {
			query = lockForUpdate(query)
		}
		var option Option
		if err := query.Where(&Option{Key: "Notice"}).Take(&option).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrNoticeNotFound
			}
			return err
		}
		hash := NoticeContentHash(option.Value)
		if hash == NoticeContentHash("") {
			return ErrNoticeNotFound
		}
		if write && hash != expectedHash {
			return ErrNoticeRevisionMismatch
		}
		if write {
			now := common.GetTimestamp()
			interaction := NoticeInteraction{NoticeHash: hash, UserId: userID, UpdatedAt: now}
			updated := clause.Column{Table: clause.CurrentTable, Name: "updated_at"}
			var updates clause.Set
			if liked == nil {
				interaction.ReadAt = now
				read := clause.Column{Table: clause.CurrentTable, Name: "read_at"}
				// MySQL evaluates assignments in order: inspect the previous
				// first-read time before assigning the new one.
				updates = clause.Set{
					{Column: clause.Column{Name: "updated_at"}, Value: gorm.Expr("CASE WHEN ? = 0 THEN ? ELSE ? END", read, now, updated)},
					{Column: clause.Column{Name: "read_at"}, Value: gorm.Expr("CASE WHEN ? = 0 THEN ? ELSE ? END", read, now, read)},
				}
			} else {
				interaction.Liked = *liked
				previous := clause.Column{Table: clause.CurrentTable, Name: "liked"}
				updates = clause.Set{
					{Column: clause.Column{Name: "updated_at"}, Value: gorm.Expr("CASE WHEN ? = ? THEN ? ELSE ? END", previous, *liked, updated, now)},
					{Column: clause.Column{Name: "liked"}, Value: *liked},
				}
			}
			if err := tx.Clauses(clause.OnConflict{
				Columns:   []clause.Column{{Name: "notice_hash"}, {Name: "user_id"}},
				DoUpdates: updates,
			}).Create(&interaction).Error; err != nil {
				return err
			}
		}
		var aggregate struct{ ReadCount, LikeCount, ReadByMe, LikedByMe int64 }
		if err := tx.Model(&NoticeInteraction{}).Select(`
			COALESCE(SUM(CASE WHEN read_at > 0 THEN 1 ELSE 0 END),0) AS read_count,
			COALESCE(SUM(CASE WHEN liked = ? THEN 1 ELSE 0 END),0) AS like_count,
			COALESCE(MAX(CASE WHEN user_id = ? AND read_at > 0 THEN 1 ELSE 0 END),0) AS read_by_me,
			COALESCE(MAX(CASE WHEN user_id = ? AND liked = ? THEN 1 ELSE 0 END),0) AS liked_by_me`, true, userID, userID, true).
			Where("notice_hash = ?", hash).Find(&aggregate).Error; err != nil {
			return err
		}
		result = NoticeStats{
			NoticeHash: hash, Reads: aggregate.ReadCount, Likes: aggregate.LikeCount,
			ReadByMe: userID > 0 && aggregate.ReadByMe != 0, LikedByMe: userID > 0 && aggregate.LikedByMe != 0,
		}
		return nil
	})
	if err != nil {
		return NoticeStats{}, err
	}
	return result, nil
}
