# R97 implementation plan — 2026-12-17 continuation

## Scope boundary

Implement the confirmed five-tier admin role and permission preset contract in this task worktree only. Preserve all existing files and intended changes already present in this worktree. Port the prior p2M backend and p2N frontend work by reviewing each change against current `origin/main` (8c72298c) and the read-only V2 design at the main checkout; do not overwrite newer upstream fixes with stale whole-file copies.

Out of scope: editing the main checkout, pushing/committing, changing historical audit `actor_role` values or signed outbox events, weakening the Root-only credential/proxy boundaries, changing billing, or broad unrelated cleanup.

## Ordered execution

1. Inspect the current worktree, prior p2M/p2N reports, R97 PRD and V2 design; identify which prior changes apply cleanly and where later main changes require a port/adaptation.
2. Implement the backend role model, normalization, authorization catalog/assignments, protected route permissions, target-level enforcement, root+session+bound step-up role mutation, secret-free audit event, and idempotent legacy role migration. Keep existing Root-only credential/proxy checks and historical signed actor-role evidence immutable.
3. Implement the frontend role catalog page, permission-driven route/sidebar/action visibility, Root-only tier selector with bound proof, legacy role display compatibility, and seven locale entries using only the approved locale toolchain.
4. Add/retain focused regressions for authorization denial/escalation, legacy role 10 migration and compatibility, root proof/session/replay/context checks, presets/catalog/API response, and frontend permission/selection behavior. Preserve the R97 Playwright E2E for all five tiers and root.
5. Run targeted Go and web verification only through `E:\MyNewProjects\Temp\local-ci-tools\verify.ps1`; run browser E2E only if the configured real embedded-server/browser environment is available. Do not push or run CI.
6. Review full task diff against R97 PRD, V2 design, team3-lead-guidance, and `pi-rules.md`; ensure no edits outside the task worktree and no changes to `web/scripts/add-missing-keys.mjs`.
7. Write the requested external handoff with exact changed paths, relevant line ranges, tests/commands/results, unresolved database/E2E gates, and only set `STATUS: DONE` if every required scope/verification gate is complete; otherwise report the concrete blocker and do not claim completion.

## Validation targets

- Go: `pwsh -File E:\MyNewProjects\Temp\local-ci-tools\verify.ps1 go <worktree> ./service/authz ./middleware ./router ./controller ./model` (narrow exact tests via `-GoRun` if full touched-package tests exceed the gate).
- Frontend: `pwsh -File E:\MyNewProjects\Temp\local-ci-tools\verify.ps1 web <worktree> <target test files>` (typecheck is included).
- E2E: `e2e/web/tests/admin-roles.spec.ts` against real embedded Go + SQLite, using existing helpers; no DB seeding and no fixed sleeps.
- Database compatibility: role data migration is DB behavior and requires hosted real SQLite/MySQL/PostgreSQL coverage, including a released-version upgrade and idempotent second startup. A local SQLite-only result is not a substitute; report unavailable hosted gates explicitly.

## Review gates

- Server is authoritative; front-end hiding is never authorization.
- Every role comparison handles normalized legacy `10 => 90`; administrator means role >= L4(30), while Root checks remain exact `100`.
- Role mutation is Root browser session only, rejects PAT/self/root target/invalid levels, consumes a single-use proof bound to target ID and normalized new role, revokes target sessions/credentials as designed, and records no proof/token/secret in audit.
- Database migration must be idempotent and compatible with SQLite, MySQL, PostgreSQL. Historical `audit_logs.actor_role`, `audit_event_outbox.actor_role`, and `management_operation_batches.actor_role` are signed evidence and MUST NOT be rewritten.
- Root-only credentials and proxy boundaries must remain in force even when surrounding routes gain fine-grained authorization.
- Locale files remain synchronized across en, zh, zh-TW, fr, ja, vi, ru without modifying the repository script.
