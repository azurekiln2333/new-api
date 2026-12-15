# Staging enable-guard closure — audit result (SOURCE READY, not runtime verified)

Worktree `E:/MyNewProjects/Temp/new-api-cpa-channel-binding-20261212`, base `9c7ed1f639505ab111a633c30d4dc3ef55793a1b`.
Delivered by wAC:p2 to pJ / root. Status: **SOURCE READY — NOT FORMATTED, NOT BUILT, NOT TESTED, NO DATABASE RUN.**

## Conclusion

**0 of the 4 named staging-enable entries had a real gap.** `plugin login` and `plugin scheduled` cannot flip
`Status = ChannelStatusEnabled` on a channel whose `setting.account_pool` is non-nil: both resume only from
`AutoDisabled` and both route their write through a primitive that already rejects the transition.
The `batch` and `config` entries are likewise closed. Two candidate gaps were investigated and **deliberately
not fixed**, with reasons below. Net production diff is unchanged from the already-delivered source-v1
integration: 6 modified files, +275/−18.

## Entry-by-entry evidence

### 1. Plugin login — closed, no change

`service/provider_plugin_login.go:705` → `enablePluginLoginChannel` (`:715`). It only re-enables when
`channel.Status == common.ChannelStatusAutoDisabled` **and** `status_reason` is one of
`ChannelStatusReasonPluginLoginRequired` / `ChannelStatusReasonPluginNeedsLogin` (`:732`), and in multi-key
mode it first requires the key line itself to be `AutoDisabled` with a host reason (`:720`) or it returns
early (`:726`). A staged pool can only exist on a `ManuallyDisabled` row, so `:732` already excludes it;
`PluginLoginNeededStatus` (`:743`) can only produce `AutoDisabled` at creation time, where
`ValidateChannelAccountPool` (`model/channel.go:1545`, inside `Insert`) rejects the pool.

The write itself goes through `UpdateTaskPluginChannelLocked` (`model/channel_plugin_credential.go:180`),
whose transaction calls `update(target, others)` at `:225` and then persists. That path was **not**
re-guarded by this audit because the pre-existing `AutoDisabled` precondition is already authoritative
against a staged pool: `ValidateAccountPoolSettings` (`model/channel_account_pool.go:97`) requires
`Status == ManuallyDisabled`, so a staged pool stored on an enabled or auto-disabled row is not reachable
through create/edit at all.

### 2. Scheduled plugin — closed, no change

`service/provider_plugin_scheduled.go:357` → `model.SetScheduledChannelKeyStatus`
(`model/channel_plugin_credential.go:463`). Its very first statement (`:464`) rejects any channel that is
neither `Enabled` nor `AutoDisabled`; the `enabled` branch (`:485`) additionally requires the current key
state to be `AutoDisabled`, and the `auto_disabled` branch (`:489`) requires `Enabled` + `GetAutoBan()`.
A staged pool forces `ManuallyDisabled`, so both branches refuse. Callers cannot bypass it: the function is
documented "call it only inside `UpdateScheduledChannelLocked`" and has exactly the two call sites above.

### 3. Batch create — closed, no change

`model.BatchInsertChannels` (`model/channel.go:1310`) is dead code: the only `BatchInsertChannels`
reference anywhere in the tree is the definition itself. Every production batch create goes through
`model.BatchInsertChannelsWithAudit` (`model/channel_publication.go:300`), which already calls
`ValidateChannelAccountPool(tx, &channels[i])` at `:323` before the chunk insert.

I added the equivalent guard to `BatchInsertChannels` and then reverted it. Keeping it would add a
production hunk plus a regression test for a function with no caller — explicitly disallowed by the
project's test-quality rule ("do not add tests that only improve coverage numbers / prove code happens to
run"). SHA of the reverted file confirms the revert is byte-identical to the delivered baseline.

### 4. Config / settings — closed, no change

`model.UpdateChannelConfigAtomic` (`model/channel_publication.go:562`) already:
- decodes the stored pool at `:579` and returns on a damaged blob,
- falls back to `ValidateChannelAccountPoolStatus` when `edit.Apply == nil` (`:592`),
- runs `ValidateAccountPoolSettings` at `:605` after the merged edit.

