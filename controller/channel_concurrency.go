package controller

import (
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// maxChannelConcurrencyIds bounds one dashboard batch so a crafted query cannot
// turn the cards' single request into an unbounded database or coordinator read.
const maxChannelConcurrencyIds = 200

// ChannelConcurrencyKeyEntry is one stable Key allocation's live reading.
// Current is the Key's live attempt count, nil when unavailable, never a
// fabricated zero. Limit is the cap of the pool that admits this Key: nil for
// an unlimited pool (an explicit-zero Key, or an inherited Key of a channel
// with no positive shared limit). A configured limit stays known even when
// Current is unknown (nil). Pool is "key" when the Key
// owns an independent pool (positive max_concurrent_requests), otherwise
// "unlimited" for an explicit-zero Key or "shared" for an inherited Key that
// consumes the channel's shared pool.
type ChannelConcurrencyKeyEntry struct {
	Id      int64  `json:"id,string"`
	Current *int   `json:"current"`
	Limit   *int   `json:"limit"`
	Pool    string `json:"pool"`
}

// ChannelConcurrencyEntry is one channel's live attempt sample. Current is nil
// when the coordinator could not be read, never as a stand-in for zero. Limit
// is nil for an unlimited channel; no fabricated number is reported there.
// Shared is the channel's shared-pool live count (inherited Keys on a limited
// channel or unattributed owners), nil when the coordinator is unavailable.
// Keys lists every active allocation. On an unavailable sample each Current
// stays nil (unknown) while the configured Pool and Limit remain known.
type ChannelConcurrencyEntry struct {
	Id         int                          `json:"id"`
	Current    *int                         `json:"current"`
	Limit      *int                         `json:"limit"`
	Scope      string                       `json:"scope"`
	SampleTime int64                        `json:"sample_time"`
	Shared     *int                         `json:"shared"`
	Keys       []ChannelConcurrencyKeyEntry `json:"keys,omitempty"`
}

// channelConcurrencyObservedAllocationsHook lets a test act between reading
// the allocations and reading the live counts of one request. Production
// leaves it nil.
var channelConcurrencyObservedAllocationsHook func(channelIds []int)

// GetChannelConcurrency returns live concurrency for the channels listed in the
// ids query. Cards and an open detail share this one bounded response: one
// database read supplies the configured limits, one coordinator round trip the
// counts. Channels that do not exist are omitted.
func GetChannelConcurrency(c *gin.Context) {
	channelIds := make([]int, 0, maxChannelConcurrencyIds)
	seen := make(map[int]struct{}, maxChannelConcurrencyIds)
	for part := range strings.SplitSeq(c.Query("ids"), ",") {
		id, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		channelIds = append(channelIds, id)
		if len(channelIds) > maxChannelConcurrencyIds {
			// The batch bound is a contract with the card list: an explicit
			// error is safer than silently sampling only the first ids.
			common.ApiErrorT(c, "Too many items in batch request, maximum is {{max}}", map[string]any{"max": maxChannelConcurrencyIds})
			return
		}
	}
	if len(channelIds) == 0 {
		common.ApiErrorT(c, "Invalid channel ID")
		return
	}
	channels, err := model.GetChannelConcurrencySettings(channelIds)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	limits := make(map[int]*int, len(channels))
	for _, channel := range channels {
		settings := dto.ChannelSettings{}
		if channel.Setting != nil && *channel.Setting != "" {
			// GetSetting repairs malformed persisted JSON. A dashboard sample
			// must remain read-only, including when configuration is invalid.
			if err := common.UnmarshalJsonStr(*channel.Setting, &settings); err != nil {
				common.ApiErrorT(c, "Invalid channel settings format: {{error}}", map[string]any{"error": err.Error()})
				return
			}
		}
		limit := settings.MaxConcurrentRequests
		if limit != nil && *limit <= 0 {
			// A stored zero is unlimited admission, so the API reports null
			// rather than a limit of zero.
			limit = nil
		}
		limits[channel.Id] = limit
	}
	// One allocation read and one observation per request: the channel total,
	// the shared pool and every Key come from the same instant and the same
	// allocation list, so a Key added or admitted mid-request cannot be zero-
	// filled into an older sample.
	entriesByChannel, err := model.GetChannelKeyAllocationsForConcurrency(channelIds)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	allocations := make(map[int][]service.ChannelConcurrencyKeyAllocation, len(entriesByChannel))
	for channelId, entries := range entriesByChannel {
		list := make([]service.ChannelConcurrencyKeyAllocation, 0, len(entries))
		for _, entry := range entries {
			list = append(list, service.ChannelConcurrencyKeyAllocation{EntryID: entry.Id, MaxConcurrentRequests: entry.MaxConcurrentRequests})
		}
		allocations[channelId] = list
	}
	if channelConcurrencyObservedAllocationsHook != nil {
		channelConcurrencyObservedAllocationsHook(channelIds)
	}
	snapshots := service.ReadChannelConcurrencySnapshot(c.Request.Context(), channelIds, allocations)
	items := make([]ChannelConcurrencyEntry, 0, len(channels))
	for _, channelId := range channelIds {
		limit, known := limits[channelId]
		if !known {
			continue
		}
		snapshot := snapshots[channelId]
		entry := ChannelConcurrencyEntry{
			Id:         channelId,
			Current:    snapshot.Total,
			Limit:      limit,
			Scope:      snapshot.Scope,
			SampleTime: snapshot.SampleTime.UnixMilli(),
			Shared:     snapshot.Shared,
		}
		// The rows always come from the allocation list read for this request,
		// so a failed or incomplete live sample still lists every configured Key
		// with its Pool and Limit known and Current nil (unknown), never a
		// fabricated zero and never a missing row.
		live := make(map[int64]service.ChannelConcurrencyKey, len(snapshot.Keys))
		for _, key := range snapshot.Keys {
			live[key.EntryID] = key
		}
		for _, allocation := range allocations[channelId] {
			key := live[allocation.EntryID]
			keyEntry := ChannelConcurrencyKeyEntry{Id: allocation.EntryID, Pool: "shared", Limit: limit}
			var override *int
			if key.MaxConcurrentRequests != nil {
				override = key.MaxConcurrentRequests
			} else {
				override = allocation.MaxConcurrentRequests
			}
			if override != nil {
				if *override > 0 {
					value := *override
					keyEntry.Pool = "key"
					keyEntry.Limit = &value
				} else {
					keyEntry.Pool = "unlimited"
					keyEntry.Limit = nil
				}
			}
			// Current is set only from an available snapshot for a listed
			// allocation; otherwise it stays nil (Unknown) while the row and
			// its configured limit remain visible.
			keyEntry.Current = key.Current
			entry.Keys = append(entry.Keys, keyEntry)
		}
		items = append(items, entry)
	}
	common.ApiSuccess(c, gin.H{"items": items})
}
