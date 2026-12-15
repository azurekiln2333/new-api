# PR #127 Key-import continuation — source handoff

## Change boundary

- Sole writable worktree: `E:/MyNewProjects/Temp/new-api-key-import-targets-20261212`.
- Branch: `feat/key-import-targets-20261212`; starting HEAD: `428520d9f23c20e245cf0a5df72fd765bd6a02b6`.
- Existing WIP is preserved. Complete only the unified Key import dialog/helper and authenticated-account reveal/cache lifecycle. Keep existing Copy Key, Copy Connection Info JSON, Rotate, Delete, edit, status and bulk behavior.
- Expected implementation files: existing Key dialog/helper/provider/callers; existing seven locale additions and static keys remain in place. No API/server/shared UI/settings/API-address changes. This note records the source review and is not a new task or workflow activation.
- Reuse existing business `Dialog`, existing Select/Combobox, `LoadingState`/`ErrorState`, `useChatPresets`, `resolveChatUrl`, and `sendToFluent`. The only new protocol helper models CC Switch's provider import contract; no competing UI primitives are introduced.
- Source gap: unfinished native-root endpoint normalization, explicit-only safe preset activation, and live owner checks before returning cached/network credentials and performing post-await import/copy effects.
- Verification policy: root still owns Git/Actions. The user's later Plan A supersedes the local-test ban only through `pwsh -File E:/MyNewProjects/Temp/local-ci-tools/verify.ps1 web <worktree> <focused files>`, after sourcing `env.ps1` and root's announcement that the corrected wrapper is ready. No such announcement was received in this worker session; no local product check has run. No bare Go/Vitest/install/build/format/browser command was run.

## Frozen tests verified before edits

All four matched the full external `pi-key-import-targets.md` and `reset/key-import-tests-review.md`, and had no diff against HEAD:

| File | SHA256 |
| --- | --- |
| `web/src/features/keys/components/dialogs/__tests__/cc-switch-dialog.test.tsx` | `9973665591A6CD26AA0C80EB7DD495930353D98D33828BFB4C4F0C2E1F941EDA` |
| `web/src/features/keys/components/__tests__/api-key-listing.test.tsx` | `97CA9913DAB5BB037FE63BD2CA52077500BDD25853CB350083C8E76037478919` |
| `web/src/features/keys/components/__tests__/api-key-reveal-cache.test.tsx` | `0FA0B398528A3101D5EE456B4AA55BD041CA3CB0D2FCD66953BAF9A108245B67` |
| `e2e/web/tests/key-import.spec.ts` | `B209B8A24E9E2505C8600BCD6ED90B4036E5C856C988DF21A8F4F154175518C8` |

## Existing hosted baseline

`48920382445` is tests-only, not implementation CI. Its 63 failures in 3 UI test files do not establish the result of the unstaged implementation. The three Vitest files also fail formatting; the frozen dialog test has an independent optional-chain lint error at line 403. No frozen test will be edited by this worker.

## Read/security gate

Read full external handoff/review/pi-rules; worktree root/web AGENTS; takeover PRD/design/implementation plan; misc K1/K2 PRD; frontend model-selection and reuse specs; four frozen tests; Key provider/dialog/row/cell/bulk/table/rotation callers, API/types and existing rotation/address tests; shared Dialog/Select/Combobox/copy/confirmation/loading/error components; chat preset/resolver/Fluent; status/auth store/session/HTTP/query setup; E2E helpers; full reference CC Switch parser/provider. Read OWASP Authentication and Session Management Cheat Sheets in full. Applicable controls: existing server-owned reveal authorization and no-store, explicit recipient activation, credential non-persistence, opener/referrer isolation, account/session invalidation and rotation epochs. No server enforcement or full ASVS compliance claim is made.

## Completed source changes

