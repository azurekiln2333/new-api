package e2e

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/go-redis/redis/v8"
	mysqlconfig "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"gorm.io/gorm/logger"
)

const (
	capacityClusterTTL       = 30 * time.Second
	capacityClusterPoll      = 50 * time.Millisecond
	capacityClusterImmediate = 3 * time.Second
	// The lease itself has 30 seconds, not a test-shortened TTL. Allow one
	// HTTP observation round trip after that boundary on a shared CI runner.
	capacityClusterRecovery = capacityClusterTTL + time.Second
)

var capacityClusterModels = []string{"gpt-4.1", "gpt-4o", "gpt-4.1-mini", "gpt-4o-mini"}

// This suite intentionally runs the executable, not an in-process Gin router or
// two clients sharing service globals. The one opt-in gate is absent in ordinary
// package tests. Once enabled, missing binaries, either SQL service, or a skipped
// dialect are failures. CI must provide EMPTY dedicated capacity_cluster_* DBs.
func TestChannelCapacityCluster(t *testing.T) {
	gate := os.Getenv("TEST_CAPACITY_CLUSTER")
	if gate == "" {
		t.Skip("set TEST_CAPACITY_CLUSTER=1 in the dedicated two-gateway/real-Redis job")
	}
	require.Equal(t, "1", gate, "invalid capacity cluster gate")
	gatewayBinary := os.Getenv("TEST_CAPACITY_GATEWAY_BINARY")
	redisBinary := os.Getenv("TEST_CAPACITY_REDIS_BINARY")
	for name, binary := range map[string]string{
		"TEST_CAPACITY_GATEWAY_BINARY": gatewayBinary,
		"TEST_CAPACITY_REDIS_BINARY":   redisBinary,
	} {
		require.NotEmpty(t, binary, "%s is mandatory in the hosted job", name)
		require.True(t, filepath.IsAbs(binary), "%s must be an absolute executable path", name)
		info, err := os.Stat(binary)
		require.NoError(t, err, "%s is not accessible", name)
		require.True(t, info.Mode().IsRegular(), "%s must name a regular file", name)
	}
	mysqlDSN := os.Getenv("TEST_CAPACITY_MYSQL_DSN")
	postgresDSN := os.Getenv("TEST_CAPACITY_POSTGRES_DSN")
	require.NotEmpty(t, mysqlDSN, "TEST_CAPACITY_MYSQL_DSN is mandatory; no generic/deployment DSN fallback")
	require.NotEmpty(t, postgresDSN, "TEST_CAPACITY_POSTGRES_DSN is mandatory; no generic/deployment DSN fallback")

	for _, engine := range []struct {
		name string
		dsn  string
	}{
		{name: "sqlite"},
		{name: "mysql", dsn: mysqlDSN},
		{name: "postgres", dsn: postgresDSN},
	} {
		t.Run(engine.name, func(t *testing.T) {
			cluster := newCapacityCluster(t, engine.name, engine.dsn, gatewayBinary, redisBinary)
			for _, kind := range []string{"default", "private", "named"} {
				t.Run(kind, func(t *testing.T) {
					for _, scenario := range []struct {
						name  string
						limit int
						run   func(*testing.T, *capacityCluster, *capacityClusterChannel)
					}{
						{name: "two_node_barrier_and_samples", limit: 2, run: testCapacityClusterBarrier},
						{name: "killed_gateway_recovers_by_ttl", limit: 1, run: testCapacityClusterKilledGateway},
						{name: "dead_sql_rows_are_inert", limit: 1, run: testCapacityClusterDeadSQL},
						{name: "inflight_limits_and_membership_apply_immediately", limit: 1, run: testCapacityClusterConfiguration},
						{name: "real_redis_restart_is_bounded_and_safe", limit: 2, run: testCapacityClusterRedisRestart},
						{name: "killed_waiter_expires_by_ttl", limit: 1, run: testCapacityClusterKilledWaiter},
					} {
						t.Run(scenario.name, func(t *testing.T) {
							cluster.ensureGateways(t)
							channel := cluster.createChannel(t, kind, scenario.limit)
							scenario.run(t, cluster, channel)
						})
					}
				})
			}
		})
	}
}

func testCapacityClusterBarrier(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	keys := ch.poolKeys()
	warmup := c.hold(t, ch, 0, keys[0], true, capacityClusterRecovery)
	c.finish(t, warmup)
	c.requireSamples(t, ch, map[int]int{}, true)
	before := ch.provider.total()
	start := make(chan struct{})
	first := c.begin(t, ch, 0, keys[0], false, false, 3*time.Minute, start)
	second := c.begin(t, ch, 1, keys[1], false, false, 3*time.Minute, start)
	close(start)
	for _, attempt := range []*capacityClusterAttempt{first, second} {
		require.Eventually(t, func() bool {
			attempt.call = ch.provider.find(attempt)
			return attempt.call != nil
		}, capacityClusterImmediate, capacityClusterPoll, "both actual gateways must reach the held provider barrier")
		ch.provider.mu.Lock()
		attempt.call.groupID = attempt.groupID
		ch.provider.mu.Unlock()
	}
	want := map[int]int{keys[0]: 1}
	want[keys[1]]++
	// Both gateways contend for an already-held pool before the provider
	// barrier opens. A third physical request is a failure, even if sampled
	// counters happen to look plausible.
	refusals := []*capacityClusterAttempt{
		c.begin(t, ch, 0, keys[0], true, false, capacityClusterImmediate),
		c.begin(t, ch, 1, keys[1], true, false, capacityClusterImmediate),
	}
	for _, attempt := range refusals {
		c.requireSaturated(t, attempt, 2, 2)
	}
	assert.Equal(t, before+2, ch.provider.total(), "refused entrants must not contact the provider")
	c.requireSamples(t, ch, want, true)

	control := c.hold(t, ch, 1, 2, false, capacityClusterImmediate)
	want[2] = 1
	c.requireSamples(t, ch, want, true)
	assert.Equal(t, 2, ch.provider.peak("tested"), "the independent control pool cannot spend or reset this pool")
	assert.Equal(t, 1, ch.provider.peak("control"))

	c.finish(t, second)
	want[keys[1]]--
	c.requireSamples(t, ch, want, true)
	replacement := c.hold(t, ch, 1, keys[1], false, capacityClusterImmediate)
	want[keys[1]]++
	c.requireSaturated(t, c.begin(t, ch, 0, keys[0], true, false, capacityClusterImmediate), 2, 2)
	c.requireSamples(t, ch, want, true)
	for _, attempt := range []*capacityClusterAttempt{first, replacement, control} {
		c.finish(t, attempt)
	}
	c.requireSamples(t, ch, map[int]int{}, true)
}

