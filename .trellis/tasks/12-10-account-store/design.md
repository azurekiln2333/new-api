# Design — account store and management page

Parent: `12-10-account-management/prd.md`. Research: `E:/MyNewProjects/Temp/new-api-account-mgmt-notes-20261210/handoff-account-mgmt.md`.
Source to port: `D:/My2KProjects/sub2api` (LGPL-3.0). Port behaviour into new-api's Go/GORM + React code. Never copy Vue code. Files that port Go logic keep the sub2api LGPL copyright notice at the top.

## 1. Boundary

Only new tables, new endpoints and a new page. There are no relay, billing, channel or existing-page changes. This child stores accounts and shows their plan usage. Child 4 relays with them. Child 2 fills `proxy_id`.

## 2. Data model (`model/account.go`, registered in `model/main.go` AutoMigrate next to `&ChannelKeyEntry{}`)

`Account` mirrors sub2api `ent/schema/account.go:54-200`. These fields are dropped: `load_factor`, `parent_account_id`, `quota_dimension` (spark shadow accounts), session-window fields and `proxy_fallback_origin_id`.

| Field | GORM type | Notes |
|---|---|---|
| Id | int, PK | GORM generated |
| Name | varchar(100), not null, index | |
| Notes | text | |
| Platform | varchar(50), not null, index | `anthropic`, `openai` first; other sub2api platform strings are stored and listed but marked "relay not supported yet" |
| Type | varchar(20), not null, index | `oauth`, `setup-token`, `apikey`, `upstream` (sub2api `domain/constants.go:65-70`) |
| Credentials | text | AEAD envelope (section 3); plaintext is a JSON object |
| Extra | text | JSON object, not secret |
| ProxyId | *int, index | nullable; FK enforced in code, not DB |
| Concurrency | int | default 3 set in code (no GORM boolean/default tags) |
| Priority | int, index | default 50 in code |
| RateMultiplier | float64 | default 1.0 in code; stored only, used by child 4 |
| Status | varchar(20), index | `active`, `disabled`, `error` |
| ErrorMessage | text | |
| Schedulable | bool | set in code, no `default:true` tag (AGENTS.md boolean rule) |
| ExpiresAt, LastUsedAt, RateLimitedAt, RateLimitResetAt, OverloadUntil, TempUnschedulableUntil | int64 unix seconds, 0 = none | new-api stores times as int64 |
| TempUnschedulableReason | varchar(255) | |
| AutoPauseOnExpired | bool | |
| UsageSnapshot | text | last fetched plan usage JSON (section 5) |
| UsageFetchedAt | int64 | |
| CreatedTime, UpdatedTime, DeletedAt | int64 / gorm.DeletedAt | soft delete like sub2api |

Indexes match sub2api `account.go:237-251`, limited to the kept fields.

## 3. Secrets at rest

- New `common/secret_box.go`: `SealSecret(plaintext []byte, purpose string) (string, error)` and `OpenSecret(envelope, purpose string) ([]byte, error)`. It uses AES-256-GCM with a random 12-byte nonce. The key is HKDF-SHA256 over `CRYPTO_SECRET`, info `new-api/secret-box/v1/<purpose>`. The envelope is `v1:` + base64(nonce‖ciphertext). The AAD is the purpose plus the row id, so a sealed value cannot be moved to another row.
- `common/init.go:62-66` falls back to `SessionSecret` when `CRYPTO_SECRET` is unset. Creating or importing an account fails with a clear error when neither env var is set, because the secret is then process-random and data would be undecryptable after restart. The same helper is reused by child 2 (proxy passwords), child 3 (CPA key) and `12-10-site-model-moderation`.
- Credentials are root-only. List and detail responses return `credentials_masked`: each key is present, each value is shown as `abcd…wxyz` or `set`. Full values are returned only by export, which is root-only and audited. Logs, audit params and error strings never include credential values. Tests assert this on every endpoint.
- OWASP references for the PR: ASVS 5.0 V11 (cryptography), V13 (configuration/secrets), V16 (security logging). Cheat sheets: Cryptographic Storage, Secrets Management.

## 4. API (`controller/account.go`, `service/account*.go`, routes in `router/api-router.go` under `/api/account`)

All routes use `middleware.RootAuth()`, the same as `/option` (`router/api-router.go:232-233`). Admin (non-root) access can be added later through a Casbin resource; it is not needed now.

| Method | Path | sub2api source |
|---|---|---|
| GET | `/api/account/?p=&page_size=&keyword=&platform=&type=&status=&proxy_id=` | AccountsView list filters |
| GET | `/api/account/:id` | detail (masked) |
| POST | `/api/account/` | Create |
| PUT | `/api/account/:id` | Update. A blank credential field keeps the stored value; an explicit `clear` removes it |
| DELETE | `/api/account/:id` | Delete (soft) |
| POST | `/api/account/batch/delete` | BatchDelete |
| POST | `/api/account/batch/clear-error` | BatchClearError |
| POST | `/api/account/batch/update-credentials` | BatchUpdateCredentials |
| POST | `/api/account/batch/refresh-usage` | BatchRefresh (usage only in this child; token refresh is child 4) |
| POST | `/api/account/:id/usage` | refresh one account's usage |
| GET | `/api/account/export?ids=` | ExportData (`account_data.go:100`) |
| POST | `/api/account/import` | ImportData (`account_data.go:228`) |

