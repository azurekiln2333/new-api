# M3 public key usage — frozen source manifest (owner wAC:p5)

Status: SOURCE FROZEN / SOURCE READY — not pushed, not locally verified, no runtime pass claimed.
Worktree (sole writable): `E:/MyNewProjects/Temp/new-api-sub2api-ops-backup-keyusage-20261212`
Branch: `feat/sub2api-ops-backup-keyusage-20261212`
Baseline HEAD: `2c9c26a6105d995989d5175bee419c08eee8ff4f` (= PR140 tests-only commit)
Parent task: `.trellis/tasks/12-12-sub2api-ops-backup-keyusage` (M3 section of `prd.md` / `design.md` / `implement.md`).

## 1. Already-delivered tests slice (do not re-author)

PR #140 carries exactly one file:

| Path | SHA256 | Git blob |
| --- | --- | --- |
| `router/public_key_usage_test.go` | `A1E7B2C8B1A86C04494D101552F73FC93FB3632EA6B88740DC0E274406840229` | `a1eaaecee7a868cef597f3313069cab79bb8c863` |

Real executed red (not source-derived): run `49019218296`, job `backend` /
`Backend vet, build, and test`, aggregate DB gate `150777536610`, checkout
`07909f99fc1a7f25e08d4609b33e1ad175dbc6c1`. pR already holds these 10 red
identities and the parent-preserved log
`E:/MyNewProjects/Temp/new-api-reset-20261212/pr140-tests-backend-red.log`.
Same run also failed the `Check changed Go formatting` step on that one test
file; source-bound gofmt patch is
`E:/MyNewProjects/Temp/new-api-reset-20261212/pr140-source-bound-gofmt.patch`
(test SHA256 after formatting `70D19A40B610B877DD7CE5A1D419CC351D701CA4BF3863C1CA994EFECB27F3F5`,
34 insertions / 21 deletions, assertions unchanged).

## 2. Production files — four new files (M3)

| Path | SHA256 | Bytes | Git blob (`git hash-object`) |
| --- | --- | --- | --- |
| `model/public_key_usage.go` | `0A0B2E98677A384A9967EFAD8360DC3B639A4515E385CD1A253AF0D3F6C73E39` | 10401 | `bb5e246bb3c970150203500512846b66858d994c` |
| `controller/public_key_usage.go` | `50ED61244BCD65B09EBA1B606AB202F8E462466CBE8592083A3CA30BBF07F4C0` | 4394 | `25073f3e140a8f5fdcbfdd6b851b196ce371616a` |
| `middleware/public_key_usage.go` | `DC163B1AC80BE3D83B4D2FCEA8DBBB9863F068A69089DA2AE2FDE0932B3EC15C` | 3895 | `33c1ff94fc484ce50492a392da094dca0fcc00b2` |
| `service/public_key_usage.go` | `E9EB2F8F77F822E86BD18925CBCA74C201334E93E4CE6E6105204103010E3B19` | 3654 | `f297c690ce015d79336d28b30bb8d572f3243716` |

Responsibilities (one owner each, no duplicate implementation anywhere):

- `model/public_key_usage.go` — committed-SQL opt-in gate (`PublicKeyUsageEnabled`),
  constant-time credential match after SQL, current owner/token/IP authorization,
  integrity-verified Redis quota snapshot with `quota_source`, strict numeric DTO,
  durable `UsageEvent` 24h/7d windows with real coverage, 20-row numeric-only
  recent projection from the log DB, and a final re-read fence before disclosure.
- `controller/public_key_usage.go` — `POST /api/key-usage/lookup` handler:
  `Cache-Control: no-store`, uniform `401 KEY_USAGE_UNAVAILABLE` /
  `Invalid parameters`, 2048-byte bounded body, exact JSON field allowlist,
  `sk-` prefix strip, `key:` HMAC rate subject (5/min), optional Turnstile,
  503 on coordinator failure, opt-in recheck after the cross-store read.
