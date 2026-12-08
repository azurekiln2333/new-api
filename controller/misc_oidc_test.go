package controller

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestGetStatusReturnsEffectiveOIDCDisplayName(t *testing.T) {
	settings := system_setting.GetOIDCSettings()
	originalDisplayName := settings.DisplayName
	originalOptionMap := common.OptionMap
	t.Cleanup(func() {
		settings.DisplayName = originalDisplayName
		common.OptionMap = originalOptionMap
	})
	common.OptionMap = map[string]string{}

	tests := []struct {
		name        string
		displayName string
		want        string
	}{
		{
			name:        "custom name is trimmed",
			displayName: "  Acme SSO  ",
			want:        "Acme SSO",
		},
		{
			name:        "whitespace-only name falls back",
			displayName: "   ",
			want:        "OIDC",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			settings.DisplayName = tt.displayName
			response := httptest.NewRecorder()
			context, _ := gin.CreateTestContext(response)
			context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)

			GetStatus(context)

			var payload struct {
				Success bool           `json:"success"`
				Data    map[string]any `json:"data"`
			}
			require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
			require.True(t, payload.Success)
			assert.Equal(t, tt.want, payload.Data["oidc_display_name"])
		})
	}
}

func TestGetStatusSiteStartedAtDatabaseMatrix(t *testing.T) {
	previousDB := model.DB
	t.Cleanup(func() { model.DB = previousDB })
	model.DB = nil
	assert.Zero(t, readStatusSiteStartedAt(t), "an uninitialized site has no launch date")

	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			var driver gorm.Dialector
			switch dialect {
			case "sqlite":
				driver = sqlite.Open(filepath.Join(t.TempDir(), "site-started-at.db"))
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
			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "site_start_test_"}})
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			model.DB = db
			t.Cleanup(func() {
				model.DB = previousDB
				assert.NoError(t, db.Migrator().DropTable(&model.User{}))
				assert.NoError(t, pool.Close())
			})
			require.NoError(t, db.Migrator().DropTable(&model.User{}))
			assert.Zero(t, readStatusSiteStartedAt(t), "a startup query error must not invent a date")
			require.NoError(t, db.AutoMigrate(&model.User{}))
			assert.Zero(t, readStatusSiteStartedAt(t), "an empty user table must stay retryable")
			require.NoError(t, db.Create(&[]model.User{
				{Username: "ordinary-earlier", Password: "site-start-fixture-secret", AffCode: "site-start-common", Role: common.RoleCommonUser, CreatedAt: 5},
				{Username: "unknown-admin-date", Password: "site-start-fixture-secret", AffCode: "site-start-zero", Role: common.RoleAdminUser, CreatedAt: -1},
				{Username: "invalid-admin-date", Password: "site-start-fixture-secret", AffCode: "site-start-negative", Role: common.RoleAdminUser, CreatedAt: -1},
			}).Error)
			// Create's autoCreateTime fills zero values; persist the legacy zero
			// explicitly after insertion so the fixture keeps that boundary.
			require.NoError(t, db.Model(&model.User{}).Where("username = ?", "unknown-admin-date").UpdateColumn("created_at", 0).Error)
			assert.Zero(t, readStatusSiteStartedAt(t), "ordinary accounts and unknown admin dates are not launch dates")
			require.NoError(t, db.Create(&[]model.User{
				{Username: "historical-root", Password: "site-start-fixture-secret", AffCode: "site-start-historical", Role: common.RoleRootUser, CreatedAt: 100, DeletedAt: gorm.DeletedAt{Time: time.Unix(400, 0), Valid: true}},
				{Username: "current-admin", Password: "site-start-fixture-secret", AffCode: "site-start-admin", Role: common.RoleAdminUser, CreatedAt: 200},
				{Username: "current-root", Password: "site-start-fixture-secret", AffCode: "site-start-root", Role: common.RoleRootUser, CreatedAt: 300},
			}).Error)
			assert.Equal(t, int64(100), readStatusSiteStartedAt(t), "the first positive admin timestamp survives soft deletion")

			// Later account edits must not change the launch date already published.
			require.NoError(t, db.Model(&model.User{}).Where("username = ?", "current-admin").UpdateColumn("created_at", 50).Error)
			assert.Equal(t, int64(100), readStatusSiteStartedAt(t))
			require.NoError(t, db.Migrator().DropTable(&model.User{}))
			assert.Equal(t, int64(100), readStatusSiteStartedAt(t), "a cached launch date remains available without the user store")
		})
	}
}

func readStatusSiteStartedAt(t *testing.T) int64 {
	t.Helper()
	response := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(response)
	context.Request = httptest.NewRequest(http.MethodGet, "/api/status", nil)
	GetStatus(context)
	require.Equal(t, http.StatusOK, response.Code)
	var payload struct {
		Success bool                         `json:"success"`
		Data    map[string]common.RawMessage `json:"data"`
	}
	require.NoError(t, common.Unmarshal(response.Body.Bytes(), &payload))
	require.True(t, payload.Success)
	require.Contains(t, payload.Data, "site_started_at")
	var startedAt int64
	require.NoError(t, common.Unmarshal(payload.Data["site_started_at"], &startedAt))
	for _, field := range []string{"username", "password", "email", "users"} {
		assert.NotContains(t, payload.Data, field)
	}
	for _, private := range []string{"ordinary-earlier", "historical-root", "current-admin", "current-root", "site-start-fixture-secret"} {
		assert.NotContains(t, response.Body.String(), private)
	}
	return startedAt
}
