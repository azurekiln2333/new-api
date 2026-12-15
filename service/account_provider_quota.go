package service

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// AccountQuotaBucket is display-only native quota, never gateway billing. A
// missing quantity is unknown; pointer zero is a measured zero. Units never mix.
type AccountQuotaBucket struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Label       string   `json:"label"`
	Unit        string   `json:"unit"`
	State       string   `json:"state"`
	Total       *float64 `json:"total,omitempty"`
	Used        *float64 `json:"used,omitempty"`
	Remaining   *float64 `json:"remaining,omitempty"`
	Frozen      *float64 `json:"frozen,omitempty"`
	Utilization *float64 `json:"utilization,omitempty"`
	ResetAt     *int64   `json:"reset_at,omitempty"`
	ExpiresAt   *int64   `json:"expires_at,omitempty"`
}

const (
	accountQuotaBodyLimit   = 1 << 20
	accountQuotaBucketLimit = 64
	accountQuotaMaxUnix     = 253402300799
)

var codeBuddyQuotaBucketID = regexp.MustCompile(`^codebuddy\.(?:(?:cn-cli|cn-work|intl-cli|intl-work)\.)?credits\.[0-9a-f]{24}\.[1-9][0-9]{0,3}$`)

func accountQuotaObject(raw []byte) map[string]common.RawMessage {
	var object map[string]common.RawMessage
	if common.GetJsonType(raw) != "object" || common.Unmarshal(raw, &object) != nil {
		return nil
	}
	return object
}

// Parse exact decimal source lexemes before unit conversion. Reject exponent
// expansion before big.Rat allocates: a credential-free response is still input.
func accountQuotaRational(raw common.RawMessage) (*big.Rat, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	text := string(raw)
	if common.GetJsonType(raw) == "string" {
		if common.Unmarshal(raw, &text) != nil {
			return nil, ErrAccountUsageResponse
		}
		text = strings.TrimSpace(text)
	}
	if text == "" || len(text) > 128 {
		return nil, ErrAccountUsageResponse
	}
	// Require JSON number syntax even when a provider sends a quoted number;
	// big.Rat alone also accepts fractions and hexadecimal, which aren't quota.
	var numeric common.RawMessage
	if common.DecodeJsonBody(strings.NewReader(text), &numeric) != nil || common.GetJsonType(numeric) != "number" {
		return nil, ErrAccountUsageResponse
	}
	if at := strings.IndexAny(text, "eE"); at >= 0 {
		exponent, err := strconv.Atoi(text[at+1:])
		if err != nil || exponent < -308 || exponent > 308 {
			return nil, ErrAccountUsageResponse
		}
	}
	value, valid := new(big.Rat).SetString(text)
	if !valid || value.Sign() < 0 {
		return nil, ErrAccountUsageResponse
	}
	converted, _ := value.Float64()
	if value.Sign() != 0 && converted == 0 || math.IsNaN(converted) || math.IsInf(converted, 0) {
		return nil, ErrAccountUsageResponse
	}
	return value, nil
}

func accountQuotaAmount(value *big.Rat, divisor int64) *float64 {
	if value == nil {
		return nil
	}
	converted, _ := new(big.Rat).Quo(value, new(big.Rat).SetInt64(divisor)).Float64()
	return &converted
}

func accountQuotaTimestamp(raw common.RawMessage) *int64 {
	if value, err := accountQuotaRational(raw); err == nil && value != nil {
		if value.Cmp(new(big.Rat).SetInt64(1e12)) >= 0 {
			value.Quo(value, new(big.Rat).SetInt64(1000))
		}
		if value.Cmp(new(big.Rat).SetInt64(accountQuotaMaxUnix)) <= 0 {
			seconds := new(big.Int).Quo(value.Num(), value.Denom()).Int64()
			return &seconds
		}
	}
	var text string
	if common.Unmarshal(raw, &text) != nil || len(text) > 40 {
		return nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, text)
	if err != nil || parsed.Unix() < 0 || parsed.Unix() > accountQuotaMaxUnix {
		return nil
	}
	seconds := parsed.Unix()
	return &seconds
}