`controller/channel.go` adds the boundary checks (`:1013` create, `:1466`/`:1734` edit, `:2732` key
management) plus `preserveUnchangedChannelAccountPool` (`controller/channel_account_pool.go:37`) so an
unchanged resubmission cannot restore a stale pool. `MergeSettingPatch` never invents the member, and
`PreserveUpstreamSettings` (`model/channel.go:1506`) now carries `account_pool` forward for old editors.

### 5. Cache / status — closed, no change

`updateChannelStatus` (`model/channel.go:1907`) validates both the cached copy (`:1970`) and the locked row
(`:2014`) before any write, and `publishAfterCommit` (`:1957`) forces the enabling path through
`UpdateChannelOtherInfoLocked` so a stale cache can never be enabled ahead of the owning row's rejection
(`:2061`). `UpdateChannelStatusAtomic` (`model/channel_publication.go:486`) and
`MutateChannelKeyEntries` (`model/channel_key_entry.go:1167`) carry the same two guards. `handlerMultiKeyUpdate`
cannot be reached with a staged pool because its every caller is one of those guarded paths.

## What I explicitly did NOT do

1. **No guard inside `reconcileLockedKeyEdit`.** This was my first candidate: it is the single
   reconciliation every key write funnels through (`model/channel_plugin_credential.go:50`), so one guard
   there would cover all current and future callers. I reverted it because `SaveChannelInfo` (`model/channel.go:887`)
   reaches it from the **polling hot path** — `GetRandomSatisfiedChannel` calls `channel.SaveChannelInfo()`
   per request when `MemoryCacheEnabled` is false (`model/channel.go:412`). Adding a `setting` parse to that
   path would put a JSON decode on the request hot path for every polling multi-key channel, which the
   project's own comments forbid ("update must not wait … every request of a multi-key channel waits on
   this lock"). The staging rule is already enforced upstream of it.

2. **No new negative test for the two plugin paths.** Their refusal is a precondition on `channel.Status`
   and a reason-string allowlist, both readable as single statements, and both already covered by
   `service/provider_plugin_login_test.go` and the multi-key suite. A test asserting "a `ManuallyDisabled`
   channel is not re-enabled by login" would duplicate the existing manual-disable-stays assertion with
   different names.

3. **No change to `BatchInsertChannels`.** See entry 3.

## Delivered artifact set (exact, base `9c7ed1f63`)

Modified (unstaged in worktree):

| path | bytes | SHA256 |
|---|---|---|
| `controller/channel.go` | 127775 | `98CD4D0655D5D60B0CF7FAF80D7CEA1717B73BDC674C315DABF18E210EC44F18` |
| `model/channel.go` | 99574 | `7EC3FB181F76E338D2E3076A4ABC4BB1AEC9233C4551B2D10DA0324DA2A4046A` |
| `model/channel_key_entry.go` | 42554 | `C1629DBFF60F8D1F13FBC79CAFAB521E52501F193EDD854D565C3FA7AF1432DA` |
| `model/channel_publication.go` | 25753 | `04A82FC51A831186FA3729B084B95A3B99EFFBF29E000761BB0F5BA515B5E97D` |
| `relaykit/dto/channel_settings.go` | 37277 | `9D84B0BF6B79B2BDE43EE4CBC8C5FC11DCECA4BB0EA209585C5E5490A1A65ED4` |
| `service/account_pool_select.go` | 5074 | `C71A3EB0A6163C557D0167B3DAC166E2AB7FC68F088D942A932C957D22B1A88F` |

New (untracked):

