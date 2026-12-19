# R69 design

- Migrate R69 commits `c7fb80506`, `a6c5fac47`, `b0ee8a742` and their tests only; inspect each historical diff against current main. Ignore intermediate integration commits and all unrelated branch changes.
- `service/token_counter.go` uses `TokenCountMeta.Files` and `FileSource.GetRawData`; subtract only inline media raw payload sizes before text hold calculation, then add existing media-token estimate separately. Preserve exact missing-usage computation and request/body fallback.
- `service/quota.go` adds session cumulative usage and computes cumulative cost under current `RelayInfo.PriceData`/tier snapshot, reserving the total before forwarding response completion. Existing `BillingSession.Reserve*` and `SettleBilling` are the authority; do not manually charge/debit wallet or tokens.
- `relay/channel/openai/relay_realtime.go` serializes the two readers against finish, replaces estimated input with authoritative upstream usage, retains successful delivered usage on funding failure, and submits final aggregate once.
- Regression tests live in existing `relay/channel/openai/relay_responses_billing_test.go`, `relay/convert_request_error_test.go`, and `service/text_quota_test.go`.
