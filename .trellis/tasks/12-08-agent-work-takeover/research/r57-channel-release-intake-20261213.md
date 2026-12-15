# Research: R57 and channel frontend capture intake

- Query: Which pJ-owned R57/R60/R61/R63/R65 slices are RELEASED and can be captured now?
- Scope: internal, read-only source and named handoff intake; no Git, tests, build, wrapper, Pi messages or web.
- Date: 2026-12-13, observed through 07:04 +08:00

## Findings

### Capture-ready independent slices

1. **Settings A1/A2 API addresses — stable released source, pending current-head hosted verification.** Owner p1H, tree `E:/MyNewProjects/Temp/new-api-settings-regroup-20261212`, branch `feat/settings-regroup-20261212`, handoff `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/pi-settings-regroup.md:105` and frozen table at line 142. Actual bytes still match:
   - `web/src/features/system-settings/content/api-info-section.tsx` E4720A35BAC8FC2F6D533D8E37F0788AD219DE8FB20D694BCA311CAB4B01400D
   - `web/src/features/system-settings/content/__tests__/api-info-section.test.tsx` 9EBE27997BB11AA3DA4BBF5FAC3973949145AB241F2FDE5BBE89AB161FC0F0DA
   - `e2e/web/tests/settings-api-visibility.spec.ts` 60D8A092699A457D36F8FA2460A4F22BBEF554FD9B3483D30331AA16C6AF4839
   - `web/src/features/system-settings/hooks/use-update-option.ts` 28596BABB0B4B4E04654556F4993EF3E31A1A80498EB14AC913B332D76D8AA7A
   Scope is API-address Hide/Show, dialog behavior, stable pending-row identity and option-query invalidation. The hook also contains Turnstile invalidation: capture only the API-info key hunk when isolating A1/A2. Historical 24/24 is in the note; Playwright/current integration acceptance is open.

2. **Settings group reclassification — stable released two-file slice.** Same owner/tree/note. Actual bytes match `web/src/features/system-settings/models/group-ratio-visual-editor.tsx` BC80E58D72B22A09E64D646BE80B3551EA3C1F3D681EAAD75FC171733894D809 and `web/src/features/system-settings/models/__tests__/group-settings.test.tsx` FA10BCCE456791F4E9D96D879B1D0221FB838E73A2B21D1434C634D325FDC5BE. Scope: move full GroupLevels/preview/manual grants to Pricing groups; preserve special-rule editor. No backend/billing semantics. Historical focused result is recorded, final integration and E2E remain open.

3. **Console Content navigation position — source stable, shared test identity changed.** Same tree. `web/src/components/layout/config/system-settings.config.ts` remains 1C7B729F07E8DF32202ECAD13BE12DFA9171D810F8FD180593B9775F034DCED5. Source can be reviewed/captured alone, but the shared `settings-regroup.test.tsx` now belongs to active M2c work; do not capture the old test hash with it.

### Pending; no final release identity found

| Item | Current owner / tree | Source evidence and capture boundary | Why pending |
|---|---|---|---|
| Full settings/OAuth/Turnstile regroup + M2c | p1H; `new-api-settings-regroup-20261212` | Note lines 177–204 supersede the old all-frozen conclusion. `settings-regroup.test.tsx` actual SHA is 3D1FC743BBB46F34D3F9EFA541DD0E5743E0069D569F3E6F91920B209D561B4C; M2c E2E `settings-notices.spec.ts` is 871F175F6A5D4C538BE264A33FD950D28974BE20AAC343BB3BE82AD476801083. | M2c says IN PROGRESS, no final production manifest. Old shared-test SHA5D8E... is superseded. Seven locales already received the approved single key, so do not reapply old generator gate. |
| Notice interactions / real host | p1G implementation, p1K review; `new-api-notices-read-like-20261212` | `pi-notices-read-like.md:153` claims an older 13-file release. Actual `notice-panel.test.tsx` is A3173FEBA8583E19D33FB5C78CD500DD8999D1CC9568BE5729C49D6504DE5209, not released 06FEC866...1702. | Current six-path host/Retry/body-hash work is newer than note. Need new frozen list; do not capture old13 wholesale. Backend is root PR141; settings M2c/host boundaries remain separate. |
| R60 channel-card number | p19; `new-api-channel-card-r60-20261213` | `channel-concurrency-number.tsx:41–86` implements retained numeric value and tooltip-only reason; context line47 has lastKnownById. | No R60 final manifest in named notes/reset/current-task research. Number/context files were being changed at 07:02; active owner WIP. |
| R61 model health bars | p18; `new-api-channel-model-status-r61-20261213` | Target drawer model availability/sections exist. The existing `channel-models-section.tsx:35` is still the generic wrapper; that alone is no proof of delivery. | No final source/test/hash handoff found in named locations; keep p18 ownership. Must reuse model-square data/component with channel scope. |
| R63 selection + save lifecycle | p3; `new-api-multikey-select-r63-20261213` | `multi-key-sync-dialog.tsx:65` applies select/clear to visible models; lines208–228 have All Keys controls; original onApply callback line41. | Source exists, no final frozen hash list or Vitest/Playwright handoff found. Save-success close/toast/refresh also touches owning manager hook/caller, so do not capture dialog alone as R63 complete. |
| R65 result cells + R64 rendering | p1J; `new-api-channel-test-results-r65-20261213` | `channel-test-dialog.tsx:1951–1974` prefers upstream summary and introduces TestResultCell; lines2172–2202 render original upstream fields. New E2E `e2e/web/tests/channel-test-result-cell.spec.ts` exists. | No final manifest/hash handoff found. Backend DTO belongs p14/p17: `other.admin_info.upstream_error={status,code,type,message,body}`, redacted body <=4KiB. Source presence is not release proof. |

## Files found

- `.trellis/tasks/12-08-agent-work-takeover/prd.md`: R57 ownership, R60/R61/R63/R64/R65 acceptance contracts.
- `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/pi-rules.md`: binding source isolation, tests-first, real E2E and root Git rules.
- `pi-settings-regroup.md:105–204`: original release table plus later M2c test/source continuation.
- `pi-notices-read-like.md:153–158`: old released slice, current bytes no longer identical.
- Named four channel trees: active production/test code present, no final ready manifest located.

## Related specs and code patterns

- `.trellis/spec/frontend/channel-card-interactions.md`: keep card keyboard activation and channel metrics semantics, no nested-control regression.
- `.trellis/spec/frontend/model-selection.md`: preserve effective selection, identity changes and authorized model sources.
- `.trellis/spec/frontend/index.md`: shared UI and existing frontend contract entry points.
- `.trellis/workflow.md`: research persistence and approved task lifecycle.

## External references

None consulted; this is local intake, not a protocol/security implementation or external-fact review.

## Caveats / Not Found

- No research.jsonl exists at the active task root; implement.jsonl/check.jsonl were intentionally not loaded (research role isolation).
- No Git operations, source changes, Pi contacts or runtime checks performed. Only this research artifact is written as required by the researcher role.
- Old DONE/SOURCE RELEASED notes are not promoted when later shared-file hashes changed.
- Other roots pY/p14/p1A/pR and their active PRs were excluded from the capture list.
