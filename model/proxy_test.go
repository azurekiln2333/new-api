package model

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestProxyStoreDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect == "sqlite" {
				dsn = "local"
				previousPath := common.SQLitePath
				common.SQLitePath = common.SQLiteDSN(filepath.Join(t.TempDir(), "proxies.db"))
				t.Cleanup(func() { common.SQLitePath = previousPath })
			}
			if dsn == "" {
				t.Skip("external proxy database DSN is not configured")
			}
			t.Setenv("PROXY_TEST_DSN", dsn)
			t.Setenv("CRYPTO_SECRET", "synthetic-proxy-store-encryption-key")
			db, databaseType, err := chooseDB("PROXY_TEST_DSN", false)
			require.NoError(t, err)
			pool, err := db.DB()
			require.NoError(t, err)
			pool.SetMaxOpenConns(1)
			previousDB, previousType := DB, common.MainDatabaseType()
			DB = db
			common.SetMainDatabaseType(databaseType)
			tables := []any{&ProxyNode{}, &ProxySubscription{}, &Proxy{}, &EgressEndpoint{}, &EgressGroup{}, &EgressGroupMember{}}
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(tables...))
				DB = previousDB
				common.SetMainDatabaseType(previousType)
				assert.NoError(t, pool.Close())
			})
			require.NoError(t, db.Migrator().DropTable(tables...))
			recorder := &migrationSQLRecorder{}
			migration := db.Session(&gorm.Session{Logger: recorder})
			require.NoError(t, migration.AutoMigrate(tables...))
			recorder.reset()
			require.NoError(t, migration.AutoMigrate(tables...))
			assert.Empty(t, recorder.schemaMutations(), "second fresh startup must not repeat DDL")
			var version string
			versionQuery := "SELECT version()"
			if dialect == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("proxy store engine=%s version=%s", dialect, version)

			t.Run("CRUD_preserves_secrets_defaults_explicit_zero_and_backup_direction", func(t *testing.T) {
				var output bytes.Buffer
				DB = db.Session(&gorm.Session{Logger: logger.New(log.New(&output, "", 0), logger.Config{LogLevel: logger.Info})})
				defer func() { DB = db }()
				backup, err := CreateProxy(t.Context(), ProxyInput{
					Name: common.GetPointer("backup 合成"), Protocol: common.GetPointer("socks5h"),
					Host: common.GetPointer("2001:db8::1"), Port: common.GetPointer(1080),
					Username: common.GetPointer("synthetic-user"), Password: common.GetPointer(" synthetic password | @ : "),
				})
				require.NoError(t, err)
				assert.Positive(t, backup.Id)
				assert.Equal(t, "active", backup.Status)
				assert.Equal(t, "none", backup.FallbackMode)
				assert.Equal(t, 7, backup.ExpiryWarnDays)
				assert.Nil(t, backup.BackupProxyId)
				assert.True(t, strings.HasPrefix(backup.Password, "v2:"))
				opened, err := backup.OpenPassword()
				require.NoError(t, err)
				assert.Equal(t, " synthetic password | @ : ", string(opened), "password bytes must not be trimmed")
				clear(opened)
				primary, err := CreateProxy(t.Context(), ProxyInput{
					Name: common.GetPointer("primary"), Protocol: common.GetPointer("http"), Host: common.GetPointer("proxy.invalid"), Port: common.GetPointer(8080),
					FallbackMode: common.GetPointer("proxy"), BackupProxyId: &backup.Id, ExpiresAt: common.GetPointer(int64(1900000000)), ExpiryWarnDays: common.GetPointer(0),
				})
				require.NoError(t, err)
				assert.Zero(t, primary.ExpiryWarnDays, "explicit zero warning must survive creation")
				changed, err := UpdateProxy(t.Context(), primary.Id, ProxyInput{Name: common.GetPointer("primary renamed"), Status: common.GetPointer("disabled")})
				require.NoError(t, err)
				assert.Equal(t, primary.ExpiresAt, changed.ExpiresAt)
				assert.Equal(t, &backup.Id, changed.BackupProxyId)
				assert.Equal(t, "proxy", changed.FallbackMode)
				assert.Zero(t, changed.ExpiryWarnDays)
				_, err = UpdateProxy(t.Context(), backup.Id, ProxyInput{Password: common.GetPointer("")})
				require.NoError(t, err)
				saved, err := GetProxy(t.Context(), backup.Id)
				require.NoError(t, err)
				assert.Nil(t, saved.BackupProxyId, "backup references are directed, never symmetric")
				opened, err = saved.OpenPassword()
				require.NoError(t, err)
				assert.Equal(t, " synthetic password | @ : ", string(opened), "blank edit keeps the saved password")
				clear(opened)
				encoded, err := common.Marshal(saved)
				require.NoError(t, err)
				assert.NotContains(t, string(encoded), saved.Password)
				assert.NotContains(t, string(encoded), `"password"`)
				assert.NotContains(t, output.String(), "synthetic password")
				assert.NotContains(t, output.String(), backup.Password, "SQL logging is suppressed even with an interpolating debug logger")
				rows, total, err := ListProxies(t.Context(), ProxyFilter{Keyword: "primary", Status: "disabled", Protocol: "http"}, 0, 1)
				require.NoError(t, err)
				require.Len(t, rows, 1)
				assert.EqualValues(t, 1, total)
				assert.Equal(t, primary.Id, rows[0].Id)
				_, err = CreateProxy(t.Context(), ProxyInput{Name: common.GetPointer("primary renamed"), Protocol: common.GetPointer("http"), Host: common.GetPointer("other.invalid"), Port: common.GetPointer(80)})
				assert.Error(t, err, "proxy names used for backup resolution are unique")
				assert.ErrorIs(t, DeleteProxy(t.Context(), backup.Id), ErrProxyInUse, "deleting a referenced backup must not leave a dangling fallback")
				_, err = UpdateProxy(t.Context(), primary.Id, ProxyInput{FallbackMode: common.GetPointer("none"), BackupProxyId: common.GetPointer(0), ExpiresAt: common.GetPointer(int64(0))})
				require.NoError(t, err)
				cleared, err := UpdateProxy(t.Context(), backup.Id, ProxyInput{ClearPassword: true})
				require.NoError(t, err)
				opened, err = cleared.OpenPassword()
				require.NoError(t, err)
				assert.Empty(t, opened)
				clear(opened)
				require.NoError(t, DeleteProxy(t.Context(), primary.Id))
				_, err = GetProxy(t.Context(), primary.Id)
				assert.ErrorIs(t, err, gorm.ErrRecordNotFound)
				var deleted Proxy
				require.NoError(t, db.Unscoped().First(&deleted, primary.Id).Error)
				assert.True(t, deleted.DeletedAt.Valid)
				assert.Empty(t, deleted.Password, "soft deletion erases the secret envelope")
				recreated, err := CreateProxy(t.Context(), ProxyInput{Name: &deleted.Name, Protocol: &deleted.Protocol, Host: &deleted.Host, Port: &deleted.Port})
				require.NoError(t, err, "a deleted proxy name is available for a new proxy")
				assert.NotEqual(t, deleted.Id, recreated.Id)
				for _, name := range []string{"Case proxy", "case proxy"} {
					_, err := CreateProxy(t.Context(), ProxyInput{Name: &name, Protocol: common.GetPointer("http"), Host: common.GetPointer("case.invalid"), Port: common.GetPointer(8080)})
					require.NoError(t, err, "backup names have exact-case identity on every engine")
				}
			})

			t.Run("proxy_backup_cycle_rejection_preserves_existing_reference", func(t *testing.T) {
				t.Run("indirect_cycle", func(t *testing.T) {
					a, err := CreateProxy(t.Context(), ProxyInput{
						Name: common.GetPointer("cycle-a"), Protocol: common.GetPointer("http"), Host: common.GetPointer("cycle-a.invalid"), Port: common.GetPointer(8080),
					})
					require.NoError(t, err)
					b, err := CreateProxy(t.Context(), ProxyInput{
						Name: common.GetPointer("cycle-b"), Protocol: common.GetPointer("http"), Host: common.GetPointer("cycle-b.invalid"), Port: common.GetPointer(8081),
						FallbackMode: common.GetPointer("proxy"), BackupProxyId: &a.Id,
					})
					require.NoError(t, err)

					updateErr := db.Transaction(func(tx *gorm.DB) error {
						_, err := UpdateManagedProxyTx(tx, a.Id, ProxyInput{
							FallbackMode: common.GetPointer("proxy"), BackupProxyId: &b.Id,
						})
						return err
					})
					assert.ErrorIs(t, updateErr, ErrProxyInvalid)

					saved, err := GetProxy(t.Context(), a.Id)
					require.NoError(t, err)
					assert.Equal(t, a.BackupProxyId, saved.BackupProxyId, "a must retain its original backup after the rejected cycle")
				})

				t.Run("self_cycle", func(t *testing.T) {
					proxy, err := CreateProxy(t.Context(), ProxyInput{
						Name: common.GetPointer("self-cycle"), Protocol: common.GetPointer("http"), Host: common.GetPointer("self-cycle.invalid"), Port: common.GetPointer(8080),
					})
					require.NoError(t, err)

					updateErr := db.Transaction(func(tx *gorm.DB) error {
						_, err := UpdateManagedProxyTx(tx, proxy.Id, ProxyInput{
							FallbackMode: common.GetPointer("proxy"), BackupProxyId: &proxy.Id,
						})
						return err
					})
					assert.ErrorIs(t, updateErr, ErrProxyInvalid)

					saved, err := GetProxy(t.Context(), proxy.Id)
					require.NoError(t, err)
					assert.Equal(t, proxy.BackupProxyId, saved.BackupProxyId, "self-cycle rejection must preserve the original backup")
				})
			})

			t.Run("ciphertext_is_bound_to_allocated_row_and_column", func(t *testing.T) {
				first, err := CreateProxy(t.Context(), ProxyInput{Name: common.GetPointer("binding first"), Protocol: common.GetPointer("https"), Host: common.GetPointer("one.invalid"), Port: common.GetPointer(443), Password: common.GetPointer("synthetic-bound-password")})
				require.NoError(t, err)
				second := *first
				second.Id++
				opened, err := second.OpenPassword()
				assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)
				assert.Nil(t, opened)
				_, err = common.OpenSecret(first.Password, "proxy_nodes/config/"+strconv.Itoa(first.Id))
				assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)
				t.Setenv("CRYPTO_SECRET", "")
				t.Setenv("SESSION_SECRET", "")
				_, err = CreateProxy(t.Context(), ProxyInput{Name: common.GetPointer("must not insert"), Protocol: common.GetPointer("http"), Host: common.GetPointer("none.invalid"), Port: common.GetPointer(80), Password: common.GetPointer("synthetic-unconfigured")})
				assert.ErrorIs(t, err, common.ErrSecretBoxUnconfigured)
				var count int64
				require.NoError(t, db.Model(&Proxy{}).Where("name = ?", "must not insert").Count(&count).Error)
				assert.Zero(t, count, "missing stable encryption configuration rolls back the generated row")
			})

			t.Run("subscription_and_node_reimport_keep_identity_and_seal_full_configuration", func(t *testing.T) {
				const sourceURL = "https://subscription.invalid/clash?token=synthetic-subscription-token"
				subscription, err := CreateProxySubscription(t.Context(), ProxySubscriptionInput{Name: "synthetic subscription", Source: "url", URL: sourceURL, Groups: `[{"name":"select","proxies":["Node","node"]}]`})
				require.NoError(t, err)
				assert.Positive(t, subscription.Id)
				assert.True(t, strings.HasPrefix(subscription.URL, "v2:"))
				openedURL, err := subscription.OpenURL()
				require.NoError(t, err)
				assert.Equal(t, sourceURL, string(openedURL))
				clear(openedURL)
				config := []byte(`{"name":"Node","type":"ss","server":"node.invalid","port":443,"cipher":"aes-256-gcm","password":"synthetic-node-password","udp":false}`)
				node, created, err := UpsertProxyNode(t.Context(), ProxyNodeInput{SubscriptionId: subscription.Id, Name: "Node", Type: "ss", Server: "node.invalid", Port: 443, Config: config, Supported: true})
				require.NoError(t, err)
				assert.True(t, created)
				assert.True(t, node.Supported)
				assert.Nil(t, node.ListenerPort, "importing a node never enables mihomo")
				assert.True(t, strings.HasPrefix(node.Config, "v2:"))
				openedConfig, err := node.OpenConfig()
				require.NoError(t, err)
				assert.JSONEq(t, string(config), string(openedConfig))
				clear(openedConfig)
				otherRow := *node
				otherRow.Id++
				_, err = otherRow.OpenConfig()
				assert.ErrorIs(t, err, common.ErrSecretBoxInvalid)
				replacement := []byte(`{"name":"Node","type":"vmess","server":"new.invalid","port":8443,"uuid":"00000000-0000-4000-8000-000000000001","tls":true,"network":"ws","ws-opts":{"path":"/synthetic"}}`)
				updated, created, err := UpsertProxyNode(t.Context(), ProxyNodeInput{SubscriptionId: subscription.Id, Name: "Node", Type: "vmess", Server: "new.invalid", Port: 8443, Config: replacement, Supported: true})
				require.NoError(t, err)
				assert.False(t, created)
				assert.Equal(t, node.Id, updated.Id, "reimport updates by subscription and exact node name")
				_, created, err = UpsertProxyNode(t.Context(), ProxyNodeInput{SubscriptionId: subscription.Id, Name: "node", Type: "unknown", Server: "unknown.invalid", Port: 80, Config: []byte(`{"name":"node","type":"unknown","password":"synthetic-unsupported"}`), UnsupportedReason: "Unsupported proxy node type"})
				require.NoError(t, err)
				assert.True(t, created, "case-distinct Clash names stay distinct on MySQL too")
				rows, total, err := ListProxyNodes(t.Context(), subscription.Id, 0, 10)
				require.NoError(t, err)
				assert.EqualValues(t, 2, total)
				require.Len(t, rows, 2)
				stored, err := GetProxySubscription(t.Context(), subscription.Id)
				require.NoError(t, err)
				assert.Equal(t, 2, stored.NodeCount)
				for _, value := range []any{stored, rows} {
					encoded, err := common.Marshal(value)
					require.NoError(t, err)
					for _, secret := range []string{sourceURL, subscription.URL, "synthetic-node-password", "synthetic-unsupported", node.Config, updated.Config} {
						assert.NotContains(t, string(encoded), secret)
					}
				}
				before := *stored
				recorder.reset()
				for range 2 {
					require.NoError(t, migration.AutoMigrate(tables...))
				}
				assert.Empty(t, recorder.schemaMutations(), "existing sealed rows never trigger repeated migration DDL")
				after, err := GetProxySubscription(t.Context(), subscription.Id)
				require.NoError(t, err)
				assert.Equal(t, before, *after)
				reloaded, err := GetProxyNode(t.Context(), updated.Id)
				require.NoError(t, err)
				assert.Equal(t, *updated, *reloaded)
				openedConfig, err = reloaded.OpenConfig()
				require.NoError(t, err)
				assert.JSONEq(t, string(replacement), string(openedConfig))
				clear(openedConfig)
				unsupported, created, err := UpsertProxyNode(t.Context(), ProxyNodeInput{SubscriptionId: subscription.Id, Name: "bypass", Type: "direct", Config: []byte(`{"name":"bypass","type":"direct"}`), UnsupportedReason: "Unsupported proxy node type"})
				require.NoError(t, err, "unsupported nodes without a remote endpoint are retained")
				assert.True(t, created)
				assert.False(t, unsupported.Supported)
				assert.Empty(t, unsupported.Server)
				assert.Zero(t, unsupported.Port)
			})

			t.Run("invalid_mutation_identity_never_changes_an_existing_proxy", func(t *testing.T) {
				original, err := CreateProxy(t.Context(), ProxyInput{Name: common.GetPointer("identity guard"), Protocol: common.GetPointer("http"), Host: common.GetPointer("identity.invalid"), Port: common.GetPointer(8080)})
				require.NoError(t, err)
				for _, id := range []int{0, -1} {
					changed, err := UpdateProxy(t.Context(), id, ProxyInput{Name: common.GetPointer("must stay unchanged")})
					assert.ErrorIs(t, err, ErrProxyInvalid)
					assert.Nil(t, changed)
					assert.ErrorIs(t, DeleteProxy(t.Context(), id), ErrProxyInvalid)
				}
				saved, err := GetProxy(t.Context(), original.Id)
				require.NoError(t, err)
				assert.Equal(t, *original, *saved)
			})

			t.Run("invalid_data_cancelled_requests_and_failed_secret_write_leave_no_partial_row", func(t *testing.T) {
				base := ProxyInput{Name: common.GetPointer("invalid data"), Protocol: common.GetPointer("http"), Host: common.GetPointer("proxy.invalid"), Port: common.GetPointer(8080)}
				for _, change := range []ProxyInput{
					{Name: common.GetPointer("")}, {Protocol: common.GetPointer("ftp")}, {Host: common.GetPointer("user:pass@host")}, {Port: common.GetPointer(65536)},
					{ExpiryWarnDays: common.GetPointer(-1)}, {ExpiresAt: common.GetPointer(int64(-1))}, {FallbackMode: common.GetPointer("proxy")}, {BackupProxyId: common.GetPointer(-1)},
				} {
					input := base
					if change.Name != nil {
						input.Name = change.Name
					}
					if change.Protocol != nil {
						input.Protocol = change.Protocol
					}
					if change.Host != nil {
						input.Host = change.Host
					}
					if change.Port != nil {
						input.Port = change.Port
					}
					input.ExpiryWarnDays, input.ExpiresAt, input.FallbackMode, input.BackupProxyId = change.ExpiryWarnDays, change.ExpiresAt, change.FallbackMode, change.BackupProxyId
					_, err := CreateProxy(t.Context(), input)
					assert.ErrorIs(t, err, ErrProxyInvalid)
				}
				for _, sourceURL := range []string{"https://subscription.invalid:65536/clash", "https://subscription.invalid:0/clash"} {
					_, err := CreateProxySubscription(t.Context(), ProxySubscriptionInput{Name: "invalid port", Source: "url", URL: sourceURL})
					assert.ErrorIs(t, err, ErrProxyInvalid)
				}
				for _, credentials := range []ProxyInput{
					{Password: common.GetPointer(strings.Repeat("p", 256))},
					{Username: common.GetPointer(strings.Repeat("户", 90))},
				} {
					input := ProxyInput{Name: common.GetPointer("invalid SOCKS auth"), Protocol: common.GetPointer("socks5"), Host: common.GetPointer("proxy.invalid"), Port: common.GetPointer(1080), Username: credentials.Username, Password: credentials.Password}
					_, err := CreateProxy(t.Context(), input)
					assert.ErrorIs(t, err, ErrProxyInvalid, "SOCKS5 authentication fields have a 255-byte wire bound")
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				_, _, err := ListProxies(ctx, ProxyFilter{}, 0, 20)
				assert.Error(t, err, "cancellation is never a successful empty list")
				const callback = "proxy-store:fail-envelope"
				require.NoError(t, db.Callback().Update().Before("gorm:update").Register(callback, func(tx *gorm.DB) {
					if tx.Statement.Table == "proxies" {
						tx.AddError(errors.New("synthetic secret-bearing driver failure"))
					}
				}))
				t.Cleanup(func() { _ = db.Callback().Update().Remove(callback) })
				base.Name, base.Password = common.GetPointer("failed envelope"), common.GetPointer("synthetic-do-not-store")
				_, err = CreateProxy(t.Context(), base)
				require.ErrorIs(t, err, ErrProxyStorage)
				assert.NotContains(t, err.Error(), "secret-bearing")
				require.NoError(t, db.Callback().Update().Remove(callback))
				var count int64
				require.NoError(t, db.Model(&Proxy{}).Where("name IN ?", []string{"invalid data", "failed envelope"}).Count(&count).Error)
				assert.Zero(t, count)
				_, _, err = UpsertProxyNode(t.Context(), ProxyNodeInput{SubscriptionId: 2147483647, Name: "orphan", Type: "ss", Server: "orphan.invalid", Port: 443, Config: []byte(`{"password":"synthetic-orphan"}`)})
				assert.ErrorIs(t, err, ErrProxyInvalid, "node creation validates subscription ownership")
				deadline, cancelDeadline := context.WithDeadline(t.Context(), time.Unix(1, 0))
				defer cancelDeadline()
				_, err = GetProxy(deadline, 1)
				assert.Error(t, err)
			})
		})
	}
}
