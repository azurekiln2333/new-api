package dto

import (
	_ "embed"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// The channel editor imports the same contract as the independent Go module.
//
//go:embed channel_429_avoid.json
var channel429AvoidContract []byte

type channel429AvoidBounds struct {
	ThresholdDefault int `json:"threshold_default"`
	ThresholdMin     int `json:"threshold_min"`
	ThresholdMax     int `json:"threshold_max"`
	CooldownDefault  int `json:"cooldown_default"`
	CooldownMin      int `json:"cooldown_min"`
	CooldownMax      int `json:"cooldown_max"`
}

var channel429AvoidLimits = func() channel429AvoidBounds {
	var limits channel429AvoidBounds
	if err := kitutil.Unmarshal(channel429AvoidContract, &limits); err != nil {
		panic("invalid embedded channel 429 avoidance limits")
	}
	return limits
}()

// AvoidAfter429Policy applies defaults on reads, without rewriting stored JSON.
// Invalid persisted policy is ignored rather than making routing unavailable.
func (s ChannelSettings) AvoidAfter429Policy() (threshold, cooldownSeconds int, enabled bool) {
	if !s.AvoidAfter429Enabled {
		return 0, 0, false
	}
	threshold, cooldownSeconds = channel429AvoidLimits.ThresholdDefault, channel429AvoidLimits.CooldownDefault
	if s.AvoidAfter429Threshold != nil {
		threshold = *s.AvoidAfter429Threshold
	}
	if s.AvoidAfter429CooldownSeconds != nil {
		cooldownSeconds = *s.AvoidAfter429CooldownSeconds
	}
	if threshold < channel429AvoidLimits.ThresholdMin || threshold > channel429AvoidLimits.ThresholdMax ||
		cooldownSeconds < channel429AvoidLimits.CooldownMin || cooldownSeconds > channel429AvoidLimits.CooldownMax {
		return 0, 0, false
	}
	return threshold, cooldownSeconds, true
}
