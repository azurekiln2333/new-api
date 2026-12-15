package request_plugin_setting

import (
	"testing"

	"github.com/QuantumNous/new-api/common"

	"github.com/stretchr/testify/assert"
)

// C2 async review configuration contract.
//
// The async options (sample rate, record non-hits, worker count, queue size and
// the hit/non-hit retention pair) belong to the same request-processing instance
// that already owns the review, not to a new settings surface. The plugin that
// reviews declares them in its own meta.configSchema; the host only reads
// Instance.Config with documented defaults and its own hard limits.
//
// These tests pin the host half of that contract. They do not declare the plugin
// schema and they do not add a second configuration surface.

// TestReviewAsyncConfigDefaults proves an instance that declares no async member
// gets the documented defaults instead of zero values that would mean "no
// workers".
func TestReviewAsyncConfigDefaults(t *testing.T) {
	for name, raw := range map[string]string{
		"absent-config":  ``,
		"empty-object":   `{}`,
		"unrelated-only": `{"url":"https://api.openai.com/v1/moderations"}`,
		"invalid-json":   `{`,
		"non-object":     `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			values := ReadReviewAsyncConfig(common.RawMessage(raw))
			assert.Equal(t, DefaultReviewSampleRate, values.SampleRate)
			assert.Equal(t, DefaultReviewRecordNonHits, values.RecordNonHits)
			assert.Equal(t, DefaultReviewWorkerCount, values.WorkerCount, "a missing worker count must not mean zero workers")
			assert.Equal(t, DefaultReviewQueueSize, values.QueueSize)
			assert.Zero(t, values.HitRetentionDays)
			assert.Zero(t, values.NonHitRetentionDays)
		})
	}
}

// TestReviewAsyncConfigPreservesExplicitZero proves an explicit zero is honoured
// where it is meaningful: `sample_rate: 0` means "do not sample", not "use the
// default".
func TestReviewAsyncConfigPreservesExplicitZero(t *testing.T) {
	values := ReadReviewAsyncConfig(common.RawMessage(`{"sample_rate":0,"record_non_hits":false}`))
	assert.Zero(t, values.SampleRate)
	assert.False(t, values.RecordNonHits)
}

// TestReviewAsyncConfigReadsDeclaredValues proves a declared config is read as
// stored and the stored JSON is not rewritten.
func TestReviewAsyncConfigReadsDeclaredValues(t *testing.T) {
	raw := common.RawMessage(`{"url":"https://example.test/v1/moderations","sample_rate":25,"record_non_hits":true,"worker_count":2,"queue_size":64,"hit_retention_days":30,"non_hit_retention_days":3}`)
	before := string(raw)
	values := ReadReviewAsyncConfig(raw)
	assert.Equal(t, 25, values.SampleRate)
	assert.True(t, values.RecordNonHits)
	assert.Equal(t, 2, values.WorkerCount)
	assert.Equal(t, 64, values.QueueSize)
	assert.Equal(t, 30, values.HitRetentionDays)
	assert.Equal(t, 3, values.NonHitRetentionDays)
	assert.Equal(t, before, string(raw), "reading the async options must not rewrite the stored config")
}

// TestReviewAsyncConfigClampsHostLimits proves the host limit wins over a stored
// value, so a saved config cannot size a worker pool beyond the gateway budget.
func TestReviewAsyncConfigClampsHostLimits(t *testing.T) {
	values := ReadReviewAsyncConfig(common.RawMessage(`{"sample_rate":500,"worker_count":99,"queue_size":100000,"hit_retention_days":-5}`))
	assert.Equal(t, 100, values.SampleRate, "a sample rate is a percentage")
	assert.Equal(t, MaxReviewWorkers, values.WorkerCount)
	assert.Equal(t, MaxReviewQueueSize, values.QueueSize)
	assert.Zero(t, values.HitRetentionDays, "a negative retention is not a valid age")

	maximum := ReadReviewAsyncConfig(common.RawMessage(`{"hit_retention_days":999999}`))
	assert.Equal(t, MaxReviewRetentionDays, maximum.HitRetentionDays)

	minimum := ReadReviewAsyncConfig(common.RawMessage(`{"worker_count":0,"queue_size":0}`))
	assert.Equal(t, DefaultReviewWorkerCount, minimum.WorkerCount, "zero workers would stall review forever")
	assert.Equal(t, DefaultReviewQueueSize, minimum.QueueSize)
}

// TestReviewAsyncConfigSampling proves the sample rate is a percentage of turns:
// zero samples nothing, 100 samples everything, and a middle rate is stable for a
// given ordinal so the same turn is not randomly reviewed twice or skipped.
func TestReviewAsyncConfigSampling(t *testing.T) {
	off := ReviewAsyncConfig{SampleRate: 0}
	assert.False(t, off.SamplesTurn(1))
	assert.False(t, off.SamplesTurn(50))

	all := ReviewAsyncConfig{SampleRate: 100}
	assert.True(t, all.SamplesTurn(1))
	assert.True(t, all.SamplesTurn(97))

	quarter := ReviewAsyncConfig{SampleRate: 25}
	assert.True(t, quarter.SamplesTurn(1))
	assert.True(t, quarter.SamplesTurn(25))
	assert.False(t, quarter.SamplesTurn(26))
	assert.False(t, quarter.SamplesTurn(100))
	assert.Equal(t, quarter.SamplesTurn(37), quarter.SamplesTurn(37))
	// The decision depends only on the ordinal, so a retried run of the same turn
	// makes the same decision instead of sampling it twice or skipping it.
	assert.False(t, quarter.SamplesTurn(0), "an unknown turn ordinal is not sampled")
}