func testCapacityClusterKilledGateway(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	keys := ch.poolKeys()
	victim := c.hold(t, ch, 0, keys[0], false, capacityClusterRecovery)
	c.requireSamples(t, ch, map[int]int{keys[0]: 1}, false)
	killedAt := time.Now()
	c.nodes[0].process.kill(t)
	require.Eventually(t, victim.call.ended, capacityClusterImmediate, capacityClusterPoll, "SIGKILL must close the real provider connection")
	require.True(t, victim.call.wasCanceled(), "the held provider was not released by the fixture")

	// No policy retirement, synthetic expiry, clock advance, DEL or counter
	// repair occurs between the kill and this actual admission on the peer.
	recovered := c.hold(t, ch, 1, keys[1], true, time.Until(killedAt.Add(capacityClusterRecovery)))
	assert.LessOrEqual(t, recovered.call.startedAt.Sub(killedAt), capacityClusterRecovery)
	assert.Equal(t, 1, ch.provider.peak("tested"))
	c.startGateway(t, 0, false)
	c.requireSamples(t, ch, map[int]int{keys[1]: 1}, false)
	c.requireSaturated(t, c.begin(t, ch, 0, keys[0], true, false, capacityClusterImmediate), 1, 1)
	c.finish(t, recovered)
	c.requireSamples(t, ch, map[int]int{}, false)
}

func testCapacityClusterDeadSQL(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	// Establish healthy finite admission before injecting historical evidence,
	// including when CI selects only this scenario on a cold real Redis.
	warmup := c.hold(t, ch, 0, 0, true, capacityClusterRecovery)
	c.finish(t, warmup)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	policy := capacityClusterSQLPolicy{ChannelID: ch.id, Generation: 9, Fingerprint: strings.Repeat("a", 64), PendingFingerprint: strings.Repeat("b", 64)}
	require.NoError(t, c.database.WithContext(ctx).Table("channel_capacity_policies").Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "channel_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"generation", "fingerprint", "pending_fingerprint"}),
	}).Create(&policy).Error)
	participant := capacityClusterSQLParticipant{ChannelID: ch.id, BootID: "11111111-1111-4111-8111-111111111111", Active: true}
	require.NoError(t, c.database.WithContext(ctx).Table("channel_capacity_participants").Create(&participant).Error)
	// Old deployments also left this nonexpiring recorded count. It is
	// historical evidence, not a v2 occupancy store or a test repair hook.
	poolID := "0"
	if ch.kind == "private" {
		poolID = c.keyStatus(t, ch, 0).ID
	} else if ch.kind == "named" {
		poolID = "-" + ch.groupA
	}
	require.NoError(t, c.redisClient.HSet(ctx, fmt.Sprintf("new-api:channel-capacity-policy:%d", ch.id), "generation", 9, poolID+":generation", 9, poolID+":count", 17).Err())
	c.requireSamples(t, ch, map[int]int{}, false)
	admitted := c.hold(t, ch, 1, 0, true, capacityClusterImmediate)
	c.requireSamples(t, ch, map[int]int{0: 1}, false)
	c.requireSaturated(t, c.begin(t, ch, 0, ch.poolKeys()[1], true, false, capacityClusterImmediate), 1, 1)
	c.finish(t, admitted)
	c.requireSamples(t, ch, map[int]int{}, false)
}

func testCapacityClusterConfiguration(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	keys := ch.poolKeys()
	old := c.hold(t, ch, 0, keys[0], false, capacityClusterRecovery)
	c.setPoolLimit(t, ch, 1, 2)
	raised := c.hold(t, ch, 1, keys[1], true, capacityClusterImmediate)
	assert.False(t, old.call.ended(), "raising a limit must leave the old provider exchange alive")
	raisedWant := map[int]int{keys[0]: 1}
	raisedWant[keys[1]]++
	c.requireSamples(t, ch, raisedWant, false)

	c.setPoolLimit(t, ch, 0, 1)
	c.requireSaturated(t, c.begin(t, ch, 1, keys[1], true, false, capacityClusterImmediate), 2, 1)
	assert.False(t, old.call.ended(), "lowering a limit cannot cancel in-flight work")
	c.finish(t, raised)
	c.requireSamples(t, ch, map[int]int{keys[0]: 1}, false)
	// With exactly one old owner left, limit=2 would admit. This refusal
	// proves the new lower limit, not just the old over-limit condition.
	c.requireSaturated(t, c.begin(t, ch, 1, keys[0], true, false, capacityClusterImmediate), 1, 1)
	control := c.hold(t, ch, 1, 2, true, capacityClusterImmediate)
	c.finish(t, control)

	movedGroup := c.createGroup(t, ch, 1, "Moved", 1)
	c.assignGroup(t, ch, 1, 0, movedGroup)
	moved := c.hold(t, ch, 1, 0, true, capacityClusterImmediate)
	assert.False(t, old.call.ended(), "membership changes cannot end an old-pool upstream exchange")
	c.requireSamples(t, ch, map[int]int{0: 2}, false)
	c.requireSaturated(t, c.begin(t, ch, 0, 0, true, false, capacityClusterImmediate), 1, 1)
	if ch.kind != "private" {
		c.requireSaturated(t, c.begin(t, ch, 1, 1, true, false, capacityClusterImmediate), 1, 1)
	}
	// Removing an assigned group restores the saved default/private policy
	// immediately. The removed group's old request must still finish normally.
	status := c.status(t, ch, 0)
	c.api(t, 0, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{
		"channel_id": ch.id, "action": "delete_concurrency_group", "group_id": movedGroup,
		"expected_revision": status.Revision, "confirm_assigned": true,
	}, nil)
	assert.False(t, moved.call.ended())
	c.finish(t, old)
	fallback := c.hold(t, ch, 0, 0, true, capacityClusterImmediate)
	c.requireSamples(t, ch, map[int]int{0: 2}, false)
	c.requireSaturated(t, c.begin(t, ch, 1, 0, true, false, capacityClusterImmediate), 1, 1)
	c.finish(t, fallback)
	c.finish(t, moved)
	c.requireSamples(t, ch, map[int]int{}, false)
}

