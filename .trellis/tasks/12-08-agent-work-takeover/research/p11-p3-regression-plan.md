# P11 / P3 — focused regression and Actions acceptance plan

## Conclusion

**Extend the existing session-export suite first.** It already covers the real panel -> state hook -> saved/pending history -> browser download path. Keep those guarantees while changing the file container and adding import cases; do not replace it with codec-only tests or snapshots.

Baseline: `E:/MyNewProjects/Temp/new-api-ui-navigation-playground-20261212`, branch `feat/ui-navigation-playground-20261212`, HEAD `4671c810d9ed35cffedd1993d4b14ac8b75b9a9f`. This research ran no Vitest, TypeScript, formatter, build, browser, install or task script. Every test below is a proposed acceptance check, not a passing result.

## Current regression evidence (whole files read)

### Primary existing suite

`web/src/features/playground/__tests__/session-export.test.tsx`:

| Lines | Current contract to retain |
| --- | --- |
| 63-144 | Exact shared config including `temperature:0`, `seed:0`, `stream:false`, `web_search:true`; two message versions, Unicode text, reasoning/timing, archived history. |
| 146-164 | Real `ConversationPanel` wired to real `usePlaygroundState`, not a fake exporter. |
| 168-177 | FileReader download inspection; jsdom Blob compatibility. |
| 179-217 | Per-account storage fixtures, actual anchor/object URL capture and cleanup. |
| 219-241 | Keyboard selection toggles selection without activation. |
| 243-307 | One download for selected chats, precise payload, current chat and selection unchanged, clear-selection behavior. |
| 309-366 | Collapsed project export includes open **and archived** sessions; all-archived variant; inactive 40,001-character history is untruncated. |
| 368-381 | Empty project export disabled; no Blob/object URL/download. |
| 383-423 | Export recovers unsaved active and inactive messages even when browser storage rejects writes. |
| 425-456 | Corrupt inactive history aborts the whole export, shows error, retains retry, succeeds only after repair. |

The old `.json` filename/MIME/JSON-reading assertions must change for ZIP; the behavioral assertions and literal expected data remain. Freeze the old v1 literal envelope as an independent legacy-import fixture instead of deleting backward compatibility coverage.

### Other relevant existing suites

- `web/src/features/playground/hooks/__tests__/use-playground-state.test.ts`: pending-write recovery and unchanged durable index, same-chat selection no-op, project history preservation, pin ephemerality/identity and distinct-chat reload.
- `web/src/features/playground/lib/storage/__tests__/conversations.test.ts`: migration message/index failure recovery, 1 MiB rejection, project restoration/creation order, older indexes without projects.
- `web/src/features/playground/lib/storage/__tests__/storage.test.ts`: per-account config/messages/toggle isolation, ownerless legacy cleanup, signed-out non-persistence, optional reasoning fields.
- `web/src/features/playground/lib/streaming/__tests__/payload-builder.test.ts`: descriptors-only persistence, MIME/Base64/count/decoded-byte validation, loss-of-bytes blocks replay, account isolation, shared attachment release behavior. Reuse these contracts; do not duplicate every attachment case in the archive suite.
- `web/src/features/playground/components/conversations/__tests__/conversation-list.test.tsx`: keyboard/menu/cancel/empty project/archived grouping and exact project accessible names. P1/P2 change the creation layout, not the core project-history guarantees.

## Tests-first slice: meaningful baseline failures

Use existing imports/components wherever practical so the tests-first commit still typechecks; absence of a new module/export is not useful named product red evidence.

1. Change the existing selected-export case to expect a `.zip`, `application/zip`, one `manifest.json`, one JSON record per selected chat and literal preserved data. **Red before:** current code downloads `playground-sessions-....json` with JSON MIME at `session-export.ts:57-61`.
2. Add a real mounted Playground/panel case that activates `Import chats` and uploads an existing v1 JSON fixture. **Red before:** no Import action/input/callback exists (`conversation-panel.tsx:43,56-77`; `index.tsx:175-192`).
3. Add a same-project round-trip/collision case through the real state/UI boundary; existing IDs/names and settings must remain. **Red before:** import action is absent, not a mocked implementation throwing the desired error.
4. Codec security cases can join the implementation/API slice once the pure decoder interface exists, or use the externally visible upload path. Keep tests-before source and implementation source separately releasable; root pushes tests, captures the named failures, then implementation, as the brief requires.

## Focused ZIP/legacy contract cases

Suggested location: extend `__tests__/session-export.test.tsx` for user/state integration; if a separate codec is introduced, at most one feature-local codec validation file under `lib/conversation/__tests__/`. No per-layer duplicate fixtures/assertions.

