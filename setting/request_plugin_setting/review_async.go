package request_plugin_setting

import (
	"github.com/QuantumNous/new-api/common"
)

// Async review options live in the same instance config as the sync ones, so an
// instance keeps one configuration and the Security audit center is never given a
// second reviewer config. This file is the host side only: it reads the optional
// members out of an instance's stored config. The plugin that reviews declares the
// properties and their UI; nothing here adds an option key or a settings screen.

// Defaults an instance gets when it declares no async member. They are
// deliberately conservative: no sampling, no non-hit records, one worker.
const (
	DefaultReviewSampleRate    = 0
	DefaultReviewRecordNonHits = false
	DefaultReviewWorkerCount   = 1
	DefaultReviewQueueSize     = 32
)

// Host limits enforced after the plugin schema accepted the config, so a plugin
// update cannot raise the gateway's own budget.
const (
	MaxReviewWorkers       = 4
	MaxReviewQueueSize     = 512
	MaxReviewRetentionDays = 3650
)

// ReviewAsyncConfig is the host-side view of the async members of one instance
// config. Every field is optional in the stored JSON, so a config saved before
// async review existed keeps working unchanged.
type ReviewAsyncConfig struct {
	// SampleRate is the percentage of new session turns the background reviewer
	// examines. Zero disables sampling for this instance.
	SampleRate int
	// RecordNonHits stores a record for a reviewed turn that found nothing.
	RecordNonHits bool
	// WorkerCount and QueueSize size this instance's background review work.
	WorkerCount int
	QueueSize   int
	// HitRetentionDays and NonHitRetentionDays bound how long those records stay.
	// Zero leaves the existing audit retention in charge.
	HitRetentionDays    int
	NonHitRetentionDays int
}

// ReadReviewAsyncConfig reads the async members out of an instance config without
// mutating it. An absent member reads as its default, an explicit zero stays zero
// where zero is meaningful (sample rate), and a value outside the host budget is
// clamped instead of trusted.
//
// A missing or non-positive worker count or queue size falls back to the default
// rather than to zero: zero workers would stall review forever, which is never the
// intent of an instance that enabled async review.
func ReadReviewAsyncConfig(config common.RawMessage) ReviewAsyncConfig {
	values := ReviewAsyncConfig{
		SampleRate:    DefaultReviewSampleRate,
		RecordNonHits: DefaultReviewRecordNonHits,
		WorkerCount:   DefaultReviewWorkerCount,
		QueueSize:     DefaultReviewQueueSize,
	}
	if len(config) == 0 {
		return values
	}
	// Pointers distinguish an absent member from an explicit zero.
	var stored struct {
		SampleRate          *int  `json:"sample_rate"`
		RecordNonHits       *bool `json:"record_non_hits"`
		WorkerCount         *int  `json:"worker_count"`
		QueueSize           *int  `json:"queue_size"`
		HitRetentionDays    *int  `json:"hit_retention_days"`
		NonHitRetentionDays *int  `json:"non_hit_retention_days"`
	}
	if err := common.Unmarshal(config, &stored); err != nil {
		return values
	}
	if stored.SampleRate != nil {
		values.SampleRate = min(max(*stored.SampleRate, 0), 100)
	}
	if stored.RecordNonHits != nil {
		values.RecordNonHits = *stored.RecordNonHits
	}
	if stored.WorkerCount != nil && *stored.WorkerCount > 0 {
		values.WorkerCount = min(*stored.WorkerCount, MaxReviewWorkers)
	}
	if stored.QueueSize != nil && *stored.QueueSize > 0 {
		values.QueueSize = min(*stored.QueueSize, MaxReviewQueueSize)
	}
	if stored.HitRetentionDays != nil {
		values.HitRetentionDays = min(max(*stored.HitRetentionDays, 0), MaxReviewRetentionDays)
	}
	if stored.NonHitRetentionDays != nil {
		values.NonHitRetentionDays = min(max(*stored.NonHitRetentionDays, 0), MaxReviewRetentionDays)
	}
	return values
}

// SamplesTurn reports whether this instance should review the given turn ordinal
// (1-based). A rate of 100 reviews every turn and 0 reviews none, so an operator
// can turn the async path off for one instance without disabling the plugin.
func (c ReviewAsyncConfig) SamplesTurn(ordinal int64) bool {
	if c.SampleRate <= 0 || ordinal <= 0 {
		return false
	}
	if c.SampleRate >= 100 {
		return true
	}
	return ordinal%100 < int64(c.SampleRate)
}