func testCapacityClusterRedisRestart(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	keys := ch.poolKeys()
	old := []*capacityClusterAttempt{
		c.hold(t, ch, 0, keys[0], false, capacityClusterRecovery),
		c.hold(t, ch, 1, keys[1], false, capacityClusterImmediate),
	}
	before := c.redisInfo(t, "run_id")
	restartedAt := time.Now()
	c.redisProcess.kill(t)
	c.startRedis(t)
	require.NotEqual(t, before, c.redisInfo(t, "run_id"), "the Redis server process really restarted; SCRIPT FLUSH is not this fault")

	// Attempt recovery while the old physical exchanges are still held. Waiting
	// for them before submitting replacements would hide transient overbooking.
	first := c.hold(t, ch, 0, keys[0], true, time.Until(restartedAt.Add(capacityClusterRecovery)))
	second := c.hold(t, ch, 1, keys[1], true, time.Until(restartedAt.Add(capacityClusterRecovery)))
	for _, attempt := range old {
		require.True(t, attempt.call.ended(), "old provider connections must close before recovered finite admission")
		assert.True(t, attempt.call.wasCanceled(), "lost ownership must cancel actual network work")
	}
	assert.LessOrEqual(t, second.call.startedAt.Sub(restartedAt), capacityClusterRecovery)
	assert.Equal(t, 2, ch.provider.peak("tested"), "cold Redis must not grant a second set of slots over surviving provider work")
	want := map[int]int{}
	want[keys[0]]++
	want[keys[1]]++
	c.requireSamples(t, ch, want, false)
	for node := range c.nodes {
		assert.False(t, c.nodes[node].process.exited(), "Redis restart cannot require a gateway restart")
		c.requireSaturated(t, c.begin(t, ch, node, keys[node], true, false, capacityClusterImmediate), 2, 2)
	}
	c.finish(t, first)
	c.finish(t, second)
	c.requireSamples(t, ch, map[int]int{}, false)
}

func testCapacityClusterKilledWaiter(t *testing.T, c *capacityCluster, ch *capacityClusterChannel) {
	keys := ch.poolKeys()
	holder := c.hold(t, ch, 1, keys[1], false, capacityClusterRecovery)
	waiter := c.begin(t, ch, 0, keys[0], false, true, 2*time.Minute)
	select {
	case <-waiter.parked:
	case <-waiter.done:
		require.FailNow(t, "the real relay waiter ended before its parking barrier")
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the real relay did not publish its queue keepalive")
	}
	assert.Equal(t, 1, ch.provider.total(), "the waiter must not have reached the provider")
	killedAt := time.Now()
	c.nodes[0].process.kill(t)
	c.finish(t, holder)
	replacement := c.hold(t, ch, 1, keys[1], true, time.Until(killedAt.Add(capacityClusterRecovery)))
	assert.LessOrEqual(t, replacement.call.startedAt.Sub(killedAt), capacityClusterRecovery, "a dead waiter cannot retain the 300-second request deadline as liveness")
	assert.Equal(t, 1, ch.provider.peak("tested"))
	c.startGateway(t, 0, false)
	c.requireSamples(t, ch, map[int]int{keys[1]: 1}, false)
	c.finish(t, replacement)
	c.requireSamples(t, ch, map[int]int{}, false)
}

type capacityCluster struct {
	directory     string
	gatewayBinary string
	redisBinary   string
	dialect       string
	dsn           string
	sqlitePath    string
	secret        string
	password      string
	adminToken    string
	relayToken    string
	database      *gorm.DB
	client        *http.Client
	nodes         [2]capacityClusterNode
	redisAddress  string
	redisProcess  *capacityClusterProcess
	redisClient   *redis.Client
	sequence      int
}

type capacityClusterNode struct {
	address string
	process *capacityClusterProcess
}

type capacityClusterProcess struct {
	command *exec.Cmd
	done    chan struct{}
}

type capacityClusterReply struct {
	status int
	body   []byte
	err    error
}

type capacityClusterEnvelope struct {
	Success   bool              `json:"success"`
	Data      common.RawMessage `json:"data"`
	ErrorCode string            `json:"error_code"`
	Message   string            `json:"message"`
}

type capacityClusterKey struct {
	ID       string `json:"id"`
	Revision int64  `json:"rev"`
	GroupID  string `json:"concurrency_group_id"`
}

type capacityClusterGroup struct {
	ID      string `json:"id"`
	Current *int   `json:"current"`
	Scope   string `json:"scope"`
}

type capacityClusterStatus struct {
	Revision int64                  `json:"revision"`
	Keys     []capacityClusterKey   `json:"keys"`
	Groups   []capacityClusterGroup `json:"concurrency_groups"`
}

type capacityClusterChannel struct {
	id       int
	kind     string
	limit    int
	groupA   string
	provider *capacityClusterProvider
}

type capacityClusterSQLPolicy struct {
	ChannelID          int
	Generation         int64
	Fingerprint        string
	PendingFingerprint string
}

type capacityClusterSQLParticipant struct {
	ChannelID int
	BootID    string
	Active    bool
	Retired   bool
}