| Trigger / input | Exact expected invariant |
| --- | --- |
| Two selected chats, project name containing Unicode and unsafe path characters | One ZIP; ordinal safe entry names, titles/names preserved only inside JSON; manifest IDs/files/projects exact; no traversal/reserved basenames. |
| Collapsed research project with one archived 40,001-char message | ZIP includes both histories and project metadata; collapsed state, other selection and activation unchanged. |
| Pending active/inactive arrays while setItem throws | ZIP preserves pending arrays, does not flush or alter the index, warning remains. |
| One corrupt saved selected history | No partial ZIP/download/object URL leak; one error; repairing storage then retry succeeds with unchanged selection. |
| Literal v1 export with `configurationScope:'playground'`, no project list and two shared source project IDs | Appends new chats; deterministic synthetic group(s) preserve equality of membership; existing same-ID/name groups untouched. |
| v2 export/import/export, two message versions/reasoning/timing/sources | Contents/order/timestamps/archived/title flags and archival model/parameters preserved modulo deliberate identity remapping; no storage normalization erases text/versions. Test after selection **and remount**, not only initial import. |
| Repeat same archive import while same source IDs already exist | A second independent copy; all conversation/project IDs fresh; existing histories and provenance unchanged. |
| Generated UUID collides once, or repeatedly | Retry handles one collision; bounded clean failure handles repeated collision; no overwrite/infinite loop. Include an occupied orphan message key not present in the index. |
| Empty/unknown-version/wrong-discriminator/wrong-scope/empty-sessions/non-array message input | Reject complete file; no state/storage mutation. Missing optional fields from real old v1 remain accepted. |
| Duplicate manifest entries/IDs/files, session ID mismatch, missing/extra files, duplicate project IDs or unknown project reference | Reject before commit; no silent dedup/drop/rebinding. |
| Role/status/type mismatch, empty versions, duplicate message keys, non-finite/unsafe timestamps, stringified numeric attachment size | Reject; values are not coerced. Ordinary explicit 0/false/null survive unchanged. |
| Unsafe imported source href (`javascript:`, data/file/relative URLs or embedded credentials) | Rejected at import boundary; allowed absolute http(s) remains. Storage's string schema alone is not enough. |
| Path names `../x`, `..\\x`, `/x`, `C:\\x`, `\\\\host\\x`, `manifest.json\u0000`, duplicate `manifest.json`, percent-encoded names | Reject as invalid archive; no sanitize-to-same-name result, fetch or disk extraction. |
| Truncated EOCD/central record, invalid count/offset, local-central disagreement, overlapping/reused members, encrypted/symlink/unsupported method/ZIP64 | Reject container before schema publication. Do not accept a local-header-only stream. |
| STORED and method-8 fixtures generated by an independent tool | Both decode identically where method 8 is supported; no gzip/zlib confusion. Unsupported native raw-DEFLATE path gets a clear error; own STORED archive still works. |
| Correct JSON but corrupted CRC or declared-size mismatch | Reject integrity even though JSON parses. A self-consistent bad container is not proved valid by JSON alone. |
| File >input cap, too many entries, per-file/aggregate declared cap, actual inflation >declared/cap | Reject before allocating full output where possible, cancel bounded reader, no partial import. Use small explicit malicious headers/streams, not random/stress loops. |
| UTF-8 Unicode/emoji and malformed UTF-8 | Exact Unicode round-trip; malformed bytes rejected, no U+FFFD replacement acceptance. Optional UTF-8 BOM handled consistently for legacy JSON. |

Use literal fixture content or independently produced fixed bytes for malformed/DEFLATE cases. A round trip using only the production writer and reader can hide a shared wrong ZIP/CRC implementation. In Actions an independent stdlib ZIP reader (Python `zipfile`) can inspect the real download, or checked fixed ZIP fixtures can be read without adding a JS runtime ZIP dependency. Do not copy the production codec into the test to calculate expected output.

## Transaction / state / owner cases

Extend the state integration coverage rather than mocking the importer:

1. **Message-write failure at second imported chat:** original index/config/toggle keys and histories identical; first new message key removed, no new projects/chats published, error shown, retry appends once.
2. **Final index-write failure:** all new message keys rolled back, original active ID and durable index intact; no success toast. Index-write `skipped` while signed-out is not success.
3. **Existing pending changes cannot flush:** preserve their in-memory histories and warning; do not add imported metadata to a durable index referencing absent messages.
4. **New chat/project created while file read is held:** import combines with latest refs, not the old render snapshot; neither action disappears.
5. **Account switch/unmount/superseded operation during held FileReader/decompress:** no late localStorage writes or download, no foreign chats/projects/toast/state; operation cancellation respected. Resolve/reject a controlled Promise barrier, not a sleep.
6. **Current shared config differs from incoming model/group/parameters/toggles:** both in-memory values and serialized config/toggle keys unchanged before/after import, imported selection and reload. Archival snapshot remains available on later re-export. Channel pin remains current/ephemeral, never imported.
7. **Active composer draft and generation exist:** passive append import leaves them alone; a malformed file never cancels generation or clears text/edit state. If activating imports by deliberate design, assert stop only after validation and before activation, using the existing conversation action boundary.
8. **Same file selected again after failure:** resetting file input enables retry; one import per deliberate action and no duplicate event commit.

