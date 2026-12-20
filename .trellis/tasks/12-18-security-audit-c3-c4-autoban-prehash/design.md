# C3 auto-ban + C4 pre-hash — technical design

## Sources
- Requirement: `.trellis/tasks/12-12-security-audit/prd.md` C3/C4 lines 61-62, guardrail line 84.
- Research: `research/part-c-parity.md` §6, §8.7, §9.
- Existing contracts reused: `model/interception_log.go` (interception kinds/outcomes, `prehash` rule id), `model/log_request_session.go` (scoped session id / turn), `relay/requestplugin` (plan steps, review observer, `judgment`), `model/interception_log_test.go`, `web/src/features/security-audit/components/audit-risk-control-tab.tsx` (`RiskControlRuntime` JSON shape).

## Scope
Part C of the security-audit task: C3 suspicion score + auto-ban (default off) with audited root-only unban; C4 global flagged-hash list that blocks the same content synchronously without an AI call, with single delete and clear-all requiring re-authentication and writing audit records.

C2 (async review worker + `AsyncReviewFinding`) is **not** on `origin/main`; this branch builds on C1's synchronous review (`judgment=confirmed` in administrator `RequestPluginSteps`) and the existing `ReviewScheduler`/`ReviewGateDecision` only for runtime reporting.

## New data (primary DB)
- `SecurityAuditSuspicion` table `security_audit_suspicion`: per-user running score within a window; columns `user_id` (pk), `score int64`, `confirmed_violations int`, `window_started_at int64`, `last_seen int64`. Recompute/decay on read: on each new event, if `last_seen` older than window, reset score/violations and window start.
- `SecurityAuditBan` table `security_audit_bans`: `user_id` (pk), `banned_at int64`, `violations int`, `reason string`, `active bool`.
- `SecurityAuditPrehash` table `security_audit_prehash`: `hash` (varchar 64 pk, sha256 hex of the canonical message), `created_at`, `source` ("auto"|"root"), `category`, `length int`, `user_id`. In-memory cache (`sync.Map`) loaded at boot and refreshed by an option-change trigger; a process-local table scan fallback keeps cross-node correctness: the authoritative check is a DB lookup by hash (indexed PK) — no cache-only path.
- Options (`setting/operation_setting/audit_risk_setting.go`): `security_audit.auto_ban_enabled` (default false), `security_audit.auto_ban_threshold` (default 3, min 1), `security_audit.auto_ban_window_seconds` (default 3600, min 60), `security_audit.prehash_min_length` (default 24 runes). Stored through the existing option map with `SecurityAuditSettingsDiff` auditing.

## C3: suspicion + auto-ban
- Source of truth for violation: `relaycommon.RequestPluginStep.Judgment == "confirmed"` (a site-model review that returned `violates` with a valid category) AND a hard rejection (`Action == "reject"`) in the same step; steps are persisted in the usage log's admin `other.request_plugins`.
- **Hook point**: the request plugin pipeline already calls `relay/requestplugin.settle(c, outcome)` for every ingress/egress run. C3 adds, right after the step list is finalized, a call `auditRisk.Observe(c, outcome)` that:
  1. Finds `confirmed` review steps (category, verdict, instance, rule).
  2. For each, records an entry through a small interface `service.AuditRiskRecorder` registered by the service layer (import cycle: `relay/requestplugin` must not import `service`). The recorder runs asynchronously on a bounded channel (capacity 256, drop-oldest, non-blocking send) so the hot path never waits on the DB.
  3. The worker (`service/audit_risk.go`) updates `SecurityAuditSuspicion` (score +1 per confirmed violation; category weight: `malware`/`credential_theft` +3? — keep it simple: score += 1 per confirmed violation, documented) and checks auto-ban: if `auto_ban_enabled` and `confirmed_violations >= threshold` within the window, sets user status to `common.UserStatusBanned` (new constant `UserStatusBanned = 3`), inserts `SecurityAuditBan` row (idempotent by user_id), bumps `BumpUserAuthVersion(userID)` + `PublishUserAuthCache` so every node sees it within a request, writes an `audit_logs` record (`security_auto_ban`), and notifies the user (email/console via `NotifyUser` with a new `dto.NotifyTypeAutoBan`) and the root admin.