func newCapacityCluster(t *testing.T, dialect, dsn, gatewayBinary, redisBinary string) *capacityCluster {
	t.Helper()
	secret := make([]byte, 32)
	_, err := rand.Read(secret)
	require.NoError(t, err)
	transport := &http.Transport{Proxy: nil, DisableKeepAlives: true}
	c := &capacityCluster{
		directory: t.TempDir(), gatewayBinary: gatewayBinary, redisBinary: redisBinary,
		dialect: dialect, dsn: dsn, secret: hex.EncodeToString(secret), password: "Capacity-" + hex.EncodeToString(secret),
		client: &http.Client{Transport: transport, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }},
	}
	c.sqlitePath = filepath.Join(c.directory, "gateway.sqlite")
	t.Cleanup(func() {
		for i := range c.nodes {
			c.nodes[i].process.kill(t)
		}
		c.redisProcess.kill(t)
		if c.redisClient != nil {
			assert.NoError(t, c.redisClient.Close())
		}
		transport.CloseIdleConnections()
		if c.database != nil {
			connection, err := c.database.DB()
			if assert.NoError(t, err) {
				assert.NoError(t, connection.Close())
			}
		}
	})
	var driver gorm.Dialector
	switch dialect {
	case "sqlite":
		c.dsn = "local"
		driver = sqlite.Open(c.sqlitePath + "?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_txlock=immediate")
	case "mysql":
		config, err := mysqlconfig.ParseDSN(dsn)
		require.True(t, err == nil, "invalid TEST_CAPACITY_MYSQL_DSN")
		require.True(t, strings.HasPrefix(config.DBName, "capacity_cluster_"), "MySQL requires a dedicated capacity_cluster_* database")
		host, _, err := net.SplitHostPort(config.Addr)
		require.NoError(t, err)
		require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, host, "capacity fixtures only use CI-loopback SQL services")
		require.Equal(t, "tcp", config.Net)
		driver = mysql.Open(dsn)
	case "postgres":
		parsed, err := url.Parse(dsn)
		require.True(t, err == nil, "invalid TEST_CAPACITY_POSTGRES_DSN")
		require.Contains(t, []string{"postgres", "postgresql"}, parsed.Scheme)
		require.Contains(t, []string{"127.0.0.1", "localhost", "::1"}, parsed.Hostname(), "capacity fixtures only use CI-loopback SQL services")
		require.True(t, strings.HasPrefix(strings.TrimPrefix(parsed.Path, "/"), "capacity_cluster_"), "PostgreSQL requires a dedicated capacity_cluster_* database")
		driver = postgres.New(postgres.Config{DSN: dsn, PreferSimpleProtocol: true})
	}
	c.database, err = gorm.Open(driver, &gorm.Config{Logger: logger.Discard})
	require.True(t, err == nil, "opening the dedicated %s fixture failed", dialect)
	connection, err := c.database.DB()
	require.NoError(t, err)
	connection.SetMaxOpenConns(2)
	tables, err := c.database.Migrator().GetTables()
	require.NoError(t, err)
	require.Empty(t, tables, "the hosted capacity fixture must start EMPTY; never run against a reused/deployment database")
	versionQuery := "SELECT version()"
	if dialect == "sqlite" {
		versionQuery = "SELECT sqlite_version()"
	}
	var version string
	require.NoError(t, c.database.Raw(versionQuery).Scan(&version).Error)
	t.Logf("capacity_cluster database=%s version=%s", dialect, version)
	c.redisAddress = capacityClusterAddress(t)
	c.redisClient = redis.NewClient(&redis.Options{Addr: c.redisAddress, MaxRetries: -1, DialTimeout: time.Second, ReadTimeout: time.Second, WriteTimeout: time.Second})
	c.startRedis(t)
	t.Logf("capacity_cluster redis_version=%s", c.redisInfo(t, "redis_version"))
	for i := range c.nodes {
		c.nodes[i].address = "http://" + capacityClusterAddress(t)
	}
	c.startGateway(t, 0, true)
	var setup struct {
		Status   bool `json:"status"`
		RootInit bool `json:"root_init"`
	}
	c.api(t, 0, http.MethodGet, "/api/setup", nil, &setup)
	require.False(t, setup.Status, "the real setup API must see the empty database")
	require.False(t, setup.RootInit, "automatic weak-password root creation is forbidden")
	c.api(t, 0, http.MethodPost, "/api/setup", map[string]any{
		"username": "root", "password": c.password, "confirmPassword": c.password,
		"SelfUseModeEnabled": false, "DemoSiteEnabled": false,
	}, nil)
	var login struct {
		AccessToken string `json:"access_token"`
	}
	c.api(t, 0, http.MethodPost, "/api/user/login", map[string]string{"username": "root", "password": c.password}, &login)
	require.NotEmpty(t, login.AccessToken, "the fixture must use a server-issued browser session, not a minted JWT/PAT")
	c.adminToken = login.AccessToken
	// Enable the actual queue's observable SSE parking barrier; leave its
	// deadline at 300 seconds so a dead waiter cannot pass via a short timeout.
	for _, option := range []struct{ key, value string }{
		{"general_setting.ping_interval_enabled", "true"},
		{"general_setting.ping_interval_seconds", "1"},
	} {
		c.api(t, 0, http.MethodPut, "/api/option/", map[string]string{"key": option.key, "value": option.value}, nil)
	}
	c.api(t, 0, http.MethodPost, "/api/token/", map[string]any{
		"name": "capacity-cluster", "expired_time": -1, "unlimited_quota": true, "group": "default",
	}, nil)
	var tokens struct {
		Items []struct {
			ID int `json:"id"`
		} `json:"items"`
	}
	c.api(t, 0, http.MethodGet, "/api/token/", nil, &tokens)
	require.Len(t, tokens.Items, 1)
	var credential struct {
		Key string `json:"key"`
	}
	c.api(t, 0, http.MethodPost, fmt.Sprintf("/api/token/%d/key", tokens.Items[0].ID), map[string]any{}, &credential)
	require.NotEmpty(t, credential.Key)
	c.relayToken = credential.Key
	c.startGateway(t, 1, false)
	return c
}

func capacityClusterAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	address := listener.Addr().String()
	require.NoError(t, listener.Close())
	return address
}

// A minimal child environment prevents inherited proxies, .env files, console
// forwarding, production DSNs, kill switches or generated credentials from
// changing what this hosted test exercises. Child logs remain private TempDir
// files and are never echoed together with an authentication payload.
func capacityClusterStartProcess(t *testing.T, binary, directory string, args, env []string) *capacityClusterProcess {
	t.Helper()
	logFile, err := os.CreateTemp(directory, "process-*.log")
	require.NoError(t, err)
	command := exec.Command(binary, args...)
	command.Dir = directory
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "TMP", "TEMP", "SystemRoot", "LD_LIBRARY_PATH"} {
		if value, present := os.LookupEnv(name); present {
			command.Env = append(command.Env, name+"="+value)
		}
	}
	command.Env = append(command.Env, env...)
	command.Stdout, command.Stderr = logFile, logFile
	if err := command.Start(); err != nil {
		_ = logFile.Close()
		require.NoError(t, err, "starting the required hosted executable failed")
	}
	process := &capacityClusterProcess{command: command, done: make(chan struct{})}
	go func() {
		_ = command.Wait()
		_ = logFile.Close()
		close(process.done)
	}()
	return process
}

func (p *capacityClusterProcess) exited() bool {
	if p == nil {
		return true
	}
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *capacityClusterProcess) kill(t *testing.T) {
	t.Helper()
	if p == nil || p.exited() {
		return
	}
	err := p.command.Process.Kill()
	require.True(t, err == nil || errors.Is(err, os.ErrProcessDone), "killing the actual child process failed")
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "the killed child process was not reaped")
	}
}

func (c *capacityCluster) startRedis(t *testing.T) {
	t.Helper()
	_, port, err := net.SplitHostPort(c.redisAddress)
	require.NoError(t, err)
	c.redisProcess = capacityClusterStartProcess(t, c.redisBinary, c.directory, []string{
		"--bind", "127.0.0.1", "--port", port, "--protected-mode", "yes",
		"--save", "", "--appendonly", "no", "--dir", c.directory,
	}, nil)
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
		defer cancel()
		return !c.redisProcess.exited() && c.redisClient.Ping(ctx).Err() == nil
	}, 5*time.Second, capacityClusterPoll, "the dedicated real Redis executable must be ready")
}