Responses use new-api's `common.ApiSuccess` and `common.ApiErrorT` shapes. Messages are English source text with frontend locale keys.

## 5. Import / export (sub2api compatible)

- Types are copied field for field from `account_data.go:27-94`: `DataPayload{type:"sub2api-data", version:1, exported_at, proxies[], accounts[]}`, `DataProxy`, `DataAccount`, `DataImportResult{proxy_created, proxy_reused, proxy_failed, account_created, account_failed, errors[]}`. Import also accepts `type: "sub2api-bundle"`.
- Proxy linking follows `account_data.go:96-98,255-300`. `proxy_key` = `protocol|host|port|username|password`. An existing proxy with the same key is reused. `backup_proxy_name` is resolved by name. When child 2 is not merged yet, the proxies table does not exist. In that case import keeps each account's `proxy_key` in `Extra.import_proxy_key` and child 2 links it on its first migration. This is covered by a test in child 2.
- Account rows are validated (non-empty name, platform, type, credentials object). Failures go to `errors[]` with kind/name/message and never abort the batch. Each account is inserted in its own transaction.
- Export returns the same format with credentials in clear, for root only, as `Content-Disposition: attachment`. An audit entry records the account count only.

## 6. Plan usage

- Claude (`anthropic` + `oauth`/`setup-token`): `GET https://api.anthropic.com/api/oauth/usage`, headers `Authorization: Bearer <access_token>` and `anthropic-beta: oauth-2025-04-20` (sub2api `repository/claude_usage_service.go:16,56-67`). The response keeps `five_hour`, `seven_day` and `seven_day_opus` as `{utilization, resets_at}`.
- Codex (`openai` + `oauth`): reuse new-api's existing wham client. `controller/codex_usage.go:24-185` and `service/codex_oauth.go` already call `https://chatgpt.com/backend-api/wham/usage` for Codex channels. Extract the request builder into a function that takes a credential instead of a channel, keeping the channel caller unchanged. The response keeps `rate_limit.primary_window` / `secondary_window` `{used_percent, limit_window_seconds, reset_at}` (sub2api `openai_quota_service.go:45-63`).
- Results are stored in `UsageSnapshot` + `UsageFetchedAt`. Refresh is manual (row button, batch) plus on page open when the snapshot is older than 5 minutes. There is no background poller in this child. Requests use the account's proxy once child 2 lands. Timeout is 15 s. A failure is stored as `{error_class, message}` and shown inline.
- An expired access token makes usage fail with `auth`. Token refresh is child 4. The UI shows "Token expired, refresh in child 4" as the inline error text: the English key "Access token expired".

## 7. Frontend (`web/src/features/accounts/`)

- The folder structure copies `web/src/features/redemption-codes/`: `api.ts`, `types.ts`, `constants.ts`, `index.tsx`, `components/{accounts-table,accounts-columns,accounts-mobile-list,accounts-mutate-drawer,accounts-details-dialog,accounts-import-dialog,accounts-primary-buttons,data-table-bulk-actions,data-table-row-actions,accounts-provider,account-usage-cell}.tsx`, `lib/`.
- Route: `web/src/routes/_authenticated/accounts/index.tsx`, root only, guarded like the other root pages. Sidebar: a new item "Accounts" in the Admin group of `web/src/hooks/use-sidebar-data.ts` (after Channels, line ~191), shown only to root. The user may move it later.
- The create/edit drawer has a platform select, a type select, credential fields per type (Claude OAuth: access_token, refresh_token, expires_at; setup-token: token; Codex: access_token, refresh_token, id_token, account_id), notes, concurrency, priority, rate multiplier, expiry and auto-pause. Credential inputs are write-only. On edit they show "configured", and leaving them empty keeps the stored value.
- The usage cell reuses the status/progress bar style of the model square cards (`web/src/features/pricing/` status bars) and channel cards. Labels: 5h, 7d, 7d Opus for Claude; Primary/Secondary window for Codex. Each bar shows its reset time. An error shows an inline icon with the message.
- Reuse `DataTable` (toolbar, pagination, bulk actions), `ConfirmDialog` for deletes, `CopyButton`, and the details dialog pattern from redemption codes. Row click opens details, as in PR #43. The page supports phone width, light and dark, and seven locales through `web/scripts/add-missing-keys.mjs`.

## 8. Compatibility and rollout

- Pure addition: there is no change to existing tables, and a fresh database or an upgrade from the latest release gains three new tables at most (accounts now, proxies in child 2).
- Rollback: the old binary ignores the new tables.
- Accounts are not used by relay until child 4, so production behaviour is unchanged.