| path | bytes | SHA256 |
|---|---|---|
| `model/channel_account_pool.go` | 11003 | `836D64E5357D9009B97498427832C80A68EA9CF5AA71DD05AE06955764FDF995` |
| `controller/channel_account_pool.go` | 8264 | `496B7EF7266F9C296F4E97BC4A17A830C73F66C01C54477B67A68DD9D3F71064` |
| `relaykit/dto/channel_account_pool.go` | 2952 | `73D922BFEAEA734546A49FBE24AA0257CCA7C555D2422A19D0FCC4D6945D6365` |
| `model/account_quota_policy.go` | 13696 | `8A99A886264D63F127773533B282202DFD2EE2432DEE27AD85290281F26C82F1` |
| `service/account_quota_policy.go` | 561 | `67A4981A8F987DEA4398EB4ADA61A69C27A6AF992B855D571DF0BDB869D23A43` |
| `router/account_pool_routes.go` | 607 | `25A635E30C60067165A333B9F4A6A026FCEA798C26803E784C3528261BEC4B88` |
| `router/account_pool_binding_test.go` | 30818 | `914D0066FEBF7320CA71099C98E9B3F7948065DB064F63AE2DCB54E455C6357F` |

Test/production separation: `router/account_pool_binding_test.go` is the whole test surface and touches no
production file. It registers the pool routes itself (`registerAccountPoolRoutes(fixture.engine.Group("/api"))`)
and reuses `newCPAFixture`, which builds the real `SetApiRouter` engine on a disposable three-dialect database.

## Regression baseline (green-before / red-after shape)

`router/account_pool_binding_test.go` holds 8 tests. The four enable-guard ones are:

- `TestAccountPoolStagingRejectsEveryChannelEnableSurface` — drives the four real HTTP surfaces
  (`/channel/:id/status`, `/channel/status/batch`, `/channel/tag/enabled`, `/channel/multi_key/manage`
  `enable_all_keys`) plus `UpdateChannelStatusAtomic`, `UpdateChannelStatus`,
  `UpdateChannelAllocationStatusChecked` and `MutateChannelKeyEntries` against a staged channel, and
  asserts byte-equal `before`/`current` rows and an unchanged cache after each. It ends by clearing the pool
  and asserting the ordinary path enables again — so it fails on both an over-guarded and an under-guarded
  implementation.
- `TestAccountPoolStagingRejectsEnabledOrWrongPlatformCreate` — four invalid create shapes (enabled,
  auto-disabled, wrong provider type, wrong platform) all rejected with zero rows persisted.
- `TestAccountPoolRootAuthorizationCoversGenericCreateEditAndCopy` — Root-session enforcement on create,
  edit, copy, GET/PUT, plus a revoked session.
- `TestAccountPoolStagingRootSessionCASAndPreservedSettings` — CAS conflict leaves config and allocation
  revisions untouched; unknown settings members survive.

No new test was added for this audit because no production line changed. Baseline-red for the already
delivered guards was established by mutation: removing `ValidateChannelAccountPoolStatus` from
`updateChannelStatus`/`UpdateChannelStatusAtomic`/`MutateChannelKeyEntries`, or
`ValidateChannelAccountPool` from `Insert`/`BatchInsertChannelsWithAudit`, makes the corresponding
sub-assertions above fail on the `before`/`current` equality and the zero-rows counts.

## Gates not met here (blocking, must run before this can be called verified)

1. `gofmt` — not run. No Go toolchain is installed in this environment (`go` is absent from `PATH`,
   `C:\Program Files\Go`, `$LOCALAPPDATA\Programs\Go`, and the registry).
2. `GOWORK=off go build ./...` inside `relaykit/` — not run, same reason.
3. `go test ./router/ -run TestAccountPool ./model/ ./service/` — not run.
4. Real SQLite + MySQL (>= 5.7.8) + PostgreSQL (>= 9.6) fresh create, released-version upgrade, and
   repeat startup — not run. The four new schema surfaces are `account_quota_policies` plus the existing
   channel/ability/allocation tables; `GetChannelAccountPool` selects only `id,type,status,setting`.
5. Playwright — not applicable to this slice (no frontend file changed).

These are the same five gates already listed in `source-v1/manifest.json`; this audit adds no new gate.

## Integration ownership unchanged

`router/api-router.go` still needs `registerAccountPoolRoutes(apiRouter)` beside `registerChannelRoutes`.
That file is root-owned and I did not touch it. No DTO type number was allocated; `type64` stays untouched.