func (c *capacityCluster) redisInfo(t *testing.T, field string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	info, err := c.redisClient.Info(ctx, "server").Result()
	require.NoError(t, err)
	for line := range strings.SplitSeq(info, "\n") {
		if value, found := strings.CutPrefix(strings.TrimSpace(line), field+":"); found {
			require.NotEmpty(t, value)
			return value
		}
	}
	require.FailNow(t, "real Redis did not expose its server identity", field)
	return ""
}

func (c *capacityCluster) startGateway(t *testing.T, index int, master bool) {
	t.Helper()
	require.True(t, c.nodes[index].process.exited(), "never overwrite a live gateway process handle")
	parsed, err := url.Parse(c.nodes[index].address)
	require.NoError(t, err)
	role := "slave"
	if master {
		role = "master"
	}
	c.nodes[index].process = capacityClusterStartProcess(t, c.gatewayBinary, c.directory, []string{
		"--port", parsed.Port(), "--log-dir", filepath.Join(c.directory, fmt.Sprintf("gateway-%d-logs", index)),
	}, []string{
		"HOST=127.0.0.1", "PORT=" + parsed.Port(), "SQL_DSN=" + c.dsn, "LOG_SQL_DSN=", "SQLITE_PATH=" + c.sqlitePath,
		"REDIS_CONN_STRING=redis://" + c.redisAddress + "/0", "REDIS_POOL_SIZE=32", "NODE_TYPE=" + role,
		fmt.Sprintf("NODE_NAME=capacity-cluster-%s-%d", c.dialect, index), "SESSION_SECRET=" + c.secret, "CRYPTO_SECRET=" + c.secret,
		"GIN_MODE=release", "DEFAULT_LANGUAGE=en", "DEBUG=false", "TRUSTED_PROXIES=none", "MEMORY_CACHE_ENABLED=true",
		"BATCH_UPDATE_ENABLED=false", "CHANNEL_BUDGET_ENABLED=false", "CHANNEL_CAPACITY_ENFORCEMENT=on",
		"CHANNEL_WAIT_TIMEOUT_SECONDS=300", "CHANNEL_WAIT_MAX_REQUESTS=100", "CHANNEL_WAIT_MAX_PER_USER=100",
		"CHANNEL_CAPACITY_ADMISSION_TIMEOUT_MS=1000", "SQL_MAX_OPEN_CONNS=8", "SQL_MAX_IDLE_CONNS=4",
		"SYNC_FREQUENCY=1", "PASSWORD_LOGIN_ENCRYPTION_ENABLED=false", "SESSION_COOKIE_SECURE=false",
		"CRITICAL_RATE_LIMIT=1000", "GLOBAL_API_RATE_LIMIT=50000", "GLOBAL_WEB_RATE_LIMIT=5000",
		"CountToken=false", "RELAY_TIMEOUT=180", "RELAY_RESPONSE_HEADER_TIMEOUT=180", "STREAMING_TIMEOUT=180",
		"UPDATE_TASK=false", "TASK_PLUGIN_ENABLED=false", "GENERATE_DEFAULT_TOKEN=false", "ERROR_LOG_ENABLED=false",
	})
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
		defer cancel()
		response := c.request(ctx, index, http.MethodGet, "/api/setup", nil, "")
		return !c.nodes[index].process.exited() && response.err == nil && response.status == http.StatusOK
	}, 60*time.Second, 100*time.Millisecond, "actual gateway startup/migration failed on %s node %d", c.dialect, index)
}

func (c *capacityCluster) ensureGateways(t *testing.T) {
	t.Helper()
	for index := range c.nodes {
		if c.nodes[index].process.exited() {
			c.startGateway(t, index, false)
		}
	}
}