- Existing dialog now covers the canonical CC Switch target plus configured client presets; 14 target applications and the reference-supported API formats; clean site/Key name default with edited-name preservation; reset on close/reopen/Key ID/session change; unchanged shared searchable, sorted, portal/keyboard model control. Credentials are not used as a React key or DOM launch link. Close clears the separate import-secret context.
- Existing `useChatPresets`/`resolveChatUrl`/`sendToFluent` are still the single client-config/transport path. Fluent receives exactly one `sk-` prefix. Relative links keep their original `window.open` value after base-aware validation. Executable/document schemes are rejected; external opens use `noopener,noreferrer`. Legacy `Chats` `ccswitch` sentinel is represented by the canonical target rather than a broken duplicate. Selection is bound to name+URL, not the array-index preset ID, so a refresh cannot switch the recipient silently; missing selection disables Import.
- CC Switch helper preserves a gateway prefix and removes a terminal `/v1` or `/v1beta` before applying the SDK base: OpenAI formats `/v1`; OpenCode Anthropic `/v1`; OpenCode/OpenClaw/Pi/OMP Gemini Native `/v1beta`; other supported native combinations root. Claude family aliases are emitted only for the Claude apps. Non-Anthropic Desktop accepts any supplied family model; model-less OpenCode activation is blocked because it creates a new provider ID.
- Existing Key provider is reset by user ID/session SID. Both cached and network single/batch reveals recheck the live store and provider lifetime; rotation's per-token epochs and in-flight dedupe stay intact. Row/cell/bulk copy and import recheck owner before their post-await side effect. The Key list and group/model caches are identity-scoped, and previous-owner list placeholders are masked.
- Copy Key, connection JSON encoder and raw configured connection URL, Rotate, Delete, edit, status and bulk contracts are preserved. No API/server/shared/settings/API-address source changed. Seven original locale WIP additions and `static-keys.ts` are preserved; this continuation did not rewrite locales or run a generator.
- Added one non-frozen suite: `web/src/features/keys/components/__tests__/key-import-regressions.test.tsx`. It covers versioned SDK bases, OpenCode model validation, Desktop family-only mapping, relative client links, preset reorder/removal, default sentinel deduplication, same-user SID/cache/late single+batch isolation, actual row Copy/Connection/Import suppression, and list/model cache isolation. These are authored regressions, not executed pass results.

## Independent source reviews

A fresh read-only checker reviewed the completed Key source and new suite, then reviewed the final delta and exact hashes: **0 additional actionable bugs**. The earlier review's relative-link, recipient-index, OpenCode and Desktop findings were verified against the reference and repaired. A separate protocol reader confirmed the four Gemini SDK `/v1beta` cases and the OpenCode activation requirement. Source review does not establish typecheck/test/browser acceptance.

## Frozen fixture gaps and root-owned next checks

