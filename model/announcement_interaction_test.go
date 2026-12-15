package model

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestAnnouncementInteractionDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "announcements.db"))
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN not configured")
				}
				driver = mysql.Open(dsn)
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN not configured")
				}
				driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
			}
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "ann_test_"}})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			previousDB := DB
			DB = db
			t.Cleanup(func() {
				DB = previousDB
				assert.NoError(t, db.Migrator().DropTable(&AnnouncementInteraction{}))
				assert.NoError(t, pool.Close())
			})
			require.NoError(t, db.Migrator().DropTable(&AnnouncementInteraction{}))
			for range 2 {
				require.NoError(t, db.AutoMigrate(&AnnouncementInteraction{}))
			}

			t.Run("repeat reads preserve the first read and an existing like", func(t *testing.T) {
				require.NoError(t, MarkAnnouncementRead(11, 101))
				var first AnnouncementInteraction
				require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 11, 101).First(&first).Error)
				assert.Positive(t, first.Id)
				assert.Positive(t, first.ReadAt)
				assert.False(t, first.Liked)
				assert.Equal(t, first.ReadAt, first.UpdatedAt)

				// Fixed persisted times catch overwrites without sleeps or a clock mock.
				first.ReadAt, first.UpdatedAt, first.Liked = 123, 456, true
				require.NoError(t, db.Model(&AnnouncementInteraction{}).Where("id = ?", first.Id).
					UpdateColumns(map[string]any{"read_at": first.ReadAt, "updated_at": first.UpdatedAt, "liked": first.Liked}).Error)
				for range 2 {
					require.NoError(t, MarkAnnouncementRead(11, 101))
				}
				var repeated AnnouncementInteraction
				require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 11, 101).First(&repeated).Error)
				assert.Equal(t, first, repeated)
				stats, err := GetAnnouncementStats([]int{11}, 101)
				require.NoError(t, err)
				assert.Equal(t, map[int]AnnouncementStats{11: {Reads: 1, Likes: 1, LikedByMe: true}}, stats)
			})

			t.Run("first read of a like-only row keeps the like", func(t *testing.T) {
				require.NoError(t, SetAnnouncementLike(12, 101, true))
				var liked AnnouncementInteraction
				require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 12, 101).First(&liked).Error)
				assert.Zero(t, liked.ReadAt)
				require.NoError(t, db.Model(&AnnouncementInteraction{}).Where("id = ?", liked.Id).UpdateColumn("updated_at", 1).Error)
				require.NoError(t, MarkAnnouncementRead(12, 101))
				var read AnnouncementInteraction
				require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 12, 101).First(&read).Error)
				assert.Equal(t, liked.Id, read.Id)
				assert.True(t, read.Liked)
				assert.Positive(t, read.ReadAt)
				assert.Equal(t, read.ReadAt, read.UpdatedAt)
				assert.Greater(t, read.UpdatedAt, int64(1))
			})

			t.Run("like and unlike are idempotent and never mark a read", func(t *testing.T) {
				for _, liked := range []bool{false, false, true, true, false, false} {
					require.NoError(t, SetAnnouncementLike(21, 101, liked))
					stats, err := GetAnnouncementStats([]int{21}, 101)
					require.NoError(t, err)
					var likes int64
					if liked {
						likes = 1
					}
					assert.Equal(t, map[int]AnnouncementStats{21: {Likes: likes, LikedByMe: liked}}, stats)
				}
				for _, liked := range []bool{false, true} {
					require.NoError(t, SetAnnouncementLike(21, 101, liked))
					require.NoError(t, db.Model(&AnnouncementInteraction{}).
						Where("announcement_id = ? AND user_id = ?", 21, 101).
						UpdateColumns(map[string]any{"read_at": int64(123), "updated_at": int64(456)}).Error)
					require.NoError(t, SetAnnouncementLike(21, 101, liked))
					var unchanged AnnouncementInteraction
					require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 21, 101).First(&unchanged).Error)
					assert.Equal(t, int64(123), unchanged.ReadAt)
					assert.Equal(t, int64(456), unchanged.UpdatedAt)
					assert.Equal(t, liked, unchanged.Liked)
				}
				require.NoError(t, SetAnnouncementLike(21, 101, false))
				var unliked AnnouncementInteraction
				require.NoError(t, db.Where("announcement_id = ? AND user_id = ?", 21, 101).First(&unliked).Error)
				assert.Equal(t, int64(123), unliked.ReadAt)
				assert.False(t, unliked.Liked)
				assert.Greater(t, unliked.UpdatedAt, int64(456))
			})

			t.Run("aggregate counts are scoped to requested ids and the viewer", func(t *testing.T) {
				require.NoError(t, db.Create(&[]AnnouncementInteraction{
					{AnnouncementId: 31, UserId: 101, ReadAt: 123, Liked: true},
					{AnnouncementId: 31, UserId: 102, ReadAt: 456},
					{AnnouncementId: 31, UserId: 103, Liked: true},
					{AnnouncementId: 32, UserId: 101},
					{AnnouncementId: 33, UserId: 101, ReadAt: 789, Liked: true},
				}).Error)
				for _, viewer := range []int{101, 102, 103, 0} {
					stats, err := GetAnnouncementStats([]int{31, 32, 31, 999}, viewer)
					require.NoError(t, err)
					assert.Equal(t, map[int]AnnouncementStats{
						31: {Reads: 2, Likes: 2, LikedByMe: viewer == 101 || viewer == 103},
						32: {},
					}, stats, "unrequested and unknown IDs must be omitted")
				}
				stats, err := GetAnnouncementStats(nil, 0)
				require.NoError(t, err)
				assert.Empty(t, stats)
			})

			t.Run("migration preserves interactions and pair uniqueness", func(t *testing.T) {
				original := AnnouncementInteraction{AnnouncementId: 41, UserId: 101, ReadAt: 123, Liked: true, UpdatedAt: 456}
				require.NoError(t, db.Create(&original).Error)
				for range 2 {
					require.NoError(t, db.AutoMigrate(&AnnouncementInteraction{}))
				}
				var saved AnnouncementInteraction
				require.NoError(t, db.First(&saved, original.Id).Error)
				assert.Equal(t, original, saved)
				assert.Error(t, db.Create(&AnnouncementInteraction{AnnouncementId: 41, UserId: 101}).Error)
				require.NoError(t, MarkAnnouncementRead(41, 102))
				require.NoError(t, MarkAnnouncementRead(42, 101))
			})

			t.Run("invalid identities and oversized stats queries are rejected", func(t *testing.T) {
				for _, identity := range [][2]int{{0, 101}, {-1, 101}, {51, 0}, {51, -1}} {
					assert.Error(t, MarkAnnouncementRead(identity[0], identity[1]))
					assert.Error(t, SetAnnouncementLike(identity[0], identity[1], true))
				}
				ids := make([]int, 101)
				for i := range ids {
					ids[i] = 1000 + i
				}
				stats, err := GetAnnouncementStats(ids[:100], 101)
				require.NoError(t, err)
				assert.Empty(t, stats)
				for _, invalid := range [][]int{ids, {0}, {-1}} {
					_, err := GetAnnouncementStats(invalid, 101)
					assert.Error(t, err)
				}
				_, err = GetAnnouncementStats([]int{51}, -1)
				assert.Error(t, err)
			})
		})
	}
}
