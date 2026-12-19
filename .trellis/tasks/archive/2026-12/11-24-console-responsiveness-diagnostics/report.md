# Console responsiveness and diagnostics — integration report

## PR20 first hosted correction gate — 2026-12-02

PR20 head `9b34bab3760409eba171475771ca3113d922d261` / tested merge
`c1b97d79064246e531f48cb5d4c2379331d2e6c1` started CI `46695003560`.
This run is not accepted: hosted formatting found two Go alignment lines and
four frontend class-order lines; its full backend and integration logs exposed
an added root `error` in nested-only/no-detail Responses failure envelopes.
The sanitizer now marks root details only when present, retaining the malicious
root-message/empty-error protection. Existing accounting equality assertions are
unchanged, and the exact two-file correction passed independent source review.

Frontend build/typecheck/lint passed. Full frontend tests reported 4,092 passed
and eight failed out of 4,100, all in the changed model-card suite (keyboard-focus
tooltip cases and idle history display). The popup was actually open but lacked
tooltip role/description semantics; the frozen two-file correction supplies a
stable popup ID and an open-state description relationship without duplicating
library event/state handling. Idle assertions now inspect the current unknown
aggregate together with real historical samples in that popup. Independent
source rereview accepted these corrections; hosted execution remains pending.
Root applies only the source-bound hosted formatter diff; no local
formatter or other executable validation is run. A new exact-source complete
hosted pass is required before merge/publication or the destination refresh.
The completed integration run also exposed an independent SQLite request-error
monitor grouping deadline in its 50,000-row race fixture. Exact evidence and
limits are recorded in `research/pr20-integration-hosted-failures-20261202.md`;
it remains under bounded investigation and must not be dismissed as a pass.

## Final source correction acceptance — 2026-12-02

Four bounded corrections have passed independent source review and are captured
as `f9c3b2081`, `c0b47e27b`, `c57c95f63` and `e679a61be`. This supersedes
the in-progress source-review statements in the December 1 reopen below:

- Legacy duplicate append requires authoritative allocation identity while
  preserving unique legacy append and migrated ledger-independent duplicates.
- Image/audio SSE and persisted public stream diagnostics project safe copies;
  original evidence, classification, successful payloads and usage remain intact.
  The explicit `response.failed`/empty-envelope bypass has a regression in both
  media handlers and passed bounded source rereview.
- Marketplace cards follow the supplied compact reference, adapt to actual card
  width and use the configured theme radius, including zero. Existing pricing
  semantics and timestamped performance samples are preserved.
- Fee-error normalization preserves cause, metadata and no-record policy;
  persisted public Type/Code are projected. Existing real-dialect accounting
  coverage now includes the actual malicious-type envelope and self-log result.

The hosted workflow adds the duplicate regression to all three primary database
runs, all three media/projection selectors to the focused OpenAI race run, and
the fee-normalizer selector to the service race run. Its wiring was independently
source-reviewed. No local tests, builds, formatters, linters, typechecks, database
probes or generators ran. Exact-head hosted validation and publication of these
corrections are still pending; the destination remains at acknowledged `cfa467f`.
Parent status remains in progress. No production data action or worktree deletion
is authorized by source acceptance.

## Reopened bounded corrections — 2026-12-01

The published `cfa467f` validation and destination receipt below remain actual
evidence, but they do not close this task. Final residual-source review confirmed
two R34 omissions: OpenAI image/audio SSE writers forward provider error prose,
and public consume-log `stream_status` serializes raw internal error messages.
The correction must sanitize outward copies after usage observation while
preserving internal evidence, classifications, successful payloads and accounting.
Existing image-stream and Responses accounting suites require regression updates.

The user also reopened the model marketplace card appearance with an explicit
HTML reference: compact icon/name/prices header, right-hand details/copy actions,
description, group/billing metadata, and aligned latency/throughput/status metrics.
All corner radii must follow the existing configurable site theme. This is a
bounded card correction, not a new marketplace design or pricing contract.

Root dispatched separate frontend/backend implementers and independent review of
the remaining pre-schema duplicate-allocation concern. Parent remains in progress.
The destination stays read-only at the acknowledged published revision until the
corrected GitHub revision is validated, published and fetched. No old worktree is
approved for removal, and no production log cleanup is authorized by this record.

## Published software and verified workspace handoff — 2026-12-01

This checkpoint supersedes the pending merge, release and target-checkout
statements below. PR19 merged at `2026-12-01T13:23:43Z` as
`cfa467fea096bb52a2e44a56c8dfe50513e182ee`, tree
`03abf6f6ac76aa1f8223c2b5c181cabc75e6a980`, identical to tested PR head
`7a14cd2e3f97fc59480b0cfca6f952b3d7ae9936`. Its CI `46647519460` and locale
run `46647519346` passed. Main release run `46655869771` then completed
successfully on the actual merge revision, including all three reusable
validation jobs and their 93 hosted steps.

The final main validation passed root/relaykit/tokenkit vet, independent builds
with `GOWORK=off`, full backend tests, frontend build/typecheck/format/lints and
4,099 tests in 292 files. Generated-route and formatter patches were empty.
Exact-source manifests were independently reconciled against downloaded raw
evidence: startup 35 invocations across seven topologies; foundation 49 required
branches in two suites; statistics 184 in 15 suites; forwarded authentication
57 in three suites. Each required run/pass appeared exactly once, with no
required skips or failures. Five raw optional skips outside those manifests are
recorded in `ci-review.json`; this is not a claim that every optional test or
minimum supported engine version ran. Hosted versions were Go 1.26.10, SQLite
3.50.4, MySQL 8.4.13, PostgreSQL 16.16, Redis 7.4.12 and ClickHouse 25.8.33.6.

Release `custom-20261201-cfa467f` (release ID `464872009`) was published at
`2026-12-01T14:13:59Z`; its tag resolves to that exact merge commit. All eleven
assets were uploaded: eight server/operator binaries and three checksum
manifests. The three downloaded manifest byte hashes match GitHub asset
digests; their eight entries match the corresponding binary asset digests.
The version and commit image tags resolve to the same multi-platform index:
`sha256:5dc7459fbe3ea341f5f0423defc3af1d54bb23f8742cdbe268287e1aeb032d0c`.
AMD64/ARM64 runtime manifests and image config revision/source labels match.
Both hosted image operator checks passed. The separate `latest` observation
matched at `2026-12-01T14:20:55Z`; it is a timestamped observation, not a
permanent tag guarantee. Server/operator publication does not include an
Electron/full installer; the workflow limitations below remain applicable.

