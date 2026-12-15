package request_plugin_setting_test

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/setting/request_plugin_setting"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// C2 async review has no settings surface of its own. The six async members are
// declared, validated and stored by the same request processing instance config
// that already holds the reviewer target, so the Security audit center never gets
// a second reviewer configuration (D4/D6).
//
// This pins the two halves together: a plugin may declare the members in its real
// meta.configSchema, the host accepts the saved config, and the host-side reader
// sees exactly the declared values.
const asyncReviewPlugin = `export const meta = {apiVersion: 1, key: "rp-async-review", name: "Async review", version: "1.0.0", author: {name: "Test"},
  configSchema: {type: "object", properties: {
    url: {type: "string", format: "url", title: "Review URL"},
    sample_rate: {type: "integer", minimum: 0, maximum: 100, default: 0, title: "Sample rate"},
    record_non_hits: {type: "boolean", default: false, title: "Record non-hits"},
    worker_count: {type: "integer", minimum: 1, default: 1, title: "Workers"},
    queue_size: {type: "integer", minimum: 1, default: 32, title: "Queue size"},
    hit_retention_days: {type: "integer", minimum: 0, default: 0, title: "Hit retention"},
    non_hit_retention_days: {type: "integer", minimum: 0, default: 0, title: "Non-hit retention"}}}};
export function ingress(ctx, req) { return {action: "continue"}; }`

func TestReviewAsyncMembersLiveInTheInstanceConfigSchema(t *testing.T) {
	plugin, err := jsplugin.CompilePlugin(asyncReviewPlugin, jsplugin.Options{})
	require.NoError(t, err)

	// A plugin that declares no async member keeps working: the host reader falls
	// back to its defaults instead of requiring the members.
	declared, err := plugin.ValidateConfig(common.RawMessage(`{"url":"https://review.example.test/v1/chat/completions"}`))
	require.NoError(t, err)
	values := request_plugin_setting.ReadReviewAsyncConfig(declared)
	assert.Equal(t, request_plugin_setting.DefaultReviewSampleRate, values.SampleRate)
	assert.Equal(t, request_plugin_setting.DefaultReviewWorkerCount, values.WorkerCount)
	assert.Equal(t, request_plugin_setting.DefaultReviewQueueSize, values.QueueSize)

	// The declared values survive schema validation and are read back unchanged, so
	// the async options are stored by the instance, not by a new option key.
	saved := common.RawMessage(`{"url":"https://review.example.test/v1/chat/completions",` +
		`"sample_rate":25,"record_non_hits":true,"worker_count":2,"queue_size":64,` +
		`"hit_retention_days":30,"non_hit_retention_days":3}`)
	validated, err := plugin.ValidateConfig(saved)
	require.NoError(t, err)
	values = request_plugin_setting.ReadReviewAsyncConfig(validated)
	assert.Equal(t, 25, values.SampleRate)
	assert.True(t, values.RecordNonHits)
	assert.Equal(t, 2, values.WorkerCount)
	assert.Equal(t, 64, values.QueueSize)
	assert.Equal(t, 30, values.HitRetentionDays)
	assert.Equal(t, 3, values.NonHitRetentionDays)

	// The schema is the boundary that rejects a nonsensical value before it is ever
	// stored, and the host clamps anything that reached it another way.
	_, err = plugin.ValidateConfig(common.RawMessage(`{"sample_rate":101}`))
	require.Error(t, err, "a sample rate is a percentage")
	clamped := request_plugin_setting.ReadReviewAsyncConfig(common.RawMessage(`{"sample_rate":101,"worker_count":99}`))
	assert.Equal(t, 100, clamped.SampleRate)
	assert.Equal(t, request_plugin_setting.MaxReviewWorkers, clamped.WorkerCount)
}
