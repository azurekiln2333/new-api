package model

import (
	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// AnnouncementInteraction keeps reads and likes independent within one row per user.
// ReadAt is zero until the first read; liking an announcement does not mark it read.
type AnnouncementInteraction struct {
	Id             int   `json:"id" gorm:"primaryKey"`
	AnnouncementId int   `json:"announcement_id" gorm:"not null;index;uniqueIndex:,composite:announcement_user,priority:1"`
	UserId         int   `json:"user_id" gorm:"not null;uniqueIndex:,composite:announcement_user,priority:2"`
	ReadAt         int64 `json:"read_at" gorm:"type:bigint;not null"`
	Liked          bool  `json:"liked" gorm:"not null"`
	UpdatedAt      int64 `json:"updated_at" gorm:"type:bigint;not null;autoCreateTime:false;autoUpdateTime:false"`
}

type AnnouncementStats struct {
	Reads     int64 `json:"reads"`
	Likes     int64 `json:"likes"`
	LikedByMe bool  `json:"liked_by_me"`
}

// MarkAnnouncementRead records the first read without changing an existing like.
func MarkAnnouncementRead(announcementID, userID int) error {
	if announcementID <= 0 || userID <= 0 {
		return common.NewMessage("Invalid parameters")
	}
	now := common.GetTimestamp()
	interaction := AnnouncementInteraction{
		AnnouncementId: announcementID,
		UserId:         userID,
		ReadAt:         now,
		UpdatedAt:      now,
	}
	readAt := clause.Column{Table: clause.CurrentTable, Name: "read_at"}
	updatedAt := clause.Column{Table: clause.CurrentTable, Name: "updated_at"}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "announcement_id"}, {Name: "user_id"}},
		// MySQL evaluates assignments in order: inspect the old read_at before
		// assigning it, so the first read also updates a previously like-only row.
		DoUpdates: clause.Set{
			{Column: clause.Column{Name: "updated_at"}, Value: gorm.Expr("CASE WHEN ? = 0 THEN ? ELSE ? END", readAt, now, updatedAt)},
			{Column: clause.Column{Name: "read_at"}, Value: gorm.Expr("CASE WHEN ? = 0 THEN ? ELSE ? END", readAt, now, readAt)},
		},
	}).Create(&interaction).Error
}

// SetAnnouncementLike sets the desired state without changing the first read.
func SetAnnouncementLike(announcementID, userID int, liked bool) error {
	if announcementID <= 0 || userID <= 0 {
		return common.NewMessage("Invalid parameters")
	}

	now := common.GetTimestamp()
	interaction := AnnouncementInteraction{
		AnnouncementId: announcementID,
		UserId:         userID,
		Liked:          liked,
		UpdatedAt:      now,
	}
	likedColumn := clause.Column{Table: clause.CurrentTable, Name: "liked"}
	updatedAt := clause.Column{Table: clause.CurrentTable, Name: "updated_at"}
	return DB.Clauses(clause.OnConflict{
		Columns: []clause.Column{{Name: "announcement_id"}, {Name: "user_id"}},
		DoUpdates: clause.Set{
			{Column: clause.Column{Name: "updated_at"}, Value: gorm.Expr("CASE WHEN ? = ? THEN ? ELSE ? END", likedColumn, liked, updatedAt, now)},
			{Column: clause.Column{Name: "liked"}, Value: liked},
		},
	}).Create(&interaction).Error
}

// GetAnnouncementStats aggregates at most 100 caller-selected announcement IDs.
// IDs without interaction rows are omitted. Callers validate publication and can
// supply zero counts for current announcements that have no interactions yet.
// A zero userID returns counts without a viewer-specific like.
func GetAnnouncementStats(ids []int, userID int) (map[int]AnnouncementStats, error) {
	if len(ids) > 100 || userID < 0 {
		return nil, common.NewMessage("Invalid parameters")
	}
	for _, id := range ids {
		if id <= 0 {
			return nil, common.NewMessage("Invalid parameters")
		}
	}
	stats := make(map[int]AnnouncementStats, len(ids))
	if len(ids) == 0 {
		return stats, nil
	}

	var rows []struct {
		AnnouncementId int
		ReadCount      int64
		LikeCount      int64
		LikedByMe      int64
	}
	err := DB.Model(&AnnouncementInteraction{}).
		Select(`announcement_id,
			SUM(CASE WHEN read_at > 0 THEN 1 ELSE 0 END) AS read_count,
			SUM(CASE WHEN liked = ? THEN 1 ELSE 0 END) AS like_count,
			MAX(CASE WHEN user_id = ? AND liked = ? THEN 1 ELSE 0 END) AS liked_by_me`, true, userID, true).
		Where("announcement_id IN ?", ids).
		Group("announcement_id").
		Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		stats[row.AnnouncementId] = AnnouncementStats{
			Reads:     row.ReadCount,
			Likes:     row.LikeCount,
			LikedByMe: row.LikedByMe != 0,
		}
	}
	return stats, nil
}