At `2026-12-01T22:32:49+08:00`, the requested destination
`E:/MyNewProjects/My2KProjects/new-api` was on `main` at the published commit,
with only the GitHub `origin` remote. The initially empty directory received
committed Git objects from the integration repository after a slow network
clone was interrupted; an actual GitHub fetch then confirmed the published
`origin/main` revision before checkout. The destination is an independent
repository, not a linked worktree. Source and destination were both clean.
The complete path/mode/blob manifests match: 3,614 tracked files, including
all 516 tracked Trellis files and 3,098 other tracked files, zero differences.
No ignored/untracked state, databases, secrets, dependencies, build outputs or
local Trellis runtime identity was copied.

Herdr `w6E:p1` independently read its instructions and verified HEAD, tree,
clean status and its sole GitHub remote, then acknowledged receipt at 22:35
China time. It accepted the hosted-only validation rule, production-operation
boundary and root ownership until the terminal bookkeeping refresh. Existing
target Pi panes still point to the superseded `WebProjects` directory; they
must not receive relative source work. After publication of this terminal
record, root will refresh the destination and send the final revision receipt;
this record does not claim its own future publication has already passed.

Evidence retained outside the repository:

- `D:/AppData/Local/Temp/release46655869771-ci-evidence/`: exact workflows,
  hosted commands, full raw logs, artifact digests and `ci-review.json`.
- `D:/AppData/Local/Temp/console-release-evidence-cfa467f-assets-images/`:
  published release/tag metadata, checksum manifests, registry metadata,
  hosted packaging logs and `release-assets-images-final.json`.
- `D:/AppData/Local/Temp/new-api-workspace-migration-20261201/`: complete
  path/mode/blob manifests, `initial-checkout-receipt.json` and the actual
  `herdr-initial-receipt.txt`. Full manifest SHA256 is
  `769A657534997260057957CF0B7A1457FE9623BDBF5899203B9812993ED2CB5D`;
  Trellis manifest SHA256 is
  `604E163DBB4EB997952DD65D5C4A7E0084F942AC9368730585818FC48FB95BF8`.

Eight fresh `gpt-6.1-sol` Pi sessions performed bounded branch/worktree,
historical-task and current-requirement audits. Current R1–R31 and R33–R40
software acceptance is recorded; no new current software gap was established
by that requirement reconciliation. Old branch provenance and dirty residuals
remain separately qualified in `research/worktree-capture-audit-20261201.md`.
Do not describe all historical branches as ancestry-merged or all old
worktrees as disposable. Every old directory remains preserved; the original
root also owns their shared Git administration. Cache deletion was rejected
by automatic approval review and was not retried through another mechanism.

Four historical Trellis records are outside the six current child scopes:
bootstrap guidelines still contain unfinished scaffolds; the gateway-ops batch
retains recorded acceptance limitations; key scoping has delivered software
evidence but stale open metadata; the November 18 finish attempt was superseded
by the later documented November 19 repair/release. Preserve their records
and qualifications instead of claiming every historical task is complete.

Production historical import/resume, activation, writer/buffer/source/TTL
fencing, retained-set verification and cleanup have not been performed. Neither
this release nor the workspace handoff proves production logs are safe to
clear. All executable validation remained hosted; no local tests, builds,
formatters, linters, typechecks, database probes or generators ran in this
closeout. Task records remain in place; archival was not performed.

## Final child software acceptance — 2026-12-01

This checkpoint supersedes every earlier pending software gate below. All six
child software scopes passed final hosted acceptance for head
`b9818bb2c5375d6540a8d2b6b9ad998c503375fd`, tested merge
`c50ef62630e9e85082902fa5b958a9860afb738b`, identical tree
`e3401dcf499f3db5e9ad823a490ce8d41e4a14fe`. CI `46640884810` and
locale run `46640884781` are successful. These are the tested software anchors;
a subsequent bookkeeping-only commit is not represented as already tested.

Backend job `142619412620` passed Go formatting, root/relaykit/tokenkit vet and
independent builds with `GOWORK=off`, full `make test`, and compiled operator
argument help before database initialization. Artifact `15484863019` contains
the three module test logs. Frontend job `142619413034` passed build, route
generation, typecheck, protected formatting, both lints and all 4,099 tests in
292 files (artifact `15486245443`). Frontend formatter `15484089997`, routes
`15484143852` and locale `15485836853` contain empty patches. Seven languages
have zero missing/extra keys; historical untranslated counts remain ja8/ru9/zh7.

Integration job `142619413123` ran from `2026-12-01T11:54:12Z` through
`2026-12-01T12:26:53Z`: all 55 steps succeeded, with zero failures, cancellations
or skips. Independent reviewers reconciled every required name against the
current workflow and raw JSONL, exactly once per evidence file:

| Evidence | Current artifact | Required successful evidence |
| --- | --- | --- |
| Fresh/released startup twice | `15484662418` | 35 phase rows, seven primary/log topologies |
| Durable foundation | `15487151085` | 49 branches |
| Statistics source/readers/backfill/retention | `15487216358` | 184 branches across 15 suites |
| Actual forwarded authentication | `15487091784` | 57 branches |

The released migration baseline is `custom-20261201-7a1013a`, commit
`7a1013a9fff1ca15606cf7eae5f42e70c36b6dce`. Hosted engines are SQLite
3.50.4, MySQL 8.4.13, PostgreSQL 16.16 (Debian 16.16-1.pgdg13+1), ClickHouse
25.8.33.6 and Redis 7.4.12; Go is 1.26.10 linux/amd64. Frontend tools are
Bun 1.4.4+38afee6c8, Rsbuild 2.2.0 and Vitest 5.0.4. These versions are the
executed matrix, not an assertion that every supported historical engine version
was run. The unchanged 50,000-row monitor race passed on all primary engines;
SQLite's 46.97 seconds is whole-subtest duration, not query duration. The
production five-second read deadline, capacity and assertions remain intact.

Exact commands and DSN/environment wiring are retained in the tested
`.github/workflows/ci.yml` at merge `c50ef62630e9e85082902fa5b958a9860afb738b`.
The downloaded full job log, pinned workflow and all 42 command blocks are in
`D:/AppData/Local/Temp/ci46640884810-integration-watcher/`. Principal commands:

```sh
go vet ./...
go build ./...
make test
go test -json -p 1 -count=1 ./model -run '^TestMigrationSchemaStability$/^(sqlite|mysql|postgres)$/^usage_statistics_foundation$'
go test -json -p 1 -count=1 -race ./model -run '^TestUsageEventFoundationDatabaseMatrix$'
go run .github/scripts/released_migration_probe.go "$phase"
```