func ParseCNBAccountUsage(quota, volume []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(quota) == 0 || len(volume) == 0 || len(quota) > accountQuotaBodyLimit || len(volume) > accountQuotaBodyLimit || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	allowances, consumption := accountQuotaObject(quota), accountQuotaObject(volume)
	if allowances == nil || consumption == nil {
		return nil, ErrAccountUsageResponse
	}
	result := &AccountUsageSnapshot{FetchedAt: fetchedAt}
	for _, resource := range []struct {
		field, id, label, unit, frozen string
		divisor                        int64
	}{
		{"credit_in_milli", "cnb.credits", "CNB credits", "credits", "freeze_credit_in_milli", 1000},
		{"dev_in_sec", "cnb.dev-core-hours", "Development core hours", "core_hours", "freeze_dev_in_sec", 3600},
		{"ci_in_sec", "cnb.ci-core-hours", "CI core hours", "core_hours", "", 3600},
	} {
		allowanceRaw, allowancePresent := allowances[resource.field]
		allowance := accountQuotaObject(allowanceRaw)
		if allowancePresent && allowance == nil && !bytes.Equal(bytes.TrimSpace(allowanceRaw), []byte("null")) {
			return nil, ErrAccountUsageResponse
		}
		total, totalErr := accountQuotaRational(allowance["total"])
		used, usedErr := accountQuotaRational(consumption[resource.field])
		if totalErr != nil || usedErr != nil {
			return nil, ErrAccountUsageResponse
		}
		if total == nil || used == nil {
			if resource.unit == "credits" {
				return nil, ErrAccountUsageResponse
			}
			// An incomplete optional resource is unknown, not an all-zero grant.
			continue
		}
		var frozen *big.Rat
		if resource.frozen != "" {
			raw, present := consumption[resource.frozen]
			var err error
			frozen, err = accountQuotaRational(raw)
			if err != nil || present && frozen == nil {
				return nil, ErrAccountUsageResponse
			}
			if !present && resource.unit == "credits" {
				frozen = new(big.Rat)
			}
		}
		remaining := new(big.Rat).Sub(total, used)
		if frozen != nil {
			remaining.Sub(remaining, frozen)
		}
		if remaining.Sign() < 0 {
			remaining.SetInt64(0)
		}
		bucket := AccountQuotaBucket{ID: resource.id, Kind: resource.unit, Label: resource.label, Unit: resource.unit, State: "known",
			Total: accountQuotaAmount(total, resource.divisor), Used: accountQuotaAmount(used, resource.divisor), Remaining: accountQuotaAmount(remaining, resource.divisor), Frozen: accountQuotaAmount(frozen, resource.divisor)}
		if total.Sign() > 0 {
			utilized := new(big.Rat).Set(used)
			if frozen != nil {
				utilized.Add(utilized, frozen)
			}
			percent, _ := new(big.Rat).Mul(new(big.Rat).Quo(utilized, total), new(big.Rat).SetInt64(100)).Float64()
			if !math.IsInf(percent, 0) {
				bucket.Utilization = &percent
			}
		}
		result.QuotaBuckets = append(result.QuotaBuckets, bucket)
	}
	return result, nil
}

var codeBuddyRemainingFields = []string{"SlicePeriodCapacityRemainPrecise", "SlicePeriodCapacityRemain", "CycleCapacityRemainPrecise", "CycleCapacityRemain", "CapacityRemainPrecise", "CapacityRemain", "RemainPrecise", "Remain", "Remaining", "Balance"}
var codeBuddyTotalFields = []string{"SlicePeriodCapacitySizePrecise", "SlicePeriodCapacitySize", "CycleCapacitySizePrecise", "CycleCapacitySize", "CycleCapacityPrecise", "CycleCapacity", "CapacityPrecise", "Capacity", "TotalCapacityPrecise", "TotalCapacity", "PackageCapacity", "Quota", "Amount"}
var codeBuddyExpiryFields = []string{"DeductionEndTime", "ExpiredTime", "SlicePeriodEndTime", "PackageEndTime", "EndTime", "CycleEndTime", "ExpireTime", "ExpirationTime", "ValidEndTime", "ValidPeriodEndTime", "EndAt", "ExpireAt"}