- **Exemptions**: admins/root are never auto-banned. Bans only when status is enabled. Idempotent: a user already banned is never banned twice; duplicate delivery of the same step (same instance+request) never increases the score twice (keyed by `request_id:instance:step_index` in a small dedupe set).
- **Unban**: `POST /api/security-audit/unban` body `{user_id}` — root only (`RoleRootUser`), step-up proof scope `security_audit.unban` with context `{user_id}` (`VerificationOperation{Scope: "audit.unban", Context: ...}` — matching the frontend comment `audit.unban`), sets status back to enabled, marks `SecurityAuditBan.active=false`, `BumpUserAuthVersion` + `PublishUserAuthCache`, writes an `audit_logs` record `security_unban`. Cross-node: `PublishUserAuthCache` publishes the new status; `GetUserCache` re-reads on auth version mismatch.
- **Runtime endpoint**: `GET /api/security-audit/risk-control` returns exactly the `RiskControlRuntime` JSON in `audit-risk-control-tab.tsx`: `queue` from the audit-review scheduler (`depth` = pending findings count or 0 when absent, `capacity`, `workers_active`, `workers_total`), `cpu_paused` from `CheckReviewGate(common.GetSystemStatus(), config)`, `cpu_usage`/`cpu_threshold` from the same sample, `auto_ban` from options, `suspicion.accounts` from `security_audit_suspicion` (non-zero score, window active, top N), `banned` from `security_audit_bans active`, `record_retention` from existing audit/log retention options (zeros when unset). Requires `authz.AuditRead`.
- **Response for banned users**: `UserStatusBanned` is rejected by the existing auth middleware status check (`status != UserStatusEnabled` → 403). Relay API token auth reads the cached user base; `PublishUserAuthCache` invalidates it.

## C4: global flagged pre-hash list
- **Hash**: `sha256(canonical_message)` where `canonical_message` = UTF-8 text of one self-contained message (a user-role text part), normalized by trimming leading/trailing whitespace and collapsing internal whitespace runs to a single space. Prefix `"prehash:v1\x00"` for domain separation. (`model/log_request_session.go`'s scoped session hash is a different domain and stays untouched.)
- **Synchronous check**: in `relay/requestplugin/plan.go` `runInstance`, before `plugin.CallTransform` for `request-filter` at ingress, when the instance config has `reviewEnabled == true` (a site-model review is configured — the prehash only replaces an AI call that would otherwise happen), extract the candidate messages from `body` (existing `msgscan.ScanMessages` scan; contiguous user text segments). For each candidate whose rune length >= `prehash_min_length`, compute the hash and check the list (sync cache backed by the DB primary key). On a hit: reject with `RuleID = "prehash"`, `HitAction = "reject"`, `Action = "reject"`, review `nil`; no review call is made. The step's `Judgment = "prehash_blocked"` is not a review verdict; `model/interception_log.go` already maps `RuleID == prehash` → `prehash_blocked`.
- **Admission**: after a confirmed review verdict (`Judgment == "confirmed"`), the async recorder may add the reviewed message's hash to the global list only when (a) the reviewed message is self-contained — the review request's text equals one candidate message and that message is the last user message with no other user-role history preceding it in the same request (single-turn self-contained), i.e. the request has exactly one user-role message, and (b) its length >= `prehash_min_length`, or (c) root confirms via `POST /api/security-audit/prehash` body `{text}` (requires step-up `audit.prehash.admit`? — root confirmation uses the same `audit.manage` scope). Contextual/multi-turn hits only update the session/suspicion and never enter the list. Messages shorter than the minimum never enter automatically; root confirmation can add any message.
- **List/manage API**: `GET /api/security-audit/prehash` paged list (`hash`, `category`, `source`, `length`, `created_at`, `preview` = first 24 runes of the original? — no, list stores no raw content, only hash + metadata); `DELETE /api/security-audit/prehash/:hash` and `POST /api/security-audit/prehash/clear` require step-up (`audit.prehash.delete`, `audit.prehash.clear`) and write `audit_logs` entries `security_prehash_delete` / `security_prehash_clear`. Cross-node: the list is read from the primary DB row-by-row on each hit (PK lookup) — no per-node cache staleness.
- **Frontend**: the risk-control tab's `banned` list and disabled `UnbanEntry` are wired to the new unban endpoint only if time permits in this branch; the backend contract is the primary deliverable and the tab already renders the runtime.

## Files (planned)
- `model/security_audit_risk.go` (+ `_test.go`) — tables, migrations, score/ban/prehash stores.
- `service/audit_risk.go` — recorder worker, auto-ban, notification, runtime snapshot.
- `relay/requestplugin/audit_risk.go` — plan hook: confirmed-verdict observer + prehash synchronous check.
- `controller/security_audit_risk.go` — risk-control GET, unban POST, prehash list/delete/clear/admit.
- `router/api-router.go` / `router/security-audit-router.go` — routes.
- `setting/operation_setting/audit_risk_setting.go` — options.
- `common/constants.go` — `UserStatusBanned`.
- `service/security_verification.go` — proof scopes `audit.unban`, `audit.prehash.*`.

## Validation
- `GOMAXPROCS=2 go vet ./model/ ./service/ ./relay/requestplugin/ ./controller/ ./setting/operation_setting/`.
- Targeted tests: `go test -count=1 -p 1 -run 'TestAuditRisk|TestPrehash|TestSelection...' ./model/ ./service/ ./relay/requestplugin/`.
- No full test suite locally; CI owns the matrix.
