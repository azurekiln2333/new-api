# Design — account-pool channel type

Parent: `12-10-account-management/prd.md`. Depends on child 1 (accounts) and child 2 (proxies). Billing gate: `.agents/rules/billing.md` was read in full for this design. This child adds no new billing path (section 6).

## 1. Boundary

A new channel type, `ChannelTypeAccountPool` (next free constant in `constant/channel.go`, name "Account pool"). Existing channel types, their adaptors and their tests are not modified, except for extracting reusable functions with unchanged callers (section 4). Channels of other types never read the accounts table.

## 2. Channel configuration

- `ChannelSettings` gains `account_pool: {platform: "anthropic"|"openai", account_ids: []int}`. These are optional pointer/omitempty fields, absent on every existing channel.
- The channel editor shows an "Accounts" multi-select (filtered by platform, with status and usage) only for this type. The channel `key` field is unused for this type, and validation accepts an empty key only for this type.
- Platforms in this child: Claude (`anthropic` oauth / setup-token) and Codex (`openai` oauth). Other platforms are approved for queued P2 task `12-12-sub2api-pool-platforms-and-antiban`. Its optional per-channel `bindings` overrides and shared wide dialog extend the existing `account_ids` contract after this child ships.

## 3. Account selection (`service/account_pool_select.go`)

Port the filters and ordering from sub2api's scheduler (`internal/service/` scheduler/gateway selection):
- Eligible means `status=active`, `schedulable`, not expired (an expired account with `auto_pause_on_expired` is set to disabled), and `now >=` each of `rate_limit_reset_at`, `overload_until`, `temp_unschedulable_until`.
- Order: lowest `priority` number first, then least recently used (`last_used_at`).
- Concurrency: each account has `concurrency` slots, held through the same capacity mechanism PR67 uses for Keys (`model/channel_key_entry.go` concurrency + the relay capacity lease). A full account is skipped, and when every account is full the request returns the existing channel-capacity-saturated error.
- Sticky sessions are optional and off by default; existing channel affinity settings apply unchanged.

## 4. Upstream requests

- **Codex:** reuse `relay/channel/codex` (request URL, headers, `OAuthKey` format `relay/channel/codex/oauth_key.go:9-18`). The adaptor takes its credential from an interface. Today's caller passes the channel key, and the account-pool caller passes the account's decrypted credentials. Refresh reuses `service/codex_oauth.go` (token URL `https://auth.openai.com/oauth/token`). Extract the token exchange from `RefreshCodexChannelCredential` (`service/codex_credential_refresh.go:48`) into a function on an `OAuthKey`, and keep the channel function's behaviour and tests identical.
- **Claude:** new-api has no Claude OAuth path today. Port from sub2api, keeping the LGPL notice: refresh (`internal/pkg/oauth/oauth.go:19-23`, client id and `https://platform.claude.com/v1/oauth/token`) and request shaping for OAuth tokens (`internal/pkg/claude/constants.go:14-15` betas `oauth-2025-04-20`, `claude-code-20250219`; system prompt identity block and body rules `internal/service/gateway_claude_oauth_body.go`; headers in the gateway service). The new adaptor `relay/channel/accountpool/claude_oauth.go` wraps the existing Claude adaptor for conversion and response handling, and replaces only the auth headers and OAuth body shaping.
- Each request uses the account's proxy (child 2) through `service/http_client.go`'s existing proxy client builder, keyed by proxy URL.

## 5. Token refresh and errors

- Refresh happens 1 hour before expiry (sub2api `RefreshBeforeExpiryHours`, `token_refresh_service.go:508`) on use, and on any 401. A per-account single flight (in-process mutex plus a Redis lock when Redis is enabled) prevents duplicate refreshes. Refreshed credentials are sealed and saved with a discard SQL logger.
- Error classes come from sub2api gateway error handling:
  - 429 with a reset header sets `rate_limited_at`/`rate_limit_reset_at`.
  - 529 or overload sets `overload_until` (default 5 min).
  - A 401 after refresh, or a 403, sets `status=error` with `error_message`.
  - Other 5xx errors use temp-unschedulable with a reason.
- Each error triggers failover to the next eligible account within the same request, bounded by the existing relay retry budget (`service/relay_error.go` DecideRelayRetry semantics unchanged for other channel types). The account page shows the cooldown and the reason.

## 6. Billing (no new path)

The request goes through the normal relay billing of the converted format (Claude messages / OpenAI responses). Usage comes from the upstream response exactly as the existing Claude and Codex adaptors parse it. The account's `rate_multiplier` is not applied to user billing in this child. It stays stored for display, and applying it would be a new multiplier that needs `PriceData.AddOtherRatio` and the user's decision. No change is made to pre-consume, settle, refund or `OtherRatios`. Billing tests stay unchanged and green.

## 7. Compatibility

- New channel type plus optional settings fields. The upgrade adds no column to existing tables, because settings are JSON.
- A channel of any other type behaves byte-for-byte as before, which regression tests assert on the request headers/URL of the existing Claude and Codex adaptors.
- Rollback: the old binary sees an unknown type and does not select it. Document that account-pool channels must be disabled before downgrading.