The first two commands also run independently inside relaykit and tokenkit with
`GOWORK=off`. Statistics executes `go test -json -p 1 -count=1` for the 15
explicit selectors at workflow lines 724–738, including transition/error-monitor
race runs, real emitters, all readers/rates, interrupted/replayed imports,
ClickHouse physical multiplicity, process restart, deletion parity and retained
verification. Forwarded ceremonies execute per SQLite/MySQL/PostgreSQL:

```sh
TEST_SECURITY_DIALECT=$DIALECT go test -race -json -p 1 -count=1 ./controller -run '^(TestConsoleForwardedPasswordSession|TestConsoleForwardedPasskeyLogin|TestOAuthMultiDomainLogin|TestOAuthMultiDomainFlowFailures)$'
```

The user received the actual software-readiness statement at approximately
`2026-12-01T12:29Z`: all hosted software gates passed and six child software
scopes are complete. Production import/resume/activation, old-writer/buffer/
source/TTL fencing and cleanup have not been performed. Existing production
logs cannot be declared safe to clear without their own complete retained-set
verification; unresolved historical loss remains partial/unknown.

Parent status stays `in_progress`. Remaining work is final bookkeeping capture
and hosted checks, PR19 merge, main release with both image architectures and
eleven server/operator/checksum assets, then verified pull into
`E:/MyNewProjects/My2KProjects/new-api` and Herdr `w6E:p1` handoff. No local
executable checks, production operations or target-directory changes occurred.
All old worktrees remain preserved.

## Previous closeout checkpoint — 2026-12-01

This section supersedes the historical missing-feature and ownership snapshots
below. PRs 1–18 are merged into GitHub main; PR19 is the active final integration
branch `fix/key-actions-retained-status-20261201`. R27 attachment transport and
transient history, R29 operational error monitoring, R24 durable readers/rates
and retained-log verification, R36 URL/protocol runtime, R39 model identity and
the requested multi-Key controls are present in the integrated source. New
source corrections still require the final hosted gates; the task is not complete.

Head `570aaa5b4b2f976d92599d810ce874d2357d774d` was exercised by run
`46634813732` at tree-equivalent merge
`a15a07eecdc96b7dc4b15dc1330912b7d93f7fb5` (tree
`a2e5ecf5cfe86c52fa267aa32d7bca952aaa35c0`). Root and independent-module
vet/build/full tests and compiled operator help passed. Frontend build,
typecheck, formatting, both lints and all 4,099 tests in 292 files passed.
Frontend formatter and route patches are empty. Locale run `46634814085` has an empty patch and zero
missing/extra keys in all seven languages; preexisting untranslated counts remain
Japanese 8, Russian 9 and Chinese 7.

Integration job `142598402939` completed successfully at
`2026-12-01T11:50:28Z`. The statistics manifest records all 184 required branches
across fifteen suites, foundation records 49, and actual forwarded authentication
records 57, with no skips or failures. The unchanged exact 50,000-row monitor
race passes on SQLite, MySQL and PostgreSQL. SQLite's 33.67 seconds is the whole
subtest duration, not the group-query duration; the production five-second read
deadline remains unchanged. Startup records 35 invocations across seven
topologies from actual release `custom-20261201-7a1013a`. Primary engines are
SQLite 3.50.4, MySQL 8.4.13 and PostgreSQL 16.16; separate ClickHouse is
25.8.33.6, Redis 7.4.12 and Go 1.26.10. All 55 integration steps succeeded.
Required evidence artifacts are
`15483626400` (foundation), `15482392519` (statistics), `15484915086` (authentication)
and `15479698844` (startup).

The run remains failed solely because Go formatting required spaces around one
string concatenation. Root applied that exact one-line hunk from hosted artifact
`15480602926`; no local formatter ran. That correction and the pending task
checkpoints require capture and a final full hosted run. All six children remain
in progress; merge, release and E: migration await the final complete green
source. The independently reviewed one-pass monitor correction now has
functional hosted evidence without relaxed capacity, deadline or assertions.

The cleanup-guidance audit also found that the existing historical import utility
was not packaged. The independently source-reviewed release correction adds
`/usage-statistics` beside the server in images and four platform companion
binaries to existing checksum/publication gates (eleven release assets).
Argument-help checks stop before database initialization; the compiled CLI help
gate passed in `46634813732`. Actual image/multi-OS packaging and publication remain
pending. Production import, activation, source/TTL fencing and cleanup are separate
operator actions and have not been performed.

## Historical validation and capture records

Head `0a4543592204d1e83244a63f3515b5cd23f9ad2c` is checked by
`46603187473` through merge `4589fe194fb633eca373b5a817961492389e4d6a`;
both trees are `207b3de9d2115895cc2d8c104a599a5b57bea5ed`. Backend job
`142489406400` and frontend job `142489406797` passed their full gates.
This validates the buffered-stream test correction, reviewed hosted formatting
and 34 braces-only repairs. Integration job `142489406968` has passed
fresh/released startup twice and the full database-contract step, but its focused
statistics step failed the error-monitor full-capacity SQLite group read under
the race detector with `context deadline exceeded`. Writer joins, retained-count
and eviction assertions passed before that read. The five-second production
deadline remains unchanged; the redundant-grouping correction has independent
source acceptance and requires new exact-source evidence. Every other integration
step passed; this run completed failure at that one statistics step.
Locale run `46603187444` succeeded with an empty patch and zero missing/extra
keys across all seven languages. The superseded `46599990985` run was cancelled
by the new push; its earlier failures are historical evidence only.

The startup artifact identifies released baseline `custom-20261201-7a1013a`,
SHA `7a1013a9fff1ca15606cf7eae5f42e70c36b6dce`, and 35 completed seed/startup
invocations across seven primary/log topologies. Recorded primary engines are
SQLite 3.50.4, MySQL 8.4.13 and PostgreSQL 16.16. Startup preservation alone does
not replace the behavioral and race gates.

A final literal acceptance audit found missing test evidence, now being filled
in existing suites: real ranking/mover clicks and request cancellation, actual
30-second resource polling, interrupted historical source reads with live/late
arrivals, identical ClickHouse tuple multiplicity, two-process recovery, actual
empty retained lists/exports after deletion, and authentication ceremonies through
the real console forwarder. The frontend additions are independently source
accepted, as are the frozen statistics and forwarding additions. All additions
require final captured-source hosted execution.
CI requires the named database branches and
rejects skips. These additions keep all task completion and publication gates open.

