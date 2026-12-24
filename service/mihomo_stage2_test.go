package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestManagedMihomoBadNodeIsIsolatedFromTheRestOfThePlan proves a single bad
// node in the local plan does not take the instance down: the healthy node is
// still pushed and becomes ready, and the bad node is reported with its reason
// and stays unavailable (never direct).
func TestManagedMihomoBadNodeIsIsolatedFromTheRestOfThePlan(t *testing.T) {
	db := managedProxyStoreFixture(t)
	result, err := ImportClashSubscription(t.Context(), ClashSubscriptionImport{Name: "Source", Source: "file",
		Data: []byte("proxies: [{name: Good, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}, {name: Bad, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node}]")})
	require.NoError(t, err)
	var nodes []model.ProxyNode
	require.NoError(t, db.Where("subscription_id = ?", result.SubscriptionID).Order("id").Find(&nodes).Error)
	require.Len(t, nodes, 2)
	localMihomoFixture(t, db)
	for i := range nodes {
		_, err = model.SetProxyNodeEnabled(t.Context(), nodes[i].Id, true)
		require.NoError(t, err)
	}
	// Break one node's config envelope so the plan builder cannot open it. The
	// snapshot still lists the enabled node, and the plan builder skips it to
	// isolate the failure. BeginLocalMihomoPlan realigns proxy rows on write, so
	// a supported node flag is not sufficient; the sealed config is the durable
	// input that actually fails.
	require.NoError(t, db.Model(&model.ProxyNode{}).Where("id = ?", nodes[1].Id).Update("config", "broken-envelope").Error)

	previous := localMihomoClientFactory
	prevCheck := localMihomoListenerCheck
	var pushed string
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(request *http.Request) (*http.Response, error) {
			body, readErr := io.ReadAll(request.Body)
			require.NoError(t, readErr)
			pushed = string(body)
			return &http.Response{StatusCode: http.StatusNoContent, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}}, nil
		})}
	}
	localMihomoListenerCheck = func(context.Context, *model.Proxy) error { return nil }
	t.Cleanup(func() {
		localMihomoClientFactory = previous
		localMihomoListenerCheck = prevCheck
	})

	applied, err := SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	var partial *PartialPlanSyncError
	require.ErrorAs(t, err, &partial)
	assert.ErrorIs(t, err, ErrMihomoSync)
	assert.Equal(t, 1, applied, "the healthy node stays usable")
	require.NotEmpty(t, partial.Skipped)
	assert.Equal(t, LocalMihomoReasonNodeInvalid, partial.Skipped[0].Code)
	assert.Contains(t, pushed, "local-node-")
	assert.NotContains(t, pushed, "local-node-"+strconv.Itoa(nodes[1].Id))

	ready := model.LocalMihomoReadySnapshot()
	require.Len(t, ready, 1)
	assert.True(t, ready[nodes[0].Id].Ready, "only the healthy node is ready on this host")
	assert.False(t, ready[nodes[1].Id].Ready, "the bad node is never marked ready")
}

func TestLocalMihomoReconcileReportsBoundedReasonWhenProcessCannotStart(t *testing.T) {
	managedProxyStoreFixture(t)
	localMihomoFixture(t, model.DB)
	previous := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.process = &ManagedMihomoProcess{
		BinaryPath: "C:/does-not-exist/mihomo",
		WorkDir:    t.TempDir(),
	}
	t.Cleanup(func() {
		defaultLocalMihomoManager.process = previous
		setLocalMihomoStatus(SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled})
	})
	status := ReconcileLocalMihomoNow(context.Background())
	assert.Equal(t, LocalMihomoStatusFailed, status.Status)
	require.NotNil(t, status.Reason)
	assert.Equal(t, LocalMihomoReasonBinaryMissing, status.Reason.Code)
}

