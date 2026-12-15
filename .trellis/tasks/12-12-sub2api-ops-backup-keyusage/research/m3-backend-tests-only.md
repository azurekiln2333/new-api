# M3 backend tests-only slice — frozen source handoff

Status: RELEASED tests-only source; hosted behavior-red/compile result is owned by root. No local build/test/format/DB/browser run, wrapper or push was used.

- Owner: wAC:p5; coordinator: wAC:pJ
- Worktree: `E:/MyNewProjects/Temp/new-api-sub2api-ops-backup-keyusage-20261212`
- Baseline: `9c7ed1f639505ab111a633c30d4dc3ef55793a1b`
- Exact commit manifest (one file only): `router/public_key_usage_test.go`
- File SHA256: `A1E7B2C8B1A86C04494D101552F73FC93FB3632EA6B88740DC0E274406840229`
- Git blob: `a1eaaecee7a868cef597f3313069cab79bb8c863`
- Selector: `^TestPublicKeyUsageLookup`
- Dialect driver: existing `newCPAFixture` reads `TEST_CPA_DIALECT=sqlite|mysql|postgres` and required `TEST_MYSQL_DSN` / `TEST_POSTGRES_DSN`; configured connection failure is fatal. Existing fixture creates isolated databases and uses actual `SetApiRouter`.

## Why this is behavior-red, not an intentional compile-red

All production names referenced by this file already exist at baseline: Token/User/Log/Option, durable UsageEvent types and Prepare/Migrate/coverage APIs, common JSON and Redis globals, authz permissions. Fixture helpers `newCPAFixture`, `createAdminSurfacePAT` already exist in baseline router tests. New verifier types/default variables and all imports of the new service implementation were removed. No production shim/stub is in the manifest.

Baseline `router/api-router.go:SetApiRouter` has no `POST /api/key-usage/lookup`. The uniform unauthorized, successful scoped DTO, coordinator-failure and slow-body assertions therefore encounter 404 instead of their specified 401/200/503 responses. The strict option-validation case additionally fails because baseline accepts an arbitrary option string. These are source-derived expected failures; they are not a claimed executed red result. Root runs the hosted test-only baseline and retains the named failures before committing production.

## Observable coverage (10 tests)

- Uniform invalid/malformed/missing/expired/disabled/foreign-IP credentials and current owner revocation, no cookie, no-store and no key leakage.
- Exact durable token attribution, independent 24h/7d consume/refund facts, numeric-only 20-row diagnostic projection, unchanged facts after physical log deletion.
- IP and normalized-key quotas across distinct IPs, HMAC subjects and configured Redis failure without local fallback.
- Root option writes versus admin PAT rejection, committed SQL opt-out versus stale process options, and server-enforced missing Turnstile proof.
- Unknown attribution/required measures fail closed rather than invent a zero.
- Signed-cache live counters preserved, current SQL token revocation wins.
- Supplied bearer does not enter dashboard credential SQL/audit.
- Missing signed Redis hash fields (`RemainQuota`, `UsedQuota`, `Id`, `CacheMAC`) reject without refill.
- Real TCP held-open body must be interrupted at the registered route, with 8-second client safety bound; no sleeps or timing comparisons.
- URL credentials rejected and already-cancelled requests read no body.

## Independent implementation manifest (NOT part of the tests commit)

Existing WIP preserved: `model/public_key_usage.go`, `controller/public_key_usage.go`, `middleware/public_key_usage.go`, `service/public_key_usage.go`, `common/redis.go`, `middleware/audit.go`, `model/option.go`, `router/api-router.go`, `setting/operation_setting/token_setting.go`, `router/access_token_scope_test.go` (new-route exemption only). Task artifacts are not the tests-only manifest.

Open validation: full-package/router order, race, exact three real dialects, real Redis across independent clients, trusted-domain/action/TLS external challenge transport, and frontend/browser acceptance. Do not label miniredis as real Redis. Immediately proceeding with production and the next M2/M3 slices; no authorization wait.
