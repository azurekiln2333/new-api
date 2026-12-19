package service

import (
	"errors"
	"fmt"
	"math"
	"time"
	_ "time/tzdata"

	"github.com/QuantumNous/new-api/model"
)

const maxChannelCheckinJitterSeconds = 120 * 60

// NextChannelCheckinRun returns the nominal local calendar day and the next
// scheduled Unix timestamp. Existing plans are returned unchanged so a restart
// cannot redraw the delay. New plans draw one uniformly selected whole-minute
// delay from zero through JitterSeconds, which must be a whole-minute limit.
func NextChannelCheckinRun(state model.ChannelCheckinState, now time.Time, random func() float64) (string, int64, error) {
	if state.TimeZone == "" || state.TimeZone == "Local" {
		return "", 0, fmt.Errorf("invalid channel check-in time zone %q", state.TimeZone)
	}
	location, err := time.LoadLocation(state.TimeZone)
	if err != nil {
		return "", 0, fmt.Errorf("invalid channel check-in time zone %q", state.TimeZone)
	}
	clock := state.DailyTime
	if len(clock) != 5 || clock[2] != ':' || clock[0] < '0' || clock[0] > '2' || clock[1] < '0' || clock[1] > '9' || clock[3] < '0' || clock[3] > '5' || clock[4] < '0' || clock[4] > '9' {
		return "", 0, fmt.Errorf("invalid channel check-in daily time %q", state.DailyTime)
	}
	hour := int(clock[0]-'0')*10 + int(clock[1]-'0')
	minute := int(clock[3]-'0')*10 + int(clock[4]-'0')
	if hour > 23 {
		return "", 0, fmt.Errorf("invalid channel check-in daily time %q", state.DailyTime)
	}
	if state.JitterSeconds < 0 || state.JitterSeconds > maxChannelCheckinJitterSeconds || state.JitterSeconds%60 != 0 {
		return "", 0, fmt.Errorf("invalid channel check-in jitter seconds %d", state.JitterSeconds)
	}
	if state.ScheduledDay != "" {
		if state.NextRunAt <= 0 {
			return "", 0, errors.New("persisted channel check-in day has no valid timestamp")
		}
		day, err := time.Parse(time.DateOnly, state.ScheduledDay)
		if err != nil || day.Format(time.DateOnly) != state.ScheduledDay {
			return "", 0, fmt.Errorf("invalid persisted channel check-in day %q", state.ScheduledDay)
		}
		return state.ScheduledDay, state.NextRunAt, nil
	}
	if state.NextRunAt != 0 {
		return "", 0, errors.New("persisted channel check-in timestamp has no scheduled day")
	}
	if random == nil {
		return "", 0, errors.New("channel check-in random source is required")
	}

	delayDraw := random()
	if math.IsNaN(delayDraw) || math.IsInf(delayDraw, 0) || delayDraw < 0 || delayDraw >= 1 {
		return "", 0, errors.New("channel check-in random value must be in [0, 1)")
	}
	jitterMinutes := state.JitterSeconds / 60
	delayMinutes := int(math.Floor(delayDraw * float64(jitterMinutes+1)))
	delay := time.Duration(delayMinutes) * time.Minute

	localNow := now.In(location)
	firstDay := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, time.UTC)
	// The day of the last confirmed check-in is already consumed: its nominal
	// slot must not be offered again even when a fresh jitter draw would land
	// later than the confirmation time.
	confirmedDay := ""
	if state.LastConfirmedAt > 0 {
		confirmedDay = time.Unix(state.LastConfirmedAt, 0).In(location).Format(time.DateOnly)
	}
	if confirmedDay > firstDay.Format(time.DateOnly) {
		if parsedConfirmed, parseErr := time.Parse(time.DateOnly, confirmedDay); parseErr == nil {
			firstDay = parsedConfirmed
		}
	}
	for offset := range 3 {
		date := firstDay.AddDate(0, 0, offset)
		runAt := channelCheckinWallTimeUTC(date, hour, minute, location).Add(delay)
		scheduledDay := date.Format(time.DateOnly)
		runAtUnix := runAt.Unix()
		if !runAt.After(now) || scheduledDay == confirmedDay {
			continue
		}
		if len(scheduledDay) != len("2006-01-02") {
			continue
		}
		return scheduledDay, runAtUnix, nil
	}

	return "", 0, errors.New("could not calculate a future channel check-in run")
}

// channelCheckinWallTimeUTC resolves a local wall time with explicit behavior
// for DST transitions: gaps advance by the offset change, and folds select the
// earlier occurrence. Nearby offsets provide the real candidates without
// relying on time.Date's unspecified choice for ambiguous wall times.
func channelCheckinWallTimeUTC(date time.Time, hour, minute int, location *time.Location) time.Time {
	wall := time.Date(date.Year(), date.Month(), date.Day(), hour, minute, 0, 0, time.UTC)
	offsets := make(map[int]struct{})
	for sampleHour := -48; sampleHour <= 48; sampleHour += 6 {
		_, offset := wall.Add(time.Duration(sampleHour) * time.Hour).In(location).Zone()
		offsets[offset] = struct{}{}
	}

	var earliest, latest time.Time
	for offset := range offsets {
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if latest.IsZero() || candidate.After(latest) {
			latest = candidate
		}
		local := candidate.In(location)
		if local.Year() != date.Year() || local.Month() != date.Month() || local.Day() != date.Day() ||
			local.Hour() != hour || local.Minute() != minute || local.Second() != 0 {
			continue
		}
		if earliest.IsZero() || candidate.Before(earliest) {
			earliest = candidate
		}
	}
	if !earliest.IsZero() {
		return earliest
	}
	return latest
}