Head `80fc13eff818d2e9be3956b142eed20d48b6eb34` was exercised in run
`46593752515` through tree-equivalent merge
`0dcd1fcb37446d78f9495df2b1495d6240276fbb`. Root and independent relaykit/tokenkit
vet/build, frontend build/TypeScript and the enhanced fresh/released startup-twice
step passed. The whole run is not accepted: frontend had one failure among 4093
tests plus five lint findings and formatting; backend retained one obsolete safe
error assertion; SQLite error-monitor grouping hit its deadline. Exact source
repairs, reviews and generated-artifact provenance are in the current implement
addendum. No local executable checks or production database operations ran.

R32's branch/source inventory covers 21 worktrees. Fifteen old clean trees have
ancestry, patch-equivalence or independent composition evidence. Five dirty old
trees remain preserved and are not approved for disposal. The active integration
tree is the twenty-first. See `research/worktree-capture-audit-20261201.md`.

The R32 client/full-installer workflow audit found that `electron-build.yml`
excludes hyphenated tags, cannot normalize `custom-YYYYMMDD-<sha>` as npm semver,
and does not bind the fork update-source build default. `docker-fork.yml` invokes
the server binary workflow only. Therefore the existing fork release pipeline
must not be described as delivering a desktop/full installer. The requested
workflow audit is complete; custom Electron publication was not added to this
bounded release or represented as a passing artifact.

The final target is **E:/MyNewProjects/My2KProjects/new-api**, Herdr **w6E:p1**.
The older WebProjects path below is superseded. Target files/Git remain untouched
until all feature corrections, GitHub validation, merge and release finish.
Then pull the verified main, compare source/Trellis state and perform the explicit
Herdr handoff while retaining the hosted-only build/test rule. Cache deletion was
blocked by automatic approval review and did not execute; no alternate deletion
method was attempted. All old worktrees remain intact.

## Current continuation and urgent mapping defect — 2026-11-26

Urgent mapping save is fixed and pushed in a2c1c30dd347c121ca9096ebab9a83a15e7023cf.
The authoritative config merge now copies nonnil ModelMapping and audits the field
name. TestChannelUpdatePersistsModelMappingAndPublishesCache passed add/edit/omit/
null/clear and exact upstream-case assertions on SQLite3.50.4, MySQL8.4.13 and
PostgreSQL16.16 in run45759710518. Actual checkout728efaf05a088619360e4df2f7320dc502ad284a
and head have identical tree7121c161fdae62fbef7b1894e8a105364dae2aeb. Integration
passed; backend vet/build/tests passed, with two format-only failures. Frontend
had six assertion failures and nine formatting files; typecheck/lint/build passed.
No production deployment or cross-node runtime observation is claimed.

Reviewed formatting/status-disclosure corrections63a2f132c, hosted locale
artifact2c81093cb and popup/dialog test corrections444d31352 are pushed. The locale
patch contains266 additions across seven files, no removals; missing/extras0,
aggregate untranslated ja8/ru9/zh7 remain. CI45779078756 now tests head444d31352;
backend has succeeded, frontend found a new unsupported role-query option in the
API-key test helper. That narrow typing correction is being finished; other checks
remain in progress. Mapping is not yet released to the installed instance.

R37 append/mask, R5 backend/frontend, R33 and the R24 probe/spec correction have
independent source acceptance but remain uncaptured and unvalidated by these runs.
R34 remains incomplete; its actual100-turn/tool-blocked session was replaced with
a fresh gpt-6.1-sol/max session and restored exact ownership. User selected both
global and per-channel case-insensitive controls, with global default disabled.
This is recorded requirements/design, not an implemented matching feature.

This section supersedes older pending/ownership snapshots below. Run45724415621
integration139590507197 completed SUCCESS at2026-11-26T00:18:54Z on checkout
9f053429d097cd17c4b0b7db236f53c2ea32dc88. Its backend also passed; frontend remains
failed with seven assertions, four unhandled getAnimations errors and formatting.
Later source-accepted captures include plugin correction ae1f00de5, pricing cards
ed9f3dfbd, Playground corrections9296c1617, effective subscriptions57a174255 and
official provider status766b38a8b. No earlier run validates these later commits.

R24 foundation exact5 is source-accepted; held released-migration probe/workflow
and foundation specification are under bounded review. Root added an explicit
UsageEvent foundation race selector; execution and fresh/latest-release upgrade
twice remain pending. R5 backend exact6 and frontend exact3 are frozen for separate
independent reviews. R33 saved exact19 remains in final owner readback. R34 host
regressions/readback remain incomplete. R36 persistence exact9 finished source
review, while runtime/UI are still separate unfinished work.

The user reports model mapping cannot be edited even on the main node, with
deepseek-r1 mapped to DeepSeek-R1 as a concrete example. Read-only tracing found
applyChannelConfigEdit in controller/channel.go omits ModelMapping when merging
the submitted candidate into the locked authoritative row; PUT can report success
while persisting/publishing the old mapping. Root reopened only that controller
and existing controller/channel_create_test.go for native mapping_save_fix to
repair and protect add/change/clear/omitted semantics. Adjacent omitted writable
fields require bounded review. This is a source-confirmed cause, not evidence of
successful production remediation. Optional case-insensitive model IDs are a
separate requested feature, not a substitute for repairing save behavior.

R37/R38/R39 record direct Key addition, all-Key discovery and catalog union,
mapping entry, identifiable server-masked previews, an explicit manual-test scope
switch with post-success opt-in model addition, and mapping/case behavior. These
are authorized additions, not completed features. Automatic/ordinary relay model
restrictions remain in effect; explicit diagnostics must retain all other guards.

At the user's request root inspected12 task Pi panes, cancelled stuck compactions,
and reset11 sessions after actual turn-limit/tool-blocker evidence, confirming new
session IDs and gpt-6.1-sol/max. The remaining p3 session was healthy/frozen. Saved
files were preserved, exact owners restored, and no target files were touched.
Native R34 and held-foundation reviewers separately hit429 and were reassigned;
those failures are not source dispositions. No local executable validation ran.

## Current release and R21 status — 2026-11-26 (Asia/Shanghai)