1. **Semantic conflict — OpenCode model.** Frozen `dialogs/__tests__/cc-switch-dialog.test.tsx:60-64,163-186` marks OpenCode optional and expects a model-less launch. Reference `deeplink/parser.rs:141-150` permits parsing without a model, but `provider.rs:106-119,923-933` generates a new ID with `models:{}`, and `services/provider/live.rs:603-619` rejects activating it without at least one model. Production therefore requires a model; the new non-frozen regression protects this real contract. Root must coordinate the smallest explicit fixture correction; this worker leaves the frozen bytes unchanged. E2E already selects a model for every target, so its success path is unchanged.
2. **Mechanical frozen failures.** Tests-only run [48920382445 / Frontend job 150457832890](https://github.com/azurekiln2333/new-api/actions/runs/48920382445/job/150457832890) also reports the three Vitest files' formatting and dialog test line 403 optional-chain lint. Product edits cannot fix those frozen-source checks; root owns mechanical correction after preserving the immutable snapshot and recording new hashes. No assertion or check is disabled.
3. **Failure-safe auth fixture.** Frozen `api-key-reveal-cache.test.tsx:42-66` only resets auth on its successful path. A failed assertion skips that reset; global cleanup restores DOM/mocks but not auth. Root should move auth cleanup into unconditional teardown when updating frozen fixture mechanics. The new suite has unconditional auth/cache/storage cleanup.
4. **Execution.** The prior hosted 63 UI failures are tests-only baseline evidence, not this implementation. Root runs the approved updated Plan A wrapper against the focused Key suites, then source-bound hosted lint/format, real Playwright 1440/375 light/dark and independent final-head review. Security-related checks remain hosted under the user's policy. Existing E2E proves generated launch URI/clipboard/UI, not actual installed CC Switch consumption.
5. **Remaining coverage.** New checks cover the previously missing same-user SID, cached and batch reveals, pre-unmount completion, copy/import effects and identity-scoped queries. Real-browser account/session switching and installed-client import remain unexecuted, as do the new suite and frozen suites against this WIP.

## Security references and accepted boundary

Read OWASP Authentication, Session Management and CSRF Prevention Cheat Sheets in full; ASVS **5.0.0** V7/V8/V14 references: 7.2.1, 7.4.1, 8.2.1/8.2.2, 8.3.1, 14.3.1–14.3.3. Existing authenticated, owner-scoped POST reveal routes retain rate limit, audit and no-store middleware (`router/api-router.go:314-328`, `controller/token.go:193-211,636-672`). Frontend owner/cache invalidation supplements, not replaces, those server checks. API secrets remain memory-only and absent from new DOM/storage/audit output. Explicit external import still intentionally puts the credential in the recipient's protocol/web URL, the existing compatibility contract; ASVS 14.2.1 and full compliance are **not** claimed. Existing rotation reauthentication trade-off is unchanged.

## Exact source capture

HEAD/branch remain `428520d9f23c20e245cf0a5df72fd765bd6a02b6` / `feat/key-import-targets-20261212`; no Git writes. `git diff --check` returned no output. Tracked diff: **16 files, +611/-256**. Canonical tracked patch SHA256 (`git diff --no-ext-diff --binary HEAD`, UTF-8, LF-joined with final LF): **`5C05BAA0BD1983737B1ED7B07E943924BAEC18781A29300D7B9A674F6D9E6515`**. Untracked source/test are additional to that tracked statistic; this handoff is the third untracked path.

| Path | SHA256 |
| --- | --- |
| `web/src/features/keys/components/api-keys-cells.tsx` | `C007E331874089677ED90D4E195B733A1F165FAA252F3E25C25D7C4EF72B602A` |
| `web/src/features/keys/components/api-keys-columns.tsx` | `332A41B8ED845BD760DD621547ADB7F31FEE2BD8D19DC8BF404A88BA4B302E6B` |
| `web/src/features/keys/components/api-keys-dialogs.tsx` | `CF338C0D00E88B565E75D32907AEEE93405A0966063D4F6633686D136CF7E68A` |
| `web/src/features/keys/components/api-keys-provider.tsx` | `5278B9A03A9B3EF70367581372A5384539588FBB5DE783ED8CF9575C883B3B65` |
| `web/src/features/keys/components/api-keys-table.tsx` | `B190F9283CD2B6C7201CAA9A8C3A7D03B0EE35A8EFD45184EE5BD185CD18C191` |
| `web/src/features/keys/components/data-table-bulk-actions.tsx` | `45CA97FF7BCF39248C6FB19D3F850DD50476BDDE1BD486354E55EFA396BA4872` |
| `web/src/features/keys/components/data-table-row-actions.tsx` | `EA9C0B94E65541217490E714C23E65F2C29CB2CF46ADCE16278E2073C14D8A1B` |
| `web/src/features/keys/components/dialogs/cc-switch-dialog.tsx` | `6F7F3F80B2FFEF079E2C068495A28F85455004B34E2088701F0F6E2A0B826FDD` |
| `web/src/features/keys/lib/key-import.ts` (new) | `DB11A0D8B07C72618B7C1A83896B65CC3177B0C7AAB9A9CC9D65389AEA2EFE81` |
| `web/src/features/keys/components/__tests__/key-import-regressions.test.tsx` (new) | `53E9C32346DCAA6A8B14C568E762B0D66988AA50ECB5DA8F1E6ED28E11BBAF27` |
| `web/src/i18n/static-keys.ts` (preserved WIP) | `9E9DF135697B3547B171C2ECDB6AF130B0CC3F0F58D2E847DF8205FCE19B60E7` |
| `web/src/i18n/locales/en.json` (preserved WIP) | `B1F6FBCF23C64D0788BDBBD6FF1D45DCB8AD51757BFDD459E41AF034B01ADF5E` |
| `web/src/i18n/locales/fr.json` (preserved WIP) | `45442944F29251DCB1E32BAAB9B99C77477AE62EFFCECEFFA5FB2A0DEBBD7CEA` |
| `web/src/i18n/locales/ja.json` (preserved WIP) | `1CDA2453EFA747A6308BD1375F6EDE9E11A738308EDC8D5126FE1C6B34B15FE0` |
| `web/src/i18n/locales/ru.json` (preserved WIP) | `88E65E7CE9122622F5ECEEA2AADD667F9C63582D84C8A46A0ED516DA93A714A4` |
| `web/src/i18n/locales/vi.json` (preserved WIP) | `F34925A9B1FB93DE4303FDDA80BF233891664163047E2CDE019713BE1D23C239` |
| `web/src/i18n/locales/zh-TW.json` (preserved WIP) | `2E85D4EE07AEF6D0BF317ED42CD4B6B16EB264450F79DCD98FFCAE57E210E72C` |
| `web/src/i18n/locales/zh.json` (preserved WIP) | `4F8ED1FF2A2BA3082FF50FDF7B0D0A10516DFA27DD3C6474B28BAFFACE331972` |

All four frozen hashes were rechecked at source release and still equal the initial table. `git diff --name-only HEAD -- <four frozen paths>` returned no output.

### Focused wrapper command for root after ready announcement

```powershell
. E:/MyNewProjects/Temp/local-ci-tools/env.ps1
pwsh -File E:/MyNewProjects/Temp/local-ci-tools/verify.ps1 web E:/MyNewProjects/Temp/new-api-key-import-targets-20261212 src/features/keys/components/__tests__/key-import-regressions.test.tsx src/features/keys/components/dialogs/__tests__/cc-switch-dialog.test.tsx src/features/keys/components/__tests__/api-key-listing.test.tsx src/features/keys/components/__tests__/api-key-reveal-cache.test.tsx src/features/keys/components/__tests__/api-key-rotate-dialog.test.tsx
```

Wrapper v2.2 source was read only (SHA256 `8B7629BB581042EDA524431DDC38339515E82FC6262DA583A40C09E3E7390BC2` at observation). Root's completion announcement is the execution gate; this note does not authorize using an in-progress wrapper. Root owns test-freeze correction, verification, commit/push/integration and Actions.

## Current-main and browser supplement — 2026-12-12, pJ handoff

This section supersedes the earlier verification-readiness wording. User confirmed wrapper **v2.2 SHA256 `8B7629BB581042EDA524431DDC38339515E82FC6262DA583A40C09E3E7390BC2`** is final and enabled, then explicitly reserved the local slot for other PRs. No wrapper, push, merge or product/browser execution was performed by this worker. Production remains frozen; root/native owns the original three Vitest fixture/format/lint repairs. This worker edits only the new browser file and this report.

### Latest main compatibility

- Latest checked `origin/main` and `git ls-remote origin refs/heads/main` both resolve to **`675ca64547aeec972a31080dd3f3b363859a49c0`** (#130 merged), after earlier checks at `9c7ed1f639505ab111a633c30d4dc3ef55793a1b` and `ea10d66908b3ba5848efb64ee88ffa51cd143845`.
- Merge base stays `4671c810d9ed35cffedd1993d4b14ac8b75b9a9f`; HEAD stays `428520d9f23c20e245cf0a5df72fd765bd6a02b6`.
- **0 textual conflicts / 0 observed Key import semantic conflicts.** Main has no post-base change in Key production, chat presets/resolver/Fluent, the dialog/select/combobox/clipboard primitives, auth store/session/HTTP/status cache, frontend dependency manifests, or E2E helpers/config. The broader auth proof union adds only `request_plugin.review.update`, and option filtering adds only CPA/plugin-instance projections; Key/token/Chats/ThemeSettings routes and envelopes are preserved.
- WIP/main intersect in exactly **8 files**: seven locale JSON and `static-keys.ts`. Every locale has **19 feature delta keys / 39 main delta keys / 0 same-key delta intersections**. Feature hunks are at base insert positions 730/3695/3696; main's additions are elsewhere. `static-keys.ts` feature hunk is at base 559; main adds at base 56. Both sets must be retained; no file-wide ours/theirs replacement is needed.
- Read-only `git merge-tree --trivial-merge <base> HEAD origin/main` has 0 conflicting summary lines. WIP hunk/key intersection review covers the unstaged source that this committed-tree preview excludes. No actual merge/index write was performed.
- Comparing HEAD directly to main shows old versions of the frozen tests because the tests-only commit is only on this branch; main/base blobs of those original tests are unchanged. They are not a main-side deletion and must not be restored over this feature's tests.
- Fresh independent integration reviewer confirmed no new import/contract blocker (54 local import paths resolved). No unrelated API/server/workflow/plugin source was changed or copied into this worktree.

### Supplementary real-page acceptance file

**Sole new browser path:** `e2e/web/tests/key-import-preservation.spec.ts`

**SHA256:** `EB96BDEA89FBBB018EE62C723C790202D98CD912E5B8CA2DBD3D0046A84F3477`

Four authored cases, exact title template:
`Key import retains copy, connection JSON, edit, status, rotation and deletion at {1440|375}px in {light|dark}`.

- Real login, option/channel/token/model APIs, page and clipboard. Only `window.open` and the installed Fluent extension's DOM event boundary are captured, never an application API.
- Each case sets/restores actual `ThemeSettings` and `newapi:theme:v1:mode`, asserts real `html.light`/`html.dark`, uses 1440×1000 or **375×740**, and checks viewport/dialog geometry. Two screenshots per case (8 total): `key-actions-{width}-{theme}.png` and `key-import-opencode-{width}-{theme}.png`.
- Retains Copy Key and byte-exact `newapi_channel_conn` JSON/raw configured URL, editing name with reload and unchanged metadata, immediate disable/enable, Rotate cancel (no POST) and confirmed rotate (same token metadata/new credential), re-import/copy using only replacement secret, Delete cancel (no DELETE) and confirmed delete persisting after reload.
- Checks explicit-only reveal, no launch before submit, OpenCode Anthropic `/v1` plus required-model blocking, single CC Switch despite default sentinel, configured web URL substitution, Fluent single-prefix payload, and one-dropdown preset UI.
- First independent source review found a real new-fixture bug: token search is exact unless `%` is present (`model/token.go:120-142,195-201`). Fixed seed lookup to exact `initialName`, page/reload/removal filter to `${prefix}%`, and failure-safe recovery cleanup when the creation succeeded but ID lookup failed. No product search behavior changed. Second independent static review returned **0** remaining actionable fixture bugs.
- Original frozen `e2e/web/tests/key-import.spec.ts` remains worker-untouched, retaining 4 all-14-target/CherryStudio cases. The new file supplements it; it does not replace its assertions.

### Exact verification target list after pJ slot release

Use the enabled wrapper only, with `env.ps1` sourced first. Focused web targets (paths relative to `web/`):

1. `src/features/keys/components/__tests__/key-import-regressions.test.tsx` (new, SHA256 `53E9C32346DCAA6A8B14C568E762B0D66988AA50ECB5DA8F1E6ED28E11BBAF27`)
2. `src/features/keys/components/dialogs/__tests__/cc-switch-dialog.test.tsx` (root/native-owned fixture corrections)
3. `src/features/keys/components/__tests__/api-key-listing.test.tsx` (root/native-owned mechanical corrections)
4. `src/features/keys/components/__tests__/api-key-reveal-cache.test.tsx` (root/native-owned mechanical corrections)
5. `src/features/keys/components/__tests__/api-key-rotate-dialog.test.tsx` (existing rotate preservation)
6. `src/features/keys/components/__tests__/api-keys-mutate-drawer.test.tsx` (existing editor/query integration)
7. `src/features/keys/components/__tests__/api-addresses.test.tsx` (existing shared-provider API-address preservation; no UI edits)

Hosted Chromium browser targets:
- `e2e/web/tests/key-import.spec.ts`: 1440/375 × light/dark, all 14 apps + CherryStudio, 4 cases.
- `e2e/web/tests/key-import-preservation.spec.ts`: same width/theme matrix, original operations + real rotation/delete and 8 screenshots, 4 cases.

No new tests-only cloud-red round is requested: root already owns the prior three red records. Root controls corrected-fixture hashes, exact final integration SHA, local slot and hosted browser execution; no local or browser green is claimed.

### Source freeze and root-native test ownership

- **Production-only canonical diff stays `5C05BAA0BD1983737B1ED7B07E943924BAEC18781A29300D7B9A674F6D9E6515`.** All production/new Vitest hashes in the source table above remain identical. Once native fixture changes exist, an unfiltered tracked diff hash naturally differs; exclude the `__tests__` paths when checking this production freeze.
- Observed root/native modified test hashes (not written by this worker): dialog `3C66553E884F7EB70F9460E45C18780D2E83FC7A453D24306D6D4D6D2166F8F5`; listing `0B55BA95758B87DEEB612ED053B791C20D4B3145779361683B923B254FB51E45`; reveal-cache `63DC0FCED19DA472A8B300F9849B9862F91F39BE37D11ACB0C8489944B0A781D`. Root/native remains the authority for the final capture, not this intermediate observation.
- Original browser hash stays `B209B8A24E9E2505C8600BCD6ED90B4036E5C856C988DF21A8F4F154175518C8`.
- `git diff --check` remained empty. No production file changed during current-main review or new browser authoring. No actual page/browser acceptance was run because the slot is reserved.

STATUS: RELEASED — SOURCE FROZEN; LATEST MAIN STATICALLY COMPATIBLE; SUPPLEMENTARY BROWSER SOURCE READY; ROOT SLOT/EXECUTION PENDING