The current storage layer has no cross-tab transaction. Add a durable-index stale-plan rejection case if that guard is implemented; do not claim a broad transactional store from this P3 batch alone.

## Attachment collision / privacy cases

Minimal archive-specific additions:

- Retain a live text attachment in the original chat, export/import that descriptor in the same tab; imported descriptor ID differs and `resolveAttachment(imported)` is undefined, original still resolves.
- Remove imported attachment/chat; original live bytes remain and original payload still contains its expected inline file.
- Imported replay through real send/edit-submit/regenerate blocks with existing unavailable/reselect notice and no chat POST until reselection/removal. Do not drop descriptors into a text-only request.
- Add extra `url`, `bytes`, `file_data` properties to active/pending descriptor fixtures; neither ZIP bytes nor persisted imported JSON contains them. Inactive histories already get Zod stripping; active/pending export must do the same.
- Invalid MIME/count/size rejects metadata import; archive `attachments/secret.txt` member or descriptor remote URL never gets fetched/stored as bytes.

Do not reimplement or broaden the attachment byte runtime: existing payload-builder/attachment UI suites protect its full budgets and lifetime.

## Playwright (real binary, Actions only)

Create one owning spec, e.g. `e2e/web/tests/playground-archive.spec.ts`, rather than mixing this with the expensive channel-selector suite. Use the real app and the existing `loginAsRoot(page)` / `apiRequest(page,...)` exports; no new login/setup stack.

A compact user-visible flow runs at **1440x1000 and 375x844, light and dark**:

1. Log in through the actual page. Obtain owner ID through `/api/user/self`. Existing `channel-selector-retry.spec.ts:32-69` demonstrates account-scoped local-storage history seeding (not DB access); prefer importing the fixture through the actual UI when testing import.
2. Open `/playground/`; on mobile use `Open chat list` and scope to the visible `Chat history` Sheet. The desktop aside and mobile host share the panel code but can coexist in DOM; use visible/scoped locators, not `getByRole(...).first()`.
3. Use Import action with keyboard/file chooser; upload a real legacy JSON fixture. See new project/chat labels, archived group, preserved message after selecting; existing chat remains.
4. Select two chats and perform selected export; `page.waitForEvent('download')`, assert ZIP name/MIME/signature and independently inspect manifest/files/content from the downloaded file. Selection and active message remain. Repeat project export with project collapsed and archived history included.
5. Upload the downloaded ZIP back through UI; count/labels show independent copies, source groups retained, existing settings unchanged. Reload and select imported text/version/timing to exercise durable load.
6. Upload malformed/path/oversize fixture; visible error toast, no extra chats/project, existing composer draft and active history remain. Retrying a valid file works.
7. Import descriptors-only history; see reselection notice and blocked replay without fabricated upstream success or paid request. Real network listener asserts no `/pg/chat/completions` POST for import/export.
8. Assert keyboard access, pending/disabled state, no page/history horizontal overflow at 375px and no clipped Import control. Save screenshots for each viewport/theme for root review.

Existing `e2e/web/playwright.config.ts:39-43` restricts the WebKit project to homepage touch tests. A new Playground spec runs Chromium by default. If native raw-DEFLATE support is selected, root/P11 must explicitly run a WebKit-targeted archive capability case; writing an ordinary spec alone does not establish WebKit coverage.

## Test-runtime compatibility

- `web/vitest.config.ts` uses jsdom with `src/test-setup.ts`. Existing session-export tests intentionally use FileReader because jsdom Blob lacks `.text()`; use `readAsArrayBuffer` for binary fixtures/downloads or inject only the browser boundary. Node's Web APIs do not prove jsdom supplies them.
- If native `DecompressionStream` is absent in jsdom, test a controlled byte-reader boundary/unsupported path there and the real compressed fixture in the browser. Do not mock the parser/validator under test or bypass byte limits.
- Read listeners consume real `load`/`error` events; a mock setting `onload` but not dispatching the registered event leaves the operation pending and yields vacuous no-write assertions.
- Shared setup already supplies `getAnimations`; no new suite-local override is required.

## Root-owned Commands / evidence (not executed)

From the integrated worktree in Actions:

```text
cd web
bun run test src/features/playground/__tests__/session-export.test.tsx
bun run test src/features/playground/hooks/__tests__/use-playground-state.test.ts
bun run test src/features/playground/lib/storage/__tests__
bun run test src/features/playground/lib/streaming/__tests__/payload-builder.test.ts
bun run test src/features/playground/components/conversations/__tests__/conversation-list.test.tsx
bun run typecheck
bun run lint
bun run build
```

Then the existing real-binary workflow runs `e2e/web` Playwright with the new archive spec. Root records exact tested source SHA, named red/green assertions, viewport/theme results and downloaded ZIP interoperability result. All new user-visible error/pending/success strings need the seven locale additions under P11's approved locale workflow; this research authored none.

STATUS: DONE — proposed focused regression/acceptance plan; no tests executed