The console integration was merged into `main` at `370bd0847906fabc795d1140cb2d0987f3dd26a7`. Release workflow [`45632007544`](https://github.com/azurekiln2333/new-api/actions/runs/45632007544) completed **all 12 jobs successfully**, including frontend/backend/database validation, both image architectures, multi-platform publication and release downloads. Release [`custom-20261125-370bd08`](https://github.com/azurekiln2333/new-api/releases/tag/custom-20261125-370bd08) was published at **2026-11-25T14:49:39Z** with **7 assets** (four platform binaries and three checksum files). This verifies publication, not production deployment or resolution of the live login incident. Earlier “no merge/release” and failed-CI snapshots below are historical, superseded for this release.

**R21 — login recovery merged through PR #3 into `main` at `37a417457fccc74bef82f4b2afb7729dada4439c`:**

**R21 publication verified:** release workflow `45658944760` completed successfully with all 12 jobs. Release `custom-20261126-37a4174` (ID `458418645`) was published at **2026-11-25T17:28:22Z / 2026-11-26 01:28:22 Asia/Shanghai**, with seven nonzero assets and all four binary checksum-text values matching GitHub asset digest metadata. The release target, lightweight tag, main and workflow head all resolve to `37a417457fccc74bef82f4b2afb7729dada4439c`. Anonymous GHCR manifest reads for `latest`, `sha-37a417457fccc74bef82f4b2afb7729dada4439c` and `custom-20261126-37a4174` verified the same index digest `sha256:dacd77d8fd80cab65fcbfacb960df5a582f29d329d8b9757e1de973cb3ce0022`, including amd64/arm64 and attestation descriptors. Manifest body hashes and checksum text metadata were verified; no binary download/rehash, image pull, execution or production interaction was performed. This supersedes earlier pending-publication snapshots below.

- Concurrent-session limits are opt-in: `USER_SESSION_ACTIVE_LIMIT=0` is the default unlimited policy; a positive cap counts only active, unrevoked, unexpired sessions at the current authoritative user auth version. Admission and the session list use the same usable-session criteria, including the transactional MFA path. No existing sessions are evicted or historical rows deleted. The independent rolling issuance limit remains enforced.
- Refresh session lookup distinguishes a missing row from operational storage errors. Missing, revoked and expired sessions remain unauthorized and clear the refresh cookie; a temporary lookup failure returns the existing generic 500 without clearing it, allowing the original cookie to refresh the same SID after recovery.
- Browser route guards retain the requested destination and show the existing recoverable error/retry UI while restoration is unresolved. They do not render protected content or present an unresolved refresh as confirmed logout. Confirmed anonymous users still reach sign-in.
- Authentication/MFA, signature, cookie/origin, rotation, expiry, revocation and replay checks remain authoritative. Removing a concurrency cap is not evidence that restart persistence is fixed. An unset or inconsistent `SESSION_SECRET` is a source-supported invalidation condition, but the live configuration is **unconfirmed**; no secret/configuration changes or production probes were made.

**R21 branch validation passed:** push run `45653429981` and PR run `45653442907` both completed successfully for exact SHA `ab573348efc59467b874ff0422cd1f949dae9319`. All three jobs passed, including frontend typecheck/format/lint/build and 3547 tests in 288 files, backend formatting/vet/build/module tests, startup migration, full database contracts and all 25 focused integration gates. Recorded engines: SQLite 3.50.4, MySQL 8.4.13, PostgreSQL 16.16 (Debian 16.16-1.pgdg13+1), Redis 7.4.12 and ClickHouse 25.8.33.6. PR #3 merged on 2026-11-25T16:54:10Z. Release run `45658944760` targets exact merge SHA `37a417457fccc74bef82f4b2afb7729dada4439c`; all frontend/backend/integration validation and publication jobs completed successfully; session matrix/race gates 30/31 passed on the merge SHA. No local project tests, builds, formatters or database probes were run. One read-only git diff --check was run on an intermediate controller-test revision and was acknowledged separately; it was not validation of the final source. No production login/restart success or full ASVS compliance is claimed; the SSO/Passkey incident remains separate and unresolved by this source work.

**Five-branch inventory:** `main` contains all commits from `fix/login-session-recovery-20261125`, `fix/console-responsiveness-20261124`, `hotfix/channel-capacity-failover` and `merge/upstream`; each has zero commits ahead of main. PRs #1–#3 are merged. Remaining remote branch names are not unmerged product work.

**New UI corrections in progress:** `fix/channel-card-invitation-layout-20261126` starts from the R21 merge. Current user requirements supersede the old card quota/type presentation: name replaces type, billed used quota remains visible with configured total or known zero, metric text wraps completely, invitation actions use a compact menu, and channel testing/multi-key controls follow R22 in the parent PRD. These follow-up changes require their own exact-SHA hosted checks before merge/release.

**Latest hosted snapshot (2026-11-26):** root pushed `fa8d52fe2b0972f3ddaa8fc535dfe40b0beb6edb`, including accepted refund correction `e3f89b145` and plugin diagnostics `b143ace59`. Run `45724415621` actually checks out merge `9f053429d097cd17c4b0b7db236f53c2ea32dc88`; its tree `60375a32d0d69847f024a1c5b33df6a41a4a4827` matches the head. Backend `139590507054` passed formatting, root/independent-module vet/build and tests. Nonverbose package success is not a named-subtest repeatability claim. Frontend `139590506698` passed typecheck, both lints and build, but failed formatting in five test files and seven assertions (3658/3665 passed, 285/288 files passed), plus four unhandled Base UI ScrollArea `viewport.getAnimations` errors. The plugin test stops at the scoped model-chip assertion with `[]`, before later native-form/Save/callback checks; the historical `onSave=0` cause is still not established. Five Playground failures concern accessible project-name spacing, and one concerns persisted quota-failure state. Integration remains pending at this snapshot. Its successful released-migration step still uses baseline `53a71f88`, not the uncaptured latest-release R24 gate.

**Later source captures:** root applied pH-accepted locale artifact `45724415656`, exactly42 additions on the verified same source/tree, in `966f46b18`. Missing/extras are zero; pre-existing untranslated ja7/ru8/zh6 remain. `732232aca` captures only three of the five exact hosted formatter path corrections. `b70f19e4e` captures the pH-accepted seven R5 error keys in all seven script dictionaries; these49 additions await hosted generation. These later commits are not covered by run `45724415621`. Unfinished feature slices and held R24 migration workflow/probe changes remain uncommitted.

**Earlier PR #4 hosted evidence:** run `45714039810` targets head `b543392cfcd175fe23a05b90a46e99d0dd2d13db`; checkout and `git log` confirm actual synthetic merge `1e1e0c845eac32d386d4af2a59b96fa3c60c03e6`. Backend job `139555425422` succeeded. Frontend job `139555425821` completed failure: typecheck, lint and production build succeeded, but 12 files need the exact formatting diffs printed by the hosted protected-header formatter and one model-limit regression failed (`api-keys-mutate-drawer.test.tsx:237`, offered `alpha` absent at assertion). Tests: 3644 passed, one failed across 288 files. The next push superseded this run and cancelled integration job `139555426012` during the per-turn goal-routing/channel-waiting gate; startup migration, full database contracts and the actual linked-build-default fixture had succeeded. This is not a completed integration pass. Root assigned p6 only the 12 reported formatting hunks and p5 only the existing model-limit test for source-backed diagnosis; neither correction is covered by this run. No local executable validation was run.

**Previous PR #4 run:** head `fae102150490d2bdf874c9dec4b5796cea7efefd`, pushed 2026-11-26, includes `3a895eec5` (sidebar personalization flag and Wallet check-in), `ef8d72ff4` (diagnostic test corrections), `f86cffaa6` (ranking name policy and admin chart cache isolation), and `fae102150` (mobile common-log hierarchy/stats and match-mode appearance). Hosted run `45706527989` checked out synthetic merge `c40253e7da9c257a319e55fed19cda4de244649e` and completed failure. Backend job `139529819977` succeeded; integration job `139529819772` succeeded at `2026-11-25T22:07:19Z`. Frontend job `139529819442` failed with two type errors (unused `screen` import and unsupported role-query `exact`) and one sidebar visibility regression (3632 tests passed, one failed). Root captured the independent three-test correction in `80a440fc6`: remove unused/unsupported options and await observable card removal/restoration after scheduled query notifications, retaining saved-preference and no-PUT assertions. The subsequent current run passes those suites and typechecking. Source acceptance is not a test/typecheck/database pass.

**Independently source-accepted captures:** `667d2c5be` contains p5's exact 11 shared comparator/MultiSelect/Keys paths plus the model-selection spec; `0cad9022d` contains R19's six resolver/test/Docker/workflow paths plus the release contract. R19 includes the actual linker-value fixture and four-platform binary/Docker binding. These commits are included in the hosted tree above, whose overall validation is not green. The update-source UI wording is a separately frozen p6 slice under independent review; installed binaries/settings have not been changed. R28 plugin/metadata and channel caller slices were subsequently accepted and captured as recorded below; new hosted test findings require separate corrections.

**Next captured tree:** pH accepted the exact six R28 plugin/metadata files, captured in `93e1e2c9e` with the model-selection contract. Commit `8f0e275a4c8263501a8a1713625480cac7fcd7fb` adds the independently reviewed temporary locale workflow/script, including `persist-credentials: false`. Locale generation run `45716933131` succeeded on merge `9e3e73405268b5a72136ba2d44f2230af79888c4`, whose tree `ef488e85de666f68a7e19f5093421206b0b6826c` exactly matches committed head `8f0e275a4`. Root applied only its generated artifact patch: six new keys in each of seven locales, no deletions. pK independently accepted all 42 values and exact interpolation tokens; root captured them in `a37689a3e`. Sync reports zero missing/extras but existing untranslated counts of seven Japanese, eight Russian and six Chinese entries; this is not a global translation-completeness claim. No local generator/sync ran.

**Newer PR #4 evidence:** run `45716932767` targets head `8f0e275a4c8263501a8a1713625480cac7fcd7fb`; actual checkout and `git log` confirm merge `9e3e73405268b5a72136ba2d44f2230af79888c4`. Frontend job `139565406067` failed TS2532 at `channel-plugin-config-fields.test.tsx:202` and two tests (plugin model-scope submit callback, API-key model-limit cache refresh); 3646 tests passed, two failed in 288 files. Backend job `139565406564` passed formatting, root/independent-module vet/build but failed `TestChannelWaitRouting/quota_429_does_not_queue`: expected wallet 1000, observed 999 before asynchronous refund completion. That source diagnosis does not establish permanent loss. Integration job `139565406540` subsequently completed successfully; the overall run remains failed. No uncommitted correction is covered by this run.

**Later local captures, hosted validation pending:** `4fc4bfcc6` contains independently accepted pK seven channel ordering paths plus spec; `5af999d3e` contains root-reviewed exact 12 hosted formatting corrections; `0e6a2c416` contains pH-accepted API-key model-limit `waitFor` correction plus its observable-query test contract. R19's two-file UI slice, including its final waitFor correction, was independently accepted and captured with the release spec in `5da5a50fe`. Playground P1's six files were independently accepted and captured with the chat-layout spec in `cbc316bcf`. w6E:p4 owns the two newly failing plugin test paths; production remains frozen. Root's next translation dictionary batch adds the SDK-confirmed five-language sentence and five fixed safe upstream errors, with locale generation still hosted-only.

**Refund teardown finding:** persisted wallet/token balances do not fence the nested wallet cache worker: `IncreaseUserQuota` previously enqueued it even when Redis was disabled, and the worker read Redis globals only when scheduled. pK stopped without a test-only balance fix. Root then authorized exactly `model/user.go` scheduling guards in both Increase branches and Decrease, matching the existing token-side disabled-cache guard, plus `TestChannelWaitRouting` in `controller/channel_pin_retry_test.go` to await exact persisted wallet/token balances and order cleanup. Enabled-cache behavior, SQL ordering, billing arithmetic, service refunds and global pool APIs stay outside that correction. Source freeze, independent review and hosted validation are still required.

Earlier PR evidence is precise to its tested tree:

- `45676645347`: PR head `d1b33a4142b8d3fd37f522e5dbacf1bcb667b244`, actual synthetic merge checkout `fb783d309638d419bbca4f67e0229b23de9f657a`. Backend/integration succeeded; frontend 3576/3576 tests in 288 files, typecheck/lint/build succeeded. Overall failure was formatter-only in `multi-key-key-scope.test.tsx`; correction was committed in `ea3037cfb`.
- `45685035807`: PR head `1c9dd209de91e8312f34ad505fbdc328c9bce200`, actual merge checkout `81b3d362f36790ca1a0017d2602741fe9a8c1738`. Backend and full DB/integration succeeded. Frontend failed TS2769 for an unsupported role-query `exact` option, one missing button type and four native-disabled assertions against a non-native Switch. Tests were 3600/3604 across 287/288 passing files; frontend build succeeded and formatter was skipped. The source corrections in `ef8d72ff4` are covered only when a subsequent run validates them.
- Observed engine versions: SQLite 3.50.4, MySQL 8.4.13, PostgreSQL 16.16, Redis 7.4.12, ClickHouse 25.8.33.6. Released migration baseline in those runs was `53a71f88d5b568847cd7233a08f934824dcb22d3`, seeded then verified twice per relational engine. It must not be mislabeled the latest released source for new migration work. Integration included `go test -p 1 -count=1 -v ./model ./service ./controller` with real service DSNs.

**Remaining work:** R28 shared/Keys, channel and plugin callers and the later plugin-test diagnostics are independently accepted and captured; execution remains pending. R25 official status is with its new sole five-file owner w6E:p4; R34 safe upstream errors remain in progress. R26's corrected eleven paths are re-frozen under independent review. Playground empty-project behavior is captured, while attachments and spool hardening remain separate. R33 log scope/channel search and R35 model-square layout have exact implementation ownership. R36's first persistence/management slice is underway but does not implement runtime/UI support; R29 monitoring, further seven-locale integration and installer work remain. R24's exact five-path primary foundation is saved with test work in progress, not frozen; source integration/readers/backfill/cleanup and production capacity proof remain separate gates. No retention or cleanup readiness is claimed.

**Fingerprint follow-up:** current `fingerprint.tsx` equals the installed release `37a4174` at the compared snapshot. It still has budget controls and job-only sample cards, confirming a source gap. The user-pasted layout is transcribed in `research/fingerprint-reference-layout.md`; three initial sample cards, actual preview/dispatch prompts, no visible estimated budget, channel/Key selection and effective endpoint linkage are required. The multiple Base URL/homepage/per-Key upstream protocol requirement is R36. New requests and exact current ownership are in PRD/design/implement; partial UI changes are not full R5 completion.

**Migration remains deferred:** old source `D:\My2KProjects\new-api`; target `E:\MyNewProjects\WebProjects\new-api`. Target files/Git remain untouched. Target Pi operate only on explicitly assigned old-source paths. Complete product work and hosted gates before branch/installer/artifact audit, final main synchronization, target pull/comparison and handoff.

## Historical bookkeeping and pre-release validation snapshots

The following inventory, ownership and CI observations describe earlier worktree states only; they are not current staging instructions, outstanding-release claims or validation results for R21.

**Frozen bookkeeping snapshot (2026-11-25; HEAD `4511dda22`):** root alone owns the index, stage/commit, and push. The tracked upstream pointer observed during this review was `480b952c8`; the newer commits through `4511dda22` include post-`480b` corrections and have not been revalidated by a new GitHub Actions run. Latest observed CI remains failed run `45618006535` on `480b952c8`. No local executable validation was run. The SSO incident remains unresolved in its existing report; no further investigation was performed.

**Exact pending Trellis inventory at that snapshot:** 81 status entries: 7 modified, 7 deleted, and 67 untracked. Commit-worthy candidates (65 entries) are the 7 modified records and 7 deletion/active counterparts of the intentional `11-18-finish-workspace-changes` move, plus 51 substantive untracked records: `.trellis/tasks/11-18-finish-workspace-changes/**` (15); `.trellis/tasks/11-24-channel-diagnostics-log-presentation/research/{capacity-unavailable.md,r13-r15-q8-verify.md,r13-r15.md,save-and-list-round-trips.md}` (4); `.trellis/tasks/11-24-channel-loading-save-performance/research/{r14-subscription-usage.md,r18-tooltips.md,update-round-trips.md}` (3); parent records `.trellis/tasks/11-24-console-responsiveness-diagnostics/{audit-source-freeze.md,queue.md}` and `research/{ci-wiring.md,commit-plan-progress.md,commit-plan.md,commit-progress-live.md,pre-ci-review.md,pre-ci-web-review.md,r19-update-source.md,r20-invite-registration.md,sso-421-incident.md}` (11); `.trellis/tasks/11-24-dashboard-node-ranking-details/research/{other-mutation-round-trips.md,r16-settings-batch.md,r17-retention.md}` (3); `.trellis/tasks/11-24-management-mutations-code-batches/research/middleware-round-trips.md` (1); all 13 records under `.trellis/tasks/11-25-console-forward-to-master/` (task artifacts and substantive research); and `.trellis/tasks/archive/2026-11/11-19-playground-capabilities/research/baseline-review.md` (1).

The other 16 untracked archive entries are raw inter-agent message/dispatch/runtime captures, not durable task findings; exclude them from the commit and preserve/move them outside the repository if root wants a clean tree. Exact set: `11-21-channel-allocation-console/research/{msg-contract.txt,msg-startup.txt}` (2); `11-21-channel-key-allocation-log-diagnostics/{dispatch.md,pi-billing.md,pi-keys.md,pi-logs.md,pi-ui.md,research/dispatch-runtime.md}` (6); `11-21-channel-manual-balance/{msg-root-ack.txt,research/msg-keys-contract.txt,research/msg-logs-buildfix.txt,research/msg-logs-confirm.txt,research/msg-ui-contract.txt,research/startup-msg.txt}` (6); `11-21-key-allocation-quotas/{msg-billing.md,msg-startup.md}` (2). The seven modified paths are `.trellis/spec/backend/logging-guidelines.md`, `11-24-channel-loading-save-performance/report.md`, parent `{dispatch.md,prd.md,report.md,task.json}`, and `11-24-dashboard-node-ranking-details/report.md`. The seven deleted paths are `11-18-finish-workspace-changes/{check.jsonl,design.md,implement.jsonl,implement.md,prd.md,report.md,task.json}` under `tasks/archive/2026-11/`; keep these deletions paired with the active task directory, not rolled back.

**Artifact exclusions already safely moved (not deleted):** `node_modules/` plus 16 generated records (five `_web_*.cjs` scratch scanners, seven CI annotation/check-run/job JSON dumps, `run-logs.zip`, R17 locale-key JSON, archived `pi-runtime.json`, and `prepare_pi_dispatch.py`) to `D:/My2KProjects/new-api-workspace-artifacts/20261125-205747/`. The move manifest is retained there; the repository root `node_modules/` is absent. Content scan found no high-risk credential/token/private-key/credential-bearing-DSN patterns in the pending Trellis files; no raw usable secret was identified. This is a bounded pattern review, not a general secret scanner. No paths were staged (index empty at snapshot).

Run `45618006535` passed frontend typecheck and some early integration steps, but failed changed-Go formatting in `middleware/audit.go`, frontend formatter/lint and 9 Vitest assertions, plus the bounded-channel/publication MySQL integration selector. Backend vet/build/tests stopped after formatting failure; later database selectors were skipped. Frontend failures included stale update-release cache, settings-save expectations, dashboard panel text queries, and user drawer request/retry counts. MySQL channel fixtures observed counts polluted by unrelated existing rows. These are concrete failed assertions, not proof of a production regression or a green database matrix. Formatter/lint/test corrections have since been committed or remain in the shared worktree, but are unvalidated.

That hosted run printed SQLite 3.50.4, MySQL 8.4.13, PostgreSQL 16.16, Redis 7.4.12, and ClickHouse 25.8.33.6. The prior `45433024113` for `9329486b8` failed; still older runs contain specific passing gates only and do not validate the current source. Merge/release remain pending. no local build/test/lint/typecheck/database probe has been run for this parent task.

Earlier run `45404921876` passed frontend typechecking, changed-file formatting/lint, backend vet and the root/independent-module builds. Its explicit console lint step found nested ternaries in `fingerprint.tsx` and a redundant fragment in `channel-budget-cell.tsx`. Those source corrections are committed. Failure-context annotations and log artifacts added for the next run exposed the backend causes listed above while retaining the test commands and failure exit codes.

Source corrections include asynchronous audit assertions that drain the durable outbox, cancellation of obsolete channel-list requests, fingerprint search debouncing and retryable business errors, and group visibility regression fixes. Group order is numerically ascending; existing global grants are additive. The manual editor synchronizes loaded settings, and explicit hidden rules run after level inheritance. These changes are not accepted until hosted checks pass.

## R1–R20 delivered scope — historical source handoff

The pending/failure notes in this section predate the successful `370bd0847` release workflow above. They retain the original handoff context; current R21 validation is tracked separately at the top.

- **R1 — channel loading:** bounded, paginated channel search/options; SQL-backed tag filtering and counts; batched key-entry projection; guarded cache publication; atomic channel create/update publication and audit enqueue. Channel names and sensitive channel data remain behind existing admin permissions.
- **R2/R3 — management mutations and code batches:** durable audit outbox with retry leases; atomic invitation/redemption batch creation with retry identity; actor-bound recovery and history/export APIs; shared frontend export flow for current selection, filtered results, and historical batches. Redemption claim-limit batch identity remains separate from operation retry identity.
- **R4/R5/R6 — channel diagnostics and logs:** channel cards show local budget in the quota region and the requested metric order with relative last-test time; fingerprint results display three prompt/output cards while retaining the admin gate and cancellation; common log columns use the requested priority order. All seven locale files were updated.
- **R7/R8/R9 — dashboard and rankings:** safe instance-resource summary for authenticated users; API entries can bind to one or more configured domains and retain stable IDs; homepage avatar navigates to the console and admin onboarding is hidden; model ranking opens a usage drawer with viewer-specific server-side identity masking and per-user quota.
- **R10 — group visibility:** numeric level direction is explained explicitly; global grants remain visible and editable through the existing pricing controls. Manual rules appear before levels, update when settings arrive, and retain unfinished rows on parent echoes. Explicit hides win over inherited/manual grants while preserving the existing mandatory own-group rule. Runtime and preview share the same resolver; existing service/frontend suites contain the regression cases.
- **R11 — rejected request log identity:** source preserves the parsed original model before selection rejection; absent model/channel use truthful placeholders. The hosted database selector still has unrelated channel-fixture failures; R11-specific end-to-end verification on the latest source is not established.
- **R12 — management mutations:** targeted publication and non-blocking UI changes are committed, with additional audit/cache paths investigated. Run `45618006535` failed a bounded channel publication MySQL selector before later DB gates; no end-to-end success or production latency measurement is claimed.
- **R13/R15 — drawer behavior:** inline quota reconciliation and stale-detail identity/loading guards are implemented in the existing user and sibling drawers. Newer user-drawer test/fixture corrections exist in commits after hosted SHA `480b952c8` and in the shared worktree; the preceding run reports user drawer assertion failures, so these changes need a new hosted run.
- **R14 — subscription balance spending:** committed source projects recorded balance-funded subscription redemption charges separately from ordinary quota usage; it is not `amount_used`. Three-database verification remains pending.
- **R16/R17 — settings batch and log retention:** committed source adds atomic ordinary-option batches and opt-in, default-zero log/request-content retention with existing safety fences. Real relational/ClickHouse and focused authorization/retention gates were skipped in run `45618006535` after an earlier DB selector failed; do not call the matrix passed.
- **R18/R19 — tooltip readability and update source:** shared contrast and configurable update repository are in committed source; frontend source/test corrections after `480b952c8` have not been revalidated.
- **R20 and console forwarding:** source and regression handoffs are recorded in the child reports. Invitation bypass/security matrix, forwarding/race/origin, and final multi-database results remain hosted gates; no ASVS-compliance claim is made.


R10 authorization review consulted the OWASP Authorization Cheat Sheet (deny by default and validate permissions on every request) and ASVS 5.0.0. Permission resolution stays server-side; authentication/session flows and stored configuration are unchanged. The relevant regression sources cover inherited denial, conflicting grants, mandatory own-group access and manual grants. Runtime verification remains pending in Actions; no security-compliance claim is made.

## Validation and release policy

All checks must run in GitHub Actions. The CI workflow includes root and independent-module build/vet, the existing full database integration job, focused SQLite/MySQL/PostgreSQL channel and code-operation selectors, race selectors, frontend typecheck/format/lint/tests/build, and changed-Go formatting. The management migration test uses fresh and upgrade-shaped fixtures on SQLite, MySQL, and PostgreSQL. The separate hosted gate invoked the real startup migration at released commit `53a71f88d5b568847cd7233a08f934824dcb22d3`, seeded legacy data, and invoked current startup twice against each isolated engine. This specific gate passed for `afbdc4c92`; it covers primary startup migration and its asserted preserved data/indexes/uniqueness, not separate log-database startup or all remaining database behavior.

Only the exact hosted results identified above are claimed: the prior console release and R21 branch/merge checks and publication passed; the new UI follow-up has its own pending exact-SHA hosted gates. Formatting and changed-file lint must cover the complete branch diff, so a subsequent correction commit cannot hide an earlier failed file. Diagnostic annotations retain nonzero exit status and full log artifacts; independent frontend checks continue after a formatting failure to expose all failures in one run. The audit outbox guarantees atomic mutation-plus-audit on transaction-owned paths such as code batch creation, channel create/update and ordinary-option batches; generic middleware enqueues after business commit and retains a post-commit crash window. Failed enqueue has a bounded direct sink fallback, but simultaneous failure of both paths cannot undo an already committed nontransactional mutation. Delivery is at-least-once; ClickHouse has no event-id uniqueness guarantee.

After the exact branch SHA is green, merge it into `main` and allow the existing `docker-fork.yml` workflow to build and publish the release. Do not create a manual tag or bypass that workflow.

## Reports by owner

- Channel loading and cache publication: `../11-24-channel-loading-save-performance/report.md`
- Channel diagnostics, card presentation, and logs: `../11-24-channel-diagnostics-log-presentation/report.md`
- Dashboard instances and rankings: `../11-24-dashboard-node-ranking-details/report.md`
- Management mutations and code batches: `../11-24-management-mutations-code-batches/report.md`