- `middleware/public_key_usage.go` — bounded fixed-window fallback (4096 subjects,
  never evicts an active bucket), `PublicKeyUsageRequestBounds` (5 s real
  connection read deadline via `http.NewResponseController`, no body read after
  cancel), `PublicKeyUsageIPLimit` (20/min, before parsing).
- `service/public_key_usage.go` — injectable external Turnstile verifier: POST
  form to Cloudflare, 5 s timeout, 4096-byte bounded response, no redirects,
  action `key_usage`, hostname must match `system_setting.CORSAllowedOrigins()`,
  relay insecure-TLS flag never applies.

## 3. Production files — modified existing files (6)

Apply **hunks**, never whole files: `router/api-router.go` and `model/option.go`
have moved on main since this baseline.

| Path | SHA256 | Bytes | Change |
| --- | --- | --- | --- |
| `common/redis.go` | `72C546CAE043E8522975FBBF5C6691E21619BD8C44360228803E4D1EE38D634C` | 8876 | add `RedisHGetObjWithContext(ctx,…) + requiredFields`; `RedisHGetObj` delegates; missing hash now wraps `redis.Nil` |
| `middleware/audit.go` | `2AA3E64F11FB9F3AC7ED8A5D42986C2E6DBEA5D7D0C78B1167A6B8BB5262C3B1` | 14256 | `AccessTokenAudit` early-returns for `POST /api/key-usage/lookup` so a supplied bearer never probes PAT SQL |
| `model/option.go` | `4BDE5415B6B0264EE9EC9F6F34F13826DF43D70745B2B132326066838826E358` | 46181 | `validateOptionValueWithUpdates` calls `operation_setting.ValidateTokenOption` |
| `router/api-router.go` | `D5E385923D11F788306CC955D0406C60539D387D984C8514A7C1035D0CE614D0` | 33969 | 2 registration hunks (below) |
| `setting/operation_setting/token_setting.go` | `68E3C91C9DB7A852A831F20287AE53542856A324EC23293293E1A2B605AC2866` | 1138 | `PublicKeyUsageEnabledOptionKey`, `ValidateTokenOption` (exact `true`/`false`), `TokenSetting.PublicUsageEnabled` |
| `router/access_token_scope_test.go` | `A503C22E5B3E0C2A61FCB48C809E4AC5ED48373DF5D89993666EB50C9529D1CE` | 71069 | one line: `POST /api/key-usage/lookup` added to `accessTokenExemptRoutes` (route has its own IP/key guards, not PAT auth) |

`git diff --stat` for the 6 modified files: **7 files changed, 43 insertions(+), 4 deletions(-)**
(task artifact `task.json` counts as the 7th).

### 3a. Exact route-registration hunks (`router/api-router.go`, base `13744ca7f`)

```diff
@@ -19,4 +19,5 @@ func SetApiRouter(router *gin.Engine) {
 	apiRouter := router.Group("/api")
 	apiRouter.Use(middleware.RouteTag("api"))
+	apiRouter.Use(middleware.PublicKeyUsageRequestBounds())
 	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
 	apiRouter.Use(middleware.AccessTokenAudit())
@@ -28,4 +29,5 @@ func SetApiRouter(router *gin.Engine) {
 		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
 		apiRouter.GET("/status", controller.GetStatus)
+		apiRouter.POST("/key-usage/lookup", middleware.DisableCache(), middleware.PublicKeyUsageIPLimit(), controller.LookupPublicKeyUsage)
 		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
 		apiRouter.GET("/official-status", controller.GetOfficialServiceStatus)
```

Ordering is a hard requirement: `PublicKeyUsageRequestBounds()` must be installed
before `AccessTokenAudit`, and the route must be registered inside the group that
does not sit behind `UserAuth`.

### 3b. Exact option-validation hunk (`model/option.go`, base `8e00fb972`)

