package testutil

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// PrepareSessionSigningKey installs the real startup reporter prerequisite in an
// existing fixture. Session reads never bootstrap missing authority metadata.
func PrepareSessionSigningKey(t *testing.T, database *gorm.DB) {
	t.Helper()
	require.Same(t, database, model.DB)
	require.NoError(t, database.AutoMigrate(&model.SystemInstance{}, &model.SessionSigningKeyEpoch{}))
	model.ResetUserSessionSigningKeyState()
	t.Cleanup(model.ResetUserSessionSigningKeyState)
	nodeName := strings.TrimSpace(common.GetNodeIdentity().Name)
	if nodeName == "" {
		var err error
		nodeName, err = os.Hostname()
		require.NoError(t, err)
	}
	require.NoError(t, model.ReportSystemInstanceHeartbeat(nodeName, nil, common.StartTime))
	// A committed heartbeat re-arms this node's read lease, so a request in the
	// fixture is served without taking the signing-key head lock.
	require.NoError(t, model.GrantUserSessionSigningKeyReadLease(model.DB))
}