func (c *capacityCluster) request(ctx context.Context, node int, method, path string, payload []byte, token string) capacityClusterReply {
	request, err := http.NewRequestWithContext(ctx, method, c.nodes[node].address+path, bytes.NewReader(payload))
	if err != nil {
		return capacityClusterReply{err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", c.nodes[node].address)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Accept-Language", "en")
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := c.client.Do(request)
	if err != nil {
		return capacityClusterReply{err: err}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	return capacityClusterReply{status: response.StatusCode, body: body, err: err}
}

func (c *capacityCluster) api(t *testing.T, node int, method, path string, payload any, data any) {
	t.Helper()
	var body []byte
	var err error
	if payload != nil {
		body, err = common.Marshal(payload)
		require.NoError(t, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	response := c.request(ctx, node, method, path, body, c.adminToken)
	require.NoError(t, response.err, "%s %s", method, path)
	require.Equal(t, http.StatusOK, response.status, "%s %s", method, path)
	var envelope capacityClusterEnvelope
	require.NoError(t, common.Unmarshal(response.body, &envelope), "%s %s", method, path)
	// Do not dump setup/login/token payloads or bodies into assertion output.
	require.True(t, envelope.Success, "%s %s returned success=false (code=%s)", method, path, envelope.ErrorCode)
	if data != nil {
		require.NoError(t, common.Unmarshal(envelope.Data, data), "%s %s data", method, path)
	}
}

func (c *capacityCluster) status(t *testing.T, ch *capacityClusterChannel, node int) capacityClusterStatus {
	t.Helper()
	var status capacityClusterStatus
	c.api(t, node, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{"channel_id": ch.id, "action": "get_key_status", "page_size": 100}, &status)
	require.Positive(t, status.Revision, "the real API-created allocation set must be migrated")
	require.Len(t, status.Keys, len(capacityClusterModels))
	for _, key := range status.Keys {
		id, err := strconv.ParseInt(key.ID, 10, 64)
		require.NoError(t, err)
		require.Positive(t, id)
		require.Positive(t, key.Revision, "Revision=0 would bypass the production selected-pool path on the baseline")
	}
	return status
}

func (c *capacityCluster) keyStatus(t *testing.T, ch *capacityClusterChannel, key int) capacityClusterKey {
	t.Helper()
	return c.status(t, ch, 0).Keys[key]
}

func (c *capacityCluster) createChannel(t *testing.T, kind string, limit int) *capacityClusterChannel {
	t.Helper()
	provider := newCapacityClusterProvider(t, kind)
	ch := &capacityClusterChannel{kind: kind, limit: limit, provider: provider}
	settings, err := common.Marshal(map[string]any{"max_concurrent_requests": limit, "supported_endpoints": []string{"chat"}})
	require.NoError(t, err)
	// The models isolate stable Keys without random selection or direct SQL
	// seeding. All values travel through real channel creation and CAS APIs.
	scopes := make(map[string][]string, len(capacityClusterModels))
	for index, name := range capacityClusterModels {
		scopes[strconv.Itoa(index)] = []string{name}
	}
	var created struct {
		IDs []int `json:"ids"`
	}
	c.api(t, 0, http.MethodPost, "/api/channel/", map[string]any{
		"mode": "multi_to_single", "multi_key_mode": "random",
		"channel": map[string]any{
			"name": "capacity-cluster-" + kind, "type": 1, "status": 1, "auto_ban": 0, "group": "default",
			"models": strings.Join(capacityClusterModels, ","), "key": strings.Join(provider.credentials, "\n"),
			"base_url": provider.server.URL, "setting": string(settings),
			"channel_info": map[string]any{"multi_key_models": scopes},
		},
	}, &created)
	require.Len(t, created.IDs, 1)
	ch.id = created.IDs[0]
	t.Cleanup(func() {
		node := 0
		if c.nodes[0].process.exited() {
			node = 1
		}
		c.api(t, node, http.MethodDelete, fmt.Sprintf("/api/channel/%d", ch.id), nil, nil)
	})
	c.setKeyLimit(t, ch, 0, 2, 1)
	if kind == "private" {
		c.setKeyLimit(t, ch, 0, 0, limit)
	}
	if kind == "named" {
		ch.groupA = c.createGroup(t, ch, 0, "A", limit)
		groupB := c.createGroup(t, ch, 0, "B", 1)
		for _, key := range []int{0, 1} {
			c.assignGroup(t, ch, 0, key, ch.groupA)
		}
		c.assignGroup(t, ch, 0, 2, groupB)
	}
	c.status(t, ch, 0)
	// Saved channel creation propagates through the real node-sync loop. This
	// barrier is only for fixture publication, never after a concurrency edit.
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		defer cancel()
		response := c.request(ctx, 1, http.MethodGet, "/pg/channels?group=default", nil, c.adminToken)
		var envelope capacityClusterEnvelope
		if response.err != nil || response.status != http.StatusOK || common.Unmarshal(response.body, &envelope) != nil || !envelope.Success {
			return false
		}
		var items []struct {
			ID int `json:"id"`
		}
		if common.Unmarshal(envelope.Data, &items) != nil {
			return false
		}
		for _, item := range items {
			if item.ID == ch.id {
				return true
			}
		}
		return false
	}, 10*time.Second, 100*time.Millisecond, "the second actual gateway must see the created channel")
	return ch
}

func (ch *capacityClusterChannel) poolKeys() [2]int {
	if ch.kind == "private" {
		return [2]int{0, 0}
	}
	return [2]int{0, 1}
}

func (c *capacityCluster) setKeyLimit(t *testing.T, ch *capacityClusterChannel, node, key, limit int) {
	t.Helper()
	status := c.status(t, ch, node)
	c.api(t, node, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{
		"channel_id": ch.id, "action": "set_key_concurrency", "key_entry_id": status.Keys[key].ID,
		"expected_rev": status.Keys[key].Revision, "expected_revision": status.Revision, "max_concurrent_requests": limit,
	}, nil)
}

func (c *capacityCluster) createGroup(t *testing.T, ch *capacityClusterChannel, node int, name string, limit int) string {
	t.Helper()
	status := c.status(t, ch, node)
	var created struct {
		ID string `json:"group_id"`
	}
	c.api(t, node, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{
		"channel_id": ch.id, "action": "create_concurrency_group", "expected_revision": status.Revision,
		"name": name, "max_concurrent_requests": limit,
	}, &created)
	require.NotEmpty(t, created.ID, "named pool management must succeed on the actual gateway")
	return created.ID
}

func (c *capacityCluster) assignGroup(t *testing.T, ch *capacityClusterChannel, node, key int, groupID string) {
	t.Helper()
	status := c.status(t, ch, node)
	c.api(t, node, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{
		"channel_id": ch.id, "action": "set_key_concurrency_group", "expected_revision": status.Revision,
		"key_entry_id": status.Keys[key].ID, "expected_rev": status.Keys[key].Revision, "concurrency_group_id": groupID,
	}, nil)
}

func (c *capacityCluster) setPoolLimit(t *testing.T, ch *capacityClusterChannel, node, limit int) {
	t.Helper()
	switch ch.kind {
	case "default":
		setting, err := common.Marshal(map[string]int{"max_concurrent_requests": limit})
		require.NoError(t, err)
		c.api(t, node, http.MethodPut, "/api/channel/", map[string]any{"id": ch.id, "setting": string(setting)}, nil)
	case "private":
		c.setKeyLimit(t, ch, node, 0, limit)
	case "named":
		status := c.status(t, ch, node)
		c.api(t, node, http.MethodPost, "/api/channel/multi_key/manage", map[string]any{
			"channel_id": ch.id, "action": "update_concurrency_group", "group_id": ch.groupA,
			"expected_revision": status.Revision, "name": "A", "max_concurrent_requests": limit,
		}, nil)
	}
	ch.limit = limit
}

type capacityClusterAttempt struct {
	done       chan struct{}
	parked     chan struct{}
	cancel     context.CancelFunc
	reply      capacityClusterReply
	diagnostic bool
	tag        string
	after      int
	key        int
	groupID    string
	call       *capacityClusterCall
}

func (c *capacityCluster) begin(t *testing.T, ch *capacityClusterChannel, node, key int, diagnostic, stream bool, budget time.Duration, barriers ...<-chan struct{}) *capacityClusterAttempt {
	t.Helper()
	require.Positive(t, budget, "the capacity deadline was already exhausted")
	c.sequence++
	attempt := &capacityClusterAttempt{done: make(chan struct{}), parked: make(chan struct{}), diagnostic: diagnostic,
		tag: fmt.Sprintf("capacity-request-%d", c.sequence), after: ch.provider.total(), key: key}
	method, path, token := http.MethodPost, "/v1/chat/completions", c.relayToken
	var body []byte
	status := c.status(t, ch, node)
	attempt.groupID = status.Keys[key].GroupID
	if diagnostic {
		method, token = http.MethodGet, c.adminToken
		query := url.Values{"model": {capacityClusterModels[key]}, "endpoint_type": {"openai"}, "key_entry_id": {status.Keys[key].ID}, "expected_rev": {strconv.FormatInt(status.Keys[key].Revision, 10)}}
		path = fmt.Sprintf("/api/channel/test/%d?%s", ch.id, query.Encode())
	} else {
		var err error
		body, err = common.Marshal(map[string]any{"model": capacityClusterModels[key], "messages": []map[string]string{{"role": "user", "content": attempt.tag}}, "max_tokens": 1, "stream": stream})
		require.NoError(t, err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	attempt.cancel = cancel
	t.Cleanup(func() {
		cancel()
		select {
		case <-attempt.done:
		case <-time.After(5 * time.Second):
			t.Error("capacity HTTP request did not terminate during cleanup")
		}
	})
	request, err := http.NewRequestWithContext(ctx, method, c.nodes[node].address+path, bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", c.nodes[node].address)
	request.Header.Set("Sec-Fetch-Site", "same-origin")
	request.Header.Set("Accept-Language", "en")
	go func() {
		defer close(attempt.done)
		if len(barriers) > 0 {
			select {
			case <-barriers[0]:
			case <-ctx.Done():
				attempt.reply.err = ctx.Err()
				return
			}
		}
		response, err := c.client.Do(request)
		if err != nil {
			attempt.reply.err = err
			return
		}
		defer response.Body.Close()
		attempt.reply.status = response.StatusCode
		if !stream {
			attempt.reply.body, attempt.reply.err = io.ReadAll(io.LimitReader(response.Body, 1<<20))
			return
		}
		reader := bufio.NewReader(io.LimitReader(response.Body, 1<<20))
		parked := false
		for {
			line, err := reader.ReadString('\n')
			attempt.reply.body = append(attempt.reply.body, line...)
			if !parked && strings.TrimSpace(line) == ": keepalive" {
				parked = true
				close(attempt.parked)
			}
			if err != nil {
				if !errors.Is(err, io.EOF) {
					attempt.reply.err = err
				}
				return
			}
		}
	}()
	return attempt
}

// Each retry follows a completed local capacity refusal and has contacted no
// provider. There is only one outstanding attempt at a time, no random load and
// no replay of setup/login/CAS writes or a request that reached the provider.
func (c *capacityCluster) hold(t *testing.T, ch *capacityClusterChannel, node, key int, diagnostic bool, budget time.Duration) *capacityClusterAttempt {
	t.Helper()
	require.Positive(t, budget)
	deadline := time.Now().Add(budget)
	ticker := time.NewTicker(capacityClusterPoll)
	defer ticker.Stop()
	var lastCode string
	for time.Now().Before(deadline) {
		attempt := c.begin(t, ch, node, key, diagnostic, false, 3*time.Minute)
		for {
			if call := ch.provider.find(attempt); call != nil {
				ch.provider.mu.Lock()
				call.groupID = attempt.groupID
				ch.provider.mu.Unlock()
				attempt.call = call
				return attempt
			}
			select {
			case <-attempt.done:
				require.NoError(t, attempt.reply.err, "capacity admission transport ended before the provider barrier")
				var envelope struct {
					Success   bool   `json:"success"`
					ErrorCode string `json:"error_code"`
					Error     struct {
						Code string `json:"code"`
					} `json:"error"`
				}
				require.NoError(t, common.Unmarshal(attempt.reply.body, &envelope))
				lastCode = envelope.ErrorCode
				if lastCode == "" {
					lastCode = envelope.Error.Code
				}
				require.Contains(t, []string{"channel_capacity_saturated", "channel_capacity_unavailable", "channel_capacity_wait_timeout"}, lastCode,
					"unexpected admission result status=%d; no provider exchange was observed", attempt.reply.status)
				attempt.cancel()
				goto retry
			case <-ticker.C:
				if !time.Now().Before(deadline) {
					attempt.cancel()
					require.FailNow(t, "capacity never reached the real provider before its bound", "last local code=%s, node=%d, pool=%s", lastCode, node, ch.kind)
				}
			}
		}
	retry:
		select {
		case <-ticker.C:
		case <-t.Context().Done():
			require.FailNow(t, "cluster test context ended during bounded admission")
		}
	}
	require.FailNow(t, "capacity did not recover within the lease TTL/observation bound", "last local code=%s", lastCode)
	return nil
}

func (c *capacityCluster) finish(t *testing.T, attempt *capacityClusterAttempt) {
	t.Helper()
	require.NotNil(t, attempt.call)
	attempt.call.release()
	select {
	case <-attempt.done:
	case <-time.After(5 * time.Second):
		require.FailNow(t, "released upstream exchange did not finish")
	}
	require.NoError(t, attempt.reply.err)
	require.Equal(t, http.StatusOK, attempt.reply.status)
	if attempt.diagnostic {
		var envelope capacityClusterEnvelope
		require.NoError(t, common.Unmarshal(attempt.reply.body, &envelope))
		require.True(t, envelope.Success, "an old admitted diagnostic must complete after configuration changes")
	} else {
		assert.Contains(t, string(attempt.reply.body), "capacity-ok")
	}
	assert.False(t, attempt.call.wasCanceled(), "configuration-only changes cannot cancel old provider work")
}

func (c *capacityCluster) requireSaturated(t *testing.T, attempt *capacityClusterAttempt, live, limit int) {
	t.Helper()
	select {
	case <-attempt.done:
	case <-time.After(capacityClusterImmediate + time.Second):
		require.FailNow(t, "a saturated diagnostic waited instead of returning its local cause")
	}
	require.NoError(t, attempt.reply.err, "a local refusal must arrive before the request deadline")
	require.Equal(t, http.StatusOK, attempt.reply.status)
	var envelope capacityClusterEnvelope
	require.NoError(t, common.Unmarshal(attempt.reply.body, &envelope))
	assert.False(t, envelope.Success)
	assert.Equal(t, "channel_capacity_saturated", envelope.ErrorCode)
	assert.Contains(t, envelope.Message, fmt.Sprintf("live_count=%d", live), "the refusal must carry the atomic count used for admission")
	assert.Contains(t, envelope.Message, fmt.Sprintf("limit=%d", limit))
}

// Compare after every successful entrant has reached a provider barrier and all
// refused entrants have completed. There is no assertion that samples taken at
// unrelated instants during unconstrained churn have to agree.
func (c *capacityCluster) requireSamples(t *testing.T, ch *capacityClusterChannel, want map[int]int, checkLimit bool) {
	t.Helper()
	total := 0
	for _, count := range want {
		total += count
	}
	require.Eventually(t, func() bool { return ch.provider.active() == total }, capacityClusterImmediate, capacityClusterPoll, "the provider barrier must match exact held work")
	for node := range c.nodes {
		if c.nodes[node].process.exited() {
			continue
		}
		var sample struct {
			Items []struct {
				ID         int    `json:"id"`
				Current    *int   `json:"current"`
				Limit      *int   `json:"limit"`
				Scope      string `json:"scope"`
				SampleTime int64  `json:"sample_time"`
			} `json:"items"`
		}
		c.api(t, node, http.MethodGet, fmt.Sprintf("/api/channel/concurrency?ids=%d", ch.id), nil, &sample)
		require.Len(t, sample.Items, 1)
		require.NotNil(t, sample.Items[0].Current, "node %d cannot substitute unavailable/local zero for cluster occupancy", node)
		assert.Equal(t, total, *sample.Items[0].Current, "node %d admission and display must use shared owners", node)
		assert.Equal(t, "cluster", sample.Items[0].Scope)
		assert.Positive(t, sample.Items[0].SampleTime)
		if checkLimit {
			limit := ch.limit + 1 // one inherited pool, one independent control
			if ch.kind != "default" {
				limit += ch.limit // private/group plus the remaining default pool
			}
			require.NotNil(t, sample.Items[0].Limit)
			assert.Equal(t, limit, *sample.Items[0].Limit, "channel total must not be paired with only the default-pool ceiling")
		}
		status := c.status(t, ch, node)
		// Capture membership at admission, not at sampling: a Key can have
		// simultaneous old-pool and new-pool owners after an immediate edit.
		groupCounts := map[string]int{}
		ch.provider.mu.Lock()
		for _, call := range ch.provider.calls {
			if !call.ended() {
				groupCounts[call.groupID]++
			}
		}
		ch.provider.mu.Unlock()
		for _, group := range status.Groups {
			require.NotNil(t, group.Current)
			assert.Equal(t, groupCounts[group.ID], *group.Current, "node %d named pool %s", node, group.ID)
			assert.Equal(t, "cluster", group.Scope)
		}
		for key, modelName := range capacityClusterModels {
			var route struct {
				Items []struct {
					ID      string `json:"entry_id"`
					Current *int   `json:"concurrency_current"`
					Scope   string `json:"concurrency_scope"`
				} `json:"items"`
			}
			c.api(t, node, http.MethodGet, "/api/channel/model_key_route/order?group=default&model="+url.QueryEscape(modelName), nil, &route)
			require.Len(t, route.Items, 1, "each fixture model must resolve exactly its stable allocation")
			assert.Equal(t, status.Keys[key].ID, route.Items[0].ID)
			require.NotNil(t, route.Items[0].Current, "node %d stable Key %d", node, key)
			assert.Equal(t, want[key], *route.Items[0].Current, "node %d stable Key %d", node, key)
			assert.Equal(t, "cluster", route.Items[0].Scope)
		}
	}
}

type capacityClusterProvider struct {
	mu          sync.Mutex
	server      *httptest.Server
	credentials []string
	kind        string
	calls       []*capacityClusterCall
	activePools map[string]int
	peakPools   map[string]int
	closed      chan struct{}
}

type capacityClusterCall struct {
	provider  *capacityClusterProvider
	serial    int
	key       int
	groupID   string
	tag       string
	startedAt time.Time
	proceed   chan struct{}
	done      chan struct{}
	once      sync.Once
	canceled  bool
}

func newCapacityClusterProvider(t *testing.T, kind string) *capacityClusterProvider {
	t.Helper()
	provider := &capacityClusterProvider{kind: kind, activePools: map[string]int{}, peakPools: map[string]int{}, closed: make(chan struct{})}
	for index := range capacityClusterModels {
		provider.credentials = append(provider.credentials, fmt.Sprintf("capacity-synthetic-upstream-key-%d", index))
	}
	provider.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var request struct {
			Model    string `json:"model"`
			Messages []struct {
				Content string `json:"content"`
			} `json:"messages"`
		}
		if common.DecodeJson(io.LimitReader(r.Body, 1<<20), &request) != nil || len(request.Messages) == 0 {
			http.Error(w, "invalid capacity fixture request", http.StatusBadRequest)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		_ = r.Body.Close()
		key := -1
		for index, credential := range provider.credentials {
			if r.Header.Get("Authorization") == "Bearer "+credential {
				key = index
				break
			}
		}
		if key < 0 || request.Model != capacityClusterModels[key] {
			http.Error(w, "capacity fixture selected the wrong allocation", http.StatusBadRequest)
			return
		}
		pool := "tested"
		if key == 2 {
			pool = "control"
		} else if key == 3 || provider.kind == "private" && key == 1 {
			pool = "other"
		}
		provider.mu.Lock()
		call := &capacityClusterCall{provider: provider, serial: len(provider.calls) + 1, key: key, tag: request.Messages[0].Content,
			startedAt: time.Now(), proceed: make(chan struct{}), done: make(chan struct{})}
		provider.calls = append(provider.calls, call)
		provider.activePools[pool]++
		provider.peakPools[pool] = max(provider.peakPools[pool], provider.activePools[pool])
		provider.mu.Unlock()
		defer func() {
			provider.mu.Lock()
			provider.activePools[pool]--
			close(call.done)
			provider.mu.Unlock()
		}()
		select {
		case <-call.proceed:
			w.Header().Set("Content-Type", "application/json")
			body, err := common.Marshal(map[string]any{
				"id": "capacity-held-response", "object": "chat.completion", "model": request.Model,
				"choices": []map[string]any{{"index": 0, "message": map[string]string{"role": "assistant", "content": "capacity-ok"}, "finish_reason": "stop"}},
				"usage":   map[string]int{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
			})
			if err != nil {
				http.Error(w, "capacity fixture encoding failed", http.StatusInternalServerError)
				return
			}
			_, _ = w.Write(body)
		case <-r.Context().Done():
			provider.mu.Lock()
			call.canceled = true
			provider.mu.Unlock()
		case <-provider.closed:
		}
	}))
	t.Cleanup(func() {
		close(provider.closed)
		provider.server.CloseClientConnections()
		provider.server.Close()
	})
	return provider
}

func (p *capacityClusterProvider) total() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *capacityClusterProvider) active() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	total := 0
	for _, count := range p.activePools {
		total += count
	}
	return total
}

func (p *capacityClusterProvider) peak(pool string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.peakPools[pool]
}

func (p *capacityClusterProvider) find(attempt *capacityClusterAttempt) *capacityClusterCall {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, call := range p.calls {
		if call.serial <= attempt.after || call.key != attempt.key {
			continue
		}
		if attempt.diagnostic || call.tag == attempt.tag {
			return call
		}
	}
	return nil
}

func (c *capacityClusterCall) release() {
	c.once.Do(func() { close(c.proceed) })
}

func (c *capacityClusterCall) ended() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

func (c *capacityClusterCall) wasCanceled() bool {
	c.provider.mu.Lock()
	defer c.provider.mu.Unlock()
	return c.canceled
}