```diff
@@ -346,4 +346,7 @@ func validateOptionValueWithUpdates(key string, value string, updates map[string
 		return errLegacyRetireAtReadOnly
 	}
+	if err := operation_setting.ValidateTokenOption(key, value); err != nil {
+		return err
+	}
 	if err := operation_setting.ValidateLogStorageOption(key, value); err != nil {
 		return err
```

## 4. Option / settings surface

- Option key: `token_setting.public_usage_enabled`, default **absent ⇒ disabled**
  (`PublicKeyUsageEnabled` returns `(false, nil)` on `ErrRecordNotFound`).
- Only the exact strings `"true"` / `"false"` are accepted by any writer
  (`model.UpdateOption`, batch update, `/api/option` — all funnel through
  `validateOptionValueWithUpdates`).
- The gate reads committed SQL on every lookup and is re-checked after the slow
  cross-store read, so a peer's committed disable cannot be defeated by a stale
  node OptionMap.
- `setting/operation_setting/token_setting.go` field `PublicUsageEnabled bool`
  is registered with `config.GlobalConfig` under `token_setting`, so admin export
  matches the option key.

## 5. Frontend / UI state (Queue 2, in progress by p5)

No frontend file is part of this freeze. Current tracked state of the public
lookup page and the admin toggle is unchanged from `2c9c26a61`:

- No `web/src/features/key-usage/` directory, no `/key-usage` route, no
  `web/src/i18n/locales/*` keys for the page, no admin toggle in
  `web/src/features/system-settings/`.
- Server-side behaviour above is therefore reachable only through the raw POST
  route. Do not claim M3 UI acceptance.

## 6. Open items (each is a closed gate, not success)

Backend/CI owned by root or pR:

1. Workflow coverage gap: the CPA three-engine step selects `^TestCPA` only
   (`.github/workflows/ci.yml:655`). Extend the selector to
   `^(TestCPA|TestPublicKeyUsageLookup)` and extend its required-pass manifest
   with the 10 parent + 3 known-attribution child + 4 incomplete-cache child
   identities. Root owns workflows.
2. Real Redis: miniredis is selected inside the rate-limit/cache tests. A real
   Redis service (independent clients, coordinator failure, no local fallback)
   remains unverified.
3. External challenge transport (trusted domain / action / TLS) is only covered
   through the injectable verifier; no live Cloudflare call was made.
4. Full `./router` package ordering, `-race`, and exact MySQL/PostgreSQL
   dialects for this selector remain unrun.
5. No local build/test/format/DB/browser/wrapper run was performed in this
   worktree by p5. SOURCE READY ≠ runtime pass.

Frontend owned by p5 (queue 2): public lookup page + Playwright spec at
1440/375, admin toggle in System Settings, 7 locale files through
`web/scripts/add-missing-keys.mjs` + `bun run i18n:sync`, Vitest beside the page.

## 7. M2 files present in this tree — separate tranche, NOT in PR #140

`model/backup_archive.go` `A1B858DE97B480069BC4CCF2DF11D257BB96D64E8788FB7A436EC9B7AD813ECC`,
`model/system_operation_lock.go` `DC76E7D103FA84E80422E6E2323F3996BCC7161B867441D4111FE8511FF3DBD3`,
`service/backup_archive.go` `0D104DE47537BE6477A5995B1077BA6B059C486B89BF40DE92F381D074510D59`,
`service/backup_store.go` `84669DA0A9590B517A8D8484563C9CFB8B63D0B3BD47B05CA585954ED785DCF0`.
`service/backup_restore_gate.go` does not exist yet; no HTTP route, no UI,
no migration wiring. Keep out of the M3 delivery.

## 8. Ownership and coordination

- Owner p5, coordinator wAC:pJ, PR/CI/release owner wAC:pR.
- Freeze is file-level: pR/pJ can consume these hashes directly. Do not re-derive
  or re-implement; report this path instead.
- Existing WIP in every other worktree is untouched; no Git write, no wrapper,
  no local test, no release action was performed to produce this manifest.