func TestSyncLocalMihomoKeepsTypedReasonForRejectedConfig(t *testing.T) {
	managedProxyStoreFixture(t)
	localMihomoFixture(t, model.DB)
	previous := localMihomoClientFactory
	localMihomoClientFactory = func() *http.Client {
		return &http.Client{Transport: firstByteTestTransport(func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadRequest, Body: io.NopCloser(strings.NewReader("bad config")), Header: http.Header{}}, nil
		})}
	}
	t.Cleanup(func() { localMihomoClientFactory = previous })
	_, err := SyncLocalMihomo(t.Context(), "synthetic-local-listener-secret")
	require.Error(t, err)
	var failure *SyncLocalMihomoFailure
	assert.True(t, errors.As(err, &failure))
	if failure != nil {
		assert.Equal(t, LocalMihomoReasonConfigRejected, failure.Code)
	}
}

// TestReconcileLocalMihomoTimeoutCoversStartupAndSync proves the async
// reconcile deadline is longer than the kernel startup window plus the plan
// push and listener checks, so a slow but healthy deploy is not cancelled
// mid-flight and reported as listener_failed.
func TestReconcileLocalMihomoTimeoutCoversStartupAndSync(t *testing.T) {
	startup := NewManagedMihomoProcess().startupWait()
	assert.Greater(t, ReconcileLocalMihomoTimeout, startup+35*time.Second,
		"the reconcile deadline must cover the 20s startup window and the 30s plan push plus listener checks")
}

// TestReconcilePublishesDeployStartTimestamp proves the phase timestamp moves
// only when a new deployment starts so the cluster view measures the
// unresponsive window from the deployment phase, not the instance heartbeat.
func TestReconcilePublishesDeployStartTimestamp(t *testing.T) {
	previous := defaultLocalMihomoManager.process
	defaultLocalMihomoManager.process = &ManagedMihomoProcess{
		BinaryPath: "C:/does-not-exist/mihomo",
		WorkDir:    t.TempDir(),
	}
	managedProxyStoreFixture(t)
	localMihomoFixture(t, model.DB)
	t.Cleanup(func() {
		defaultLocalMihomoManager.process = previous
		setLocalMihomoStatus(SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled})
	})
	before := common.GetTimestamp()
	status := ReconcileLocalMihomoNow(context.Background())
	assert.GreaterOrEqual(t, status.DeployStartedAt, before,
		"the failed status carries the deployment start timestamp")
	// A pending status published while a phase is running also carries it.
	pending := SystemInstanceMihomoInfo{Status: LocalMihomoStatusPending, Phase: "applying", DeployStartedAt: status.DeployStartedAt}
	assert.True(t, localMihomoInfoEqual(pending, pending))
	moved := pending
	moved.DeployStartedAt = pending.DeployStartedAt + 1
	assert.False(t, localMihomoInfoEqual(pending, moved),
		"a changed deployment timestamp counts as a status change for the heartbeat")
}

// TestStartFailureMapsPortInUseStderr proves the bind race between the pre-flight
// port probe and the kernel's own bind still reports port_in_use.
func TestStartFailureMapsPortInUseStderr(t *testing.T) {
	failure := managedMihomoExitFailure(nil, "Listen failed: listen tcp 127.0.0.1:9090: bind: address already in use")
	var startErr *managedMihomoStartError
	require.ErrorAs(t, failure, &startErr)
	assert.Equal(t, LocalMihomoReasonPortInUse, startErr.code)
}

// The background loop reconciles every ten seconds. A healthy instance must
// stay ready while that check runs instead of flashing back to pending.
func TestPublishLocalMihomoPhaseKeepsReadyVisible(t *testing.T) {
	t.Cleanup(func() { setLocalMihomoStatus(SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled}) })
	ready := SystemInstanceMihomoInfo{Status: LocalMihomoStatusReady, Applied: 3}
	setLocalMihomoStatus(ready)
	publishLocalMihomoPhase("applying", 100)
	assert.Equal(t, ready, CurrentLocalMihomoStatus())

	setLocalMihomoStatus(SystemInstanceMihomoInfo{Status: LocalMihomoStatusDisabled})
	publishLocalMihomoPhase("starting", 100)
	assert.Equal(t, SystemInstanceMihomoInfo{Status: LocalMihomoStatusPending, Phase: "starting", DeployStartedAt: 100}, CurrentLocalMihomoStatus())
}