type codeBuddyQuotaPage struct {
	snapshot *AccountUsageSnapshot
	rows     int
	paged    bool
}

func codeBuddyQuotaValue(object map[string]common.RawMessage, fields []string) (*big.Rat, error) {
	for _, field := range fields {
		raw := bytes.TrimSpace(object[field])
		if len(raw) == 0 || bytes.Equal(raw, []byte("null")) || bytes.Equal(raw, []byte(`""`)) {
			continue
		}
		return accountQuotaRational(raw)
	}
	return nil, nil
}

func ParseCodeBuddyAccountUsage(body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	page, err := parseCodeBuddyQuotaPage(body, fetchedAt, "", nil)
	if err != nil {
		return nil, err
	}
	return page.snapshot, nil
}

func parseCodeBuddyQuotaPage(body []byte, fetchedAt int64, profile string, occurrences map[string]int) (*codeBuddyQuotaPage, error) {
	if len(body) == 0 || len(body) > accountQuotaBodyLimit || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	root := accountQuotaObject(body)
	if root == nil {
		return nil, ErrAccountUsageResponse
	}
	if raw := root["code"]; len(raw) > 0 && !bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		code, err := accountQuotaRational(raw)
		if err != nil || code == nil || code.Cmp(new(big.Rat)) != 0 && code.Cmp(new(big.Rat).SetInt64(200)) != 0 {
			return nil, ErrAccountUsageResponse
		}
	}
	data := accountQuotaObject(root["data"])
	nested := accountQuotaObject(data["data"])
	response, nestedResponse := accountQuotaObject(data["Response"]), accountQuotaObject(nested["Response"])
	for _, wrapper := range []map[string]common.RawMessage{response, nestedResponse} {
		if raw := bytes.TrimSpace(wrapper["Error"]); len(raw) > 0 && !bytes.Equal(raw, []byte("null")) {
			return nil, ErrAccountUsageResponse
		}
	}
	page := &codeBuddyQuotaPage{snapshot: &AccountUsageSnapshot{FetchedAt: fetchedAt}}
	for _, candidate := range []map[string]common.RawMessage{nested, data, root} {
		raw, exists := candidate["limitNum"]
		if !exists {
			raw, exists = candidate["limit_num"]
		}
		if !exists {
			continue
		}
		if bytes.Equal(bytes.TrimSpace(raw), []byte("-1")) || bytes.Equal(bytes.TrimSpace(raw), []byte(`"-1"`)) {
			page.snapshot.QuotaBuckets = []AccountQuotaBucket{{ID: "codebuddy.enterprise-credits", Kind: "credits", Label: "Enterprise credit balance", Unit: "credits", State: "unlimited"}}
			return page, nil
		}
		total, err := accountQuotaRational(raw)
		if err != nil || total == nil {
			return nil, ErrAccountUsageResponse
		}
		used, err := codeBuddyQuotaValue(candidate, []string{"credit", "used_num"})
		if err != nil {
			return nil, err
		}
		bucket := AccountQuotaBucket{ID: "codebuddy.enterprise-credits", Kind: "credits", Label: "Enterprise credit balance", Unit: "credits", State: "partial", Total: accountQuotaAmount(total, 1), Used: accountQuotaAmount(used, 1)}
		if used != nil {
			remaining := new(big.Rat).Sub(total, used)
			if remaining.Sign() < 0 {
				remaining.SetInt64(0)
			}
			bucket.Remaining, bucket.State = accountQuotaAmount(remaining, 1), "known"
			if total.Sign() > 0 {
				percent, _ := new(big.Rat).Mul(new(big.Rat).Quo(used, total), new(big.Rat).SetInt64(100)).Float64()
				if !math.IsInf(percent, 0) {
					bucket.Utilization = &percent
				}
			}
		}
		for _, key := range []string{"cycleResetTime", "CycleResetTime", "cycle_reset_time"} {
			if bucket.ResetAt = accountQuotaTimestamp(candidate[key]); bucket.ResetAt != nil {
				break
			}
		}
		page.snapshot.QuotaBuckets = []AccountQuotaBucket{bucket}
		return page, nil
	}
	var rows []map[string]common.RawMessage
	native, partial, found := false, false, false
	for _, candidate := range []map[string]common.RawMessage{root, accountQuotaObject(root["credits"]), data, nested} {
		if candidate == nil {
			continue
		}
		for _, flag := range []string{"partial", "unlimited", "enterprise"} {
			if raw, present := candidate[flag]; present && common.GetJsonType(raw) != "boolean" {
				return nil, ErrAccountUsageResponse
			}
		}
		var unlimited, enterprise bool
		_ = common.Unmarshal(candidate["unlimited"], &unlimited)
		_ = common.Unmarshal(candidate["enterprise"], &enterprise)
		if unlimited {
			if !enterprise {
				return nil, ErrAccountUsageResponse
			}
			page.snapshot.QuotaBuckets = []AccountQuotaBucket{{ID: "codebuddy.enterprise-credits", Kind: "credits", Label: "Enterprise credit balance", Unit: "credits", State: "unlimited"}}
			return page, nil
		}
		if raw, exists := candidate["segments"]; exists {
			if common.GetJsonType(raw) != "array" || common.Unmarshal(raw, &rows) != nil {
				return nil, ErrAccountUsageResponse
			}
			if flag, present := candidate["partial"]; present && (common.GetJsonType(flag) != "boolean" || common.Unmarshal(flag, &partial) != nil) {
				return nil, ErrAccountUsageResponse
			}
			native, found = true, true
			if len(rows) == 0 {
				balance, err := accountQuotaRational(candidate["credits"])
				if err != nil || balance == nil {
					return nil, ErrAccountUsageResponse
				}
				state := "known"
				if partial {
					state = "partial"
				}
				page.snapshot.QuotaBuckets = []AccountQuotaBucket{{ID: "codebuddy.credits", Kind: "credits", Label: "Credit balance", Unit: "credits", State: state, Remaining: accountQuotaAmount(balance, 1)}}
				return page, nil
			}
			break
		}
	}
	if !found {
		for _, candidate := range []map[string]common.RawMessage{accountQuotaObject(response["Data"]), accountQuotaObject(nestedResponse["Data"]), data} {
			raw, exists := candidate["Accounts"]
			if !exists {
				raw, exists = candidate["accounts"]
			}
			if !exists {
				continue
			}
			if common.GetJsonType(raw) != "array" || common.Unmarshal(raw, &rows) != nil {
				return nil, ErrAccountUsageResponse
			}
			page.paged, page.rows, found = true, len(rows), true
			break
		}
	}
	if !found || len(rows) > 2000 {
		return nil, ErrAccountUsageResponse
	}
	if len(rows) == 0 {
		zero := 0.0
		page.snapshot.QuotaBuckets = []AccountQuotaBucket{{ID: "codebuddy.credits", Kind: "credits", Label: "Credit balance", Unit: "credits", State: "known", Remaining: &zero}}
		return page, nil
	}
	if occurrences == nil {
		occurrences = map[string]int{}
	}
	for _, row := range rows {
		if row == nil {
			return nil, ErrAccountUsageResponse
		}
		items := []map[string]common.RawMessage{row}
		if raw, exists := row["SlicePeriodUsageDetails"]; exists {
			var details []map[string]common.RawMessage
			if common.GetJsonType(raw) != "array" || common.Unmarshal(raw, &details) != nil || len(details) > 2000 {
				return nil, ErrAccountUsageResponse
			}
			if len(details) > 0 {
				items = details
			}
		}
		for _, item := range items {
			if item == nil {
				return nil, ErrAccountUsageResponse
			}
			if len(page.snapshot.QuotaBuckets) == accountQuotaBucketLimit {
				partial = true
				break
			}
			remainingFields, totalFields := codeBuddyRemainingFields, codeBuddyTotalFields
			if native {
				remainingFields, totalFields = []string{"remaining"}, []string{"total"}
			}
			remaining, err := codeBuddyQuotaValue(item, remainingFields)
			if err != nil {
				return nil, err
			}
			total, err := codeBuddyQuotaValue(item, totalFields)
			if err != nil {
				return nil, err
			}
			if remaining != nil && total != nil && remaining.Cmp(total) > 0 {
				return nil, ErrAccountUsageResponse
			}
			bucket := AccountQuotaBucket{Kind: "credits", Label: "Credit balance", Unit: "credits", State: "known", Total: accountQuotaAmount(total, 1), Remaining: accountQuotaAmount(remaining, 1)}
			if total == nil && remaining == nil {
				bucket.State = "unknown"
			} else if total == nil || remaining == nil {
				bucket.State = "partial"
			}
			if total != nil && remaining != nil {
				bucket.Used = accountQuotaAmount(new(big.Rat).Sub(total, remaining), 1)
			}
			if total != nil && remaining != nil && total.Sign() > 0 {
				percent, _ := new(big.Rat).Mul(new(big.Rat).Quo(new(big.Rat).Sub(total, remaining), total), new(big.Rat).SetInt64(100)).Float64()
				bucket.Utilization = &percent
			}
			expiryFields := codeBuddyExpiryFields
			if native {
				expiryFields = []string{"expires_at"}
			}
			for _, key := range expiryFields {
				bucket.ExpiresAt = accountQuotaTimestamp(item[key])
				if bucket.ExpiresAt == nil {
					bucket.ExpiresAt = accountQuotaTimestamp(row[key])
				}
				if bucket.ExpiresAt != nil {
					break
				}
			}
			// Amounts and display names are not identities. Keep the native
			// package/slice boundaries stable across quota refreshes/reordering.
			identity := make([]common.RawMessage, 0, 9)
			for _, key := range []string{"PackageCode", "SlicePeriodBeginTime", "SlicePeriodEndTime", "CycleBeginTime", "CycleEndTime", "ExpiredTime", "PackageEndTime", "expires_at"} {
				value := item[key]
				if len(value) == 0 {
					value = row[key]
				}
				if len(value) == 0 {
					value = common.RawMessage("null")
				}
				identity = append(identity, value)
			}
			encoded, err := common.Marshal(identity)
			if err != nil {
				return nil, ErrAccountUsageResponse
			}
			digest := sha256.Sum256(encoded)
			base := "codebuddy.credits." + hex.EncodeToString(digest[:12])
			if profile != "" {
				base = "codebuddy." + profile + ".credits." + hex.EncodeToString(digest[:12])
			}
			occurrences[base]++
			bucket.ID = fmt.Sprintf("%s.%d", base, occurrences[base])
			page.snapshot.QuotaBuckets = append(page.snapshot.QuotaBuckets, bucket)
		}
	}
	if partial {
		for i := range page.snapshot.QuotaBuckets {
			page.snapshot.QuotaBuckets[i].State = "partial"
		}
	}
	return page, nil
}

