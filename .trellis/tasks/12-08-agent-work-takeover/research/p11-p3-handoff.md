# P11 / P3 — compact implementation handoff and corrections

## Conclusion

**Research is complete.** Three detailed topic notes accompany this handoff under the same task research directory. No product file, dependency, Git state, task activation, build/test/formatter/browser or install was changed/executed.

Worktree: `E:/MyNewProjects/Temp/new-api-ui-navigation-playground-20261212`.
Branch / inspected source: `feat/ui-navigation-playground-20261212` / `4671c810d9ed35cffedd1993d4b14ac8b75b9a9f`.

## Immediate P11 decisions supported by source

1. **No existing ZIP dependency/helper.** `web/package.json` declares Zod/dayjs/nanoid, not fflate/JSZip. Reuse `web/src/lib/download.ts:20-32`. A bounded ZIP32 STORED writer needs no added dependency; import method 8 requires native raw-DEFLATE or a new reviewed dependency. Details: `p11-p3-archive-contract.md`.
2. **Global settings are not per-chat.** `hooks/use-playground-state.ts:65-69` and `lib/conversation/session-export.ts:39-54` explicitly state this. Store imported model/parameters as inert, typed provenance; never call settings mutations during import/selection. Otherwise `conversationSchema` strips them and round-trip preservation is false. Details: `p11-p3-state-storage-compatibility.md`.
3. **Ordinary loading is destructive.** `storage.ts:272-352,420-443` truncates/collapses and rewrites messages. Existing export tests intentionally preserve a saved inactive 40,001-character message (`__tests__/session-export.test.tsx:133-139,309-366`). Import + ordinary activation/reload loses that history. The implementation must preserve imported records through a bounded lossless load path or explicitly reject unsupported lossless cases, not silently truncate. Preserve old normal-loader behavior outside this slice.
4. **Remap attachment IDs too.** `playground-attachments.ts:123-145` resolves by account + ID + metadata, not chat. Reusing an imported descriptor ID in the same tab binds to existing live bytes, and removal can delete original bytes (`:147-179`). Use fresh unavailable descriptor IDs, metadata only, existing reselect/remove recovery.
5. **Append atomically.** `persistIndex` silently defers with pending saves (`use-playground-state.ts:324-336`). Do not use it as an import success signal. Validate first, recheck mounted owner/latest refs, write new message keys, index last, publish state only after successful index, roll back only new keys on failure. Never loop ordinary create-chat/project actions.
6. **Legacy projects lack names.** Current v1 JSON includes source `projectId`, but no project records. Build fresh synthetic groups per distinct source project ID; do not merge with local same-ID/name projects. New ZIP must include real referenced project metadata.

## Precision clarifications for the detailed recommendations

- Proposed input limit is 16 MiB and expanded import limit is 32 MiB. **Any exported archive must also pass the 16 MiB final Blob/input-file ceiling** before downloading, so this app does not emit a ZIP that its own importer rejects. For STORED output, overhead counts toward that final cap. The 32 MiB expansion budget only admits bounded compressed archives; per-conversation durable limits remain separate. Reject an oversized whole selection with a clear result, not a partial archive.
- Before writing any imported message, preflight the **post-remapping** serialized `{version:1,data:messages}` envelope too: generated IDs alter size. Current saver uses character length; archive ceilings use actual UTF-8 bytes. Do not rename one metric into the other.
- Cap archive dimensions in one place: recommended at most 100 sessions, 100 projects, 101 entries, 256 KiB manifest, 4 MiB UTF-8/session entry. Reuse the 100-message persisted budget; bound versions/source arrays at the archive boundary without silently slicing them. These are proposals, not existing constants or user-approved larger storage retention.
- When the same source attachment ID repeats, require descriptor metadata to agree. Remap all consistent occurrences together; reject conflicting source descriptors. Fresh IDs must fit the existing 128-character bound. Do not bind any imported descriptor to the transient attachment cache.
- Preserve all message versions in array order. `getCurrentVersion` uses **versions[0]** (`lib/message/message-utils.ts:42-44`), although title derivation uses `.at(-1)` (`lib/conversation/conversation-utils.ts:58-61`). Import must not reverse versions or try to repair these different existing consumers.
- Config no-mutation tests must stabilize real current catalog options first. `hooks/use-playground-options.ts:384-426` already changes invalid model/group via ordinary fallback independently of import; the P3 change must not disable that existing behavior.
- Imported `loading`/`streaming` snapshots must never resume or remain an indefinite UI loader. Mark them inert through a non-destructive projection/status normalization that preserves their version contents and supplied timestamps; do not call `finalizeMessage` if that drops extra versions. Complete/error records remain unchanged.
- Sources are a separate safety boundary: storage only checks `href:string` (`storage-schema.ts:87-90`); `Source` forwards href to an anchor (`components/ai-elements/sources.tsx:87-94`). Mirror the existing upstream http(s)/no-credentials citation policy at import; do not rely on JSX to validate URL protocol.
- If the ZIP codec uses native Streams, reject unsupported method 8 clearly and still accept own STORED archives. CRC32 and actual-size verification are still required. Current Playwright WebKit project only runs homepage tests (`e2e/web/playwright.config.ts:41-43`); add an explicit capability run to claim WebKit validation.

## Existing regression file to extend

`web/src/features/playground/__tests__/session-export.test.tsx` already protects real selection, archived/collapsed project export, pending active/inactive histories, corrupt-file retry, exact config zero/false values and Blob URL cleanup. Preserve these tests and change only the container contract where authorized. Add legacy/v2 import, project/ID collision, size/schema/CRC/path rejection, same-tab attachment collision, storage rollback, owner/unmount late-result and settings-preservation checks. Details and Actions-only commands: `p11-p3-regression-plan.md`.

## Research artifacts

- `p11-p3-archive-contract.md` — complete manifest/JSON/container/dependency/native API analysis, limits and external documentation references.
- `p11-p3-state-storage-compatibility.md` — complete export/persistence/action call chain, global provenance, lossless history issue, ID/project/attachment rules and batch commit plan.
- `p11-p3-regression-plan.md` — existing test inventory, named red-before cases, compact integration/security test matrix and 1440/375 light/dark real-binary Playwright acceptance.

Only these four research files were authored. Root/P11 own implementation choice, exact source integration and all runtime validation in Actions.

STATUS: DONE