func parseAccountProviderQuotaCache(platform string, body []byte, fetchedAt int64) (*AccountUsageSnapshot, error) {
	if len(body) == 0 || len(body) > accountQuotaBodyLimit || fetchedAt < 0 {
		return nil, ErrAccountUsageResponse
	}
	var cached struct {
		Buckets []AccountQuotaBucket `json:"quota_buckets"`
	}
	if common.Unmarshal(body, &cached) != nil || len(cached.Buckets) == 0 || len(cached.Buckets) > accountQuotaBucketLimit {
		return nil, ErrAccountUsageResponse
	}
	seen := map[string]bool{}
	for i := range cached.Buckets {
		bucket := &cached.Buckets[i]
		if seen[bucket.ID] || !slices.Contains([]string{"known", "unknown", "partial", "unlimited"}, bucket.State) {
			return nil, ErrAccountUsageResponse
		}
		seen[bucket.ID] = true
		if platform == "cnb" {
			if bucket.Total == nil || bucket.Used == nil || bucket.Remaining == nil || bucket.State != "known" || bucket.ResetAt != nil || bucket.ExpiresAt != nil {
				return nil, ErrAccountUsageResponse
			}
			switch bucket.ID {
			case "cnb.credits":
				bucket.Label, bucket.Kind, bucket.Unit = "CNB credits", "credits", "credits"
			case "cnb.dev-core-hours":
				bucket.Label, bucket.Kind, bucket.Unit = "Development core hours", "core_hours", "core_hours"
			case "cnb.ci-core-hours":
				bucket.Label, bucket.Kind, bucket.Unit = "CI core hours", "core_hours", "core_hours"
			default:
				return nil, ErrAccountUsageResponse
			}
			if bucket.ID == "cnb.credits" && bucket.Frozen == nil {
				return nil, ErrAccountUsageResponse
			}
			if bucket.ID == "cnb.ci-core-hours" {
				bucket.Frozen = nil
			}
		} else {
			if platform != "codebuddy" && platform != "workbuddy" || bucket.ID != "codebuddy.credits" && bucket.ID != "codebuddy.enterprise-credits" && !codeBuddyQuotaBucketID.MatchString(bucket.ID) {
				return nil, ErrAccountUsageResponse
			}
			bucket.Label, bucket.Kind, bucket.Unit = "Credit balance", "credits", "credits"
			if bucket.ID == "codebuddy.enterprise-credits" {
				bucket.Label = "Enterprise credit balance"
			}
			if bucket.State == "unlimited" && bucket.ID != "codebuddy.enterprise-credits" {
				return nil, ErrAccountUsageResponse
			}
			bucket.Frozen = nil
		}
		for _, quantity := range []*float64{bucket.Total, bucket.Used, bucket.Remaining, bucket.Frozen, bucket.Utilization} {
			if quantity != nil && (math.IsNaN(*quantity) || math.IsInf(*quantity, 0) || *quantity < 0) {
				return nil, ErrAccountUsageResponse
			}
		}
		if bucket.State == "known" && bucket.Total == nil && bucket.Used == nil && bucket.Remaining == nil && bucket.Frozen == nil {
			return nil, ErrAccountUsageResponse
		}
		if platform == "cnb" && (bucket.State != "known" || bucket.Total == nil || bucket.Used == nil || bucket.Remaining == nil) {
			return nil, ErrAccountUsageResponse
		}
		if bucket.State == "unknown" || bucket.State == "unlimited" {
			bucket.Total, bucket.Used, bucket.Remaining, bucket.Frozen, bucket.Utilization = nil, nil, nil, nil, nil
		}
		for _, at := range []*int64{bucket.ResetAt, bucket.ExpiresAt} {
			if at != nil && (*at < 0 || *at > accountQuotaMaxUnix) {
				return nil, ErrAccountUsageResponse
			}
		}
	}
	if platform == "cnb" && !seen["cnb.credits"] {
		return nil, ErrAccountUsageResponse
	}
	return &AccountUsageSnapshot{QuotaBuckets: cached.Buckets, FetchedAt: fetchedAt}, nil
}

func accountUsageFailure(class string, fetchedAt int64) *AccountUsageSnapshot {
	snapshot := &AccountUsageSnapshot{ErrorClass: class, FetchedAt: fetchedAt}
	switch class {
	case "auth":
		snapshot.Message = "Access token expired"
	case "proxy":
		snapshot.Message = "Account proxy is unavailable"
	case "timeout":
		snapshot.Message = "Account usage request timed out"
	case "network", "upstream":
		snapshot.Message = "Failed to fetch account usage"
	case "rate_limit":
		snapshot.Message = "Account usage is rate limited"
	case "unsupported":
		snapshot.Message = "Plan usage is not supported for this account"
	default:
		snapshot.ErrorClass, snapshot.Message = "response", ErrAccountUsageResponse.Error()
	}
	return snapshot
}
