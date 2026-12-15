# P11 / P3 — archive contract, dependency inventory, bounded ZIP design

## Conclusion

**P3 can retain the existing dependencies, but there is no reusable frontend ZIP implementation or declared ZIP dependency on this branch.** Reuse Zod, the existing session/message schemas and `downloadBlob`; keep the ZIP layer explicitly bounded. A ZIP32 **STORED** writer is sufficient for the approved `.zip` export requirement. Support STORED imports unconditionally; method-8 imports need raw-DEFLATE capability, not gzip or zlib framing.

This is research, not an implementation or verification result. The companion notes cover state/storage/attachments and the focused regression plan.

## Baseline and authority

- Inspected worktree: `E:/MyNewProjects/Temp/new-api-ui-navigation-playground-20261212`.
- Branch: `feat/ui-navigation-playground-20261212`; inspected HEAD: `4671c810d9ed35cffedd1993d4b14ac8b75b9a9f`.
- The worktree initially had no product diff. Its remote-tracking main moved during research; these findings describe the named HEAD, not later merges.
- Binding brief read in full: `E:/MyNewProjects/Temp/new-api-reset-20261212/p11-p2-brief.md` (484 lines, including its repeated rules and final approved PRD).
- Actual P3 requirement: `.trellis/tasks/12-12-ui-navigation-and-playground/prd.md:20-22`: project/multi-select ZIP, manifest plus one JSON per conversation, JSON backward import, validation, new IDs, safe grouping, no clobbering.
- Read root/worktree `AGENTS.md`, `web/AGENTS.md`, shadcn skill, frontend index/chat contract, shared thinking guides, parent task PRD/design/implementation plan. No new task/activation/script was run.
- Root `wAC:pY` owns source integration, dependencies, Git and Actions. Only research artifacts were authored.

## Existing reusable pieces — facts

All source paths below are relative to the inspected worktree.

| Reuse | Evidence / boundary |
| --- | --- |
| Existing archive record shape | `web/src/features/playground/lib/conversation/session-export.ts:31-62`: v1 JSON envelope, ISO export time, `configurationScope: 'playground'`, selected conversation metadata, all messages/versions, shared model/parameters/toggles. Removes `channel_id`. |
| Download lifecycle | `web/src/lib/download.ts:20-32`: object URL, anchor download, finally removes anchor and revokes URL. Keep this; do not create a second download abstraction. |
| Schema owner | `web/src/features/playground/lib/storage/storage-schema.ts:35-141`: config, toggles, messages, conversations, projects and index. Zod strips unknown keys; archive validation must add bounds and cross-record checks. |
| ID generation | `web/src/features/playground/lib/conversation/conversation-utils.ts:34-39`: crypto UUID with fallback. `createConversationMeta` / `createProjectMeta` also generate timestamps; import should use the ID generator and preserve source timestamps instead. |
| Current dependency set | `web/package.json`: Zod `^4.4.3`, dayjs, nanoid, ordinary browser APIs; **no** `fflate`, JSZip, zip.js, yauzl/yazl, archiver or adm-zip. `e2e/web/package.json` also has no ZIP library. |
| ZIP source search | Searches of `web/src`, `web/package.json`, `e2e/web`, and non-generated/non-dependency repo source found no ZIP encoder/decoder or Compression Streams use. Electron's packaging target is not an importable web library. |
| Parallel credential areas | Read-only searches of `new-api-account-management-ui-20261212/web` and `new-api-cpa-credentials-20261211/web` also found no reusable frontend ZIP helper/declaration. These parallel trees are not this branch's dependency contract. |

Do not import a package merely because an unrelated transitive dependency or Electron packaging tool uses it. Do not move this frontend-only feature to a new server endpoint to obtain Go's ZIP support.

## Recommended versioned file contract

Keep local-storage `STORAGE_VERSION = 1` unchanged. Use a distinct archive version (recommended `2`) and an explicit format discriminator. Do not overload the version with compression method or local-storage envelope version.

Example `manifest.json`:

```json
{
  "format": "new-api-playground",
  "version": 2,
  "exportedAt": "2026-12-12T00:00:00.000Z",
  "configurationScope": "playground",
  "attachmentPolicy": "descriptors-only",
  "projects": [
    {"id":"research","name":"Research","createdAt":1,"updatedAt":1}
  ],
  "sessions": [
    {"id":"alpha","file":"conversation-000001.json"},
    {"id":"archived","file":"conversation-000002.json"}
  ]
}
```

Each conversation file contains the existing session record shape:

- Conversation `id`, `title`, `titleCustom`, `createdAt`, `updatedAt`, optional `archived` / `projectId`.
- `messages` with every version, reasoning, sources, statuses, errors and timing metadata; no conversion to OpenAI `{role,content}` DTOs.
- `model`, `parameters` and `parameterEnabled`, with shared-configuration scope, not a claim of historical per-request settings.
- No account identity, local-storage keys, authorization, channel pin, attachment payload, URLs used as attachment bytes, or upstream credentials.

Use ordinal ASCII basenames, never conversation/project titles or imported IDs as filenames. Flat files simplify validation: only exact `manifest.json` and `conversation-[0-9]{6}.json` names are valid. This avoids Unicode filename ambiguity, Windows reserved names and zip-slip at export without lossy title sanitization. Keep user titles, names and Unicode in JSON.

`manifest.sessions` owns archive order. Require one unique ID and one unique file per entry, exact agreement with the JSON record ID, and exact equality between listed session files and actual archive files. Include referenced **real** project metadata so a new ZIP can preserve names/timestamps; the old v1 exporter did not include it. Empty project export remains disabled under the existing UI contract.

Orphaned source `projectId` values are displayed as ungrouped today (`lib/state/playground-state-utils.ts:53-66`). Apply that same grouping interpretation during export rather than binding an orphan to an unrelated project. Record any repair in the import/export result; do not infer membership from a name.

## ZIP layer under the existing-dependency constraint

Recommended smallest container boundary: a pure, separately testable ZIP32 JSON archive codec, feature-local unless another actual caller emerges. An exported codec is justified by this durable file-format/security boundary; a generic archive framework is not.

1. Export method 0 (STORED), UTF-8 JSON bytes, CRC32, matching local/central headers, one complete central directory and EOCD. ZIP need not mean compressed. This preserves the existing synchronous export/error contract and has no native compression support requirement.
2. Import parses the central directory **before** any entry expansion. Require single-disk ZIP32, bounded entry count, valid offsets/lengths, a legal end record/comment boundary and no overlapping/reused file regions. Reject ZIP64 sentinel sizes/counts, encrypted members, symlinks/non-file entries and unsupported compression. Data-descriptor archives need explicit validation against central-directory sizes; never scan arbitrary content for the next `PK` marker.
3. Reject invalid/duplicate names rather than sanitizing them: absolute/drive/UNC paths, slash/backslash, traversal, NUL/control characters, percent-encoded lookalikes and unexpected files cannot match the canonical basename allowlist. Use `Map`/`Set`, not imported names as ordinary object properties. The app never extracts to disk or follows an entry as a URL.
4. For method 8, use `new DecompressionStream('deflate-raw')` with an output reader and byte counters; catch unsupported format explicitly. Neither `'deflate'` nor `'gzip'` is the ZIP payload format. Do not read the whole expanded response with an unbounded `arrayBuffer()` and check size afterwards.
5. Verify actual expanded byte length and CRC32 against the entry, then decode with `TextDecoder('utf-8', {fatal:true})`, parse JSON and validate schemas. Raw DEFLATE supplies no ZIP checksum; native decompression is not CRC validation.
6. Cancellation/unmount/account replacement stops further read/commit work. Never fall back from a malformed ZIP to treating random bytes as legacy JSON.

A method-0 archive exported here remains importable without Compression Streams. A method-8 import on an unsupported browser gets a clear unsupported-format result, not a fabricated empty archive. Supporting all historical ZIP compression/encryption variants is outside P3.

### If root instead selects a mature ZIP dependency

`fflate` is a **new direct dependency**, not existing reuse. Public README/package/changelog/license and complete upstream `src/index.ts` were inspected. Current upstream reports `0.8.4`, MIT, TypeScript/ESM/browser exports and ZIP filters. Adding it requires root's dependency/lock integration in Actions; no install was attempted here.

Relevant pitfalls from the inspected upstream source:

- `unzip` / `unzipSync` provide pre-expansion filters with `name`, `compression`, `attrs`, `size`, `originalSize`. Enforce per-entry, aggregate and count limits there; reject duplicates before the result object overwrites them.
- Streaming `Unzip` explicitly does **not** validate ZIP footers and accepts some truncated archives. It is not a complete archive validator by itself.
- Full-buffer inflate into a supplied undersized output buffer is documented to truncate. Do not treat a fixed output allocation alone as proof of complete valid input.
- The inspected unzip implementations do not compare CRC32. Keep explicit integrity validation or select an API/library with a verified checksum option.
- `strFromU8` uses a non-fatal `TextDecoder`; use the strict native decoder at the JSON boundary.
- Async helpers return a cancellation function. `onExport: (...) => void` and the list's synchronous `try/catch` must change together if ZIP export becomes async.

Thus neither “install JSZip” nor “call unzip and parse each value” resolves the P3 contract. With no new dependency, the deliberately restricted STORED writer is smaller and more portable than a handwritten compressor.

## Proposed explicit resource ceilings

These are **recommended new archive limits**, not existing product constants. Freeze them in one codec/schema owner and cover boundaries in Actions:

| Resource | Recommended bound |
| --- | --- |
| Selected file before reading | 16 MiB, nonempty; one `.zip` or `.json` file |
| ZIP expanded total | 32 MiB, accounting for every accepted entry and actual output |
| Manifest | 256 KiB |
| Conversation JSON entry | 4 MiB UTF-8 |
| Sessions / projects / file entries | 100 / 100 / 101 |
| Per-session persisted history | Reuse `MAX_STORED_MESSAGES` and exact serialized storage-envelope limit; see preservation conflict in companion note |

Input extension/MIME is picker convenience, not validation. Detect ZIP signature/JSON shape and require the expected supported format/version. Count all archive records, including rejected extras, before inflating. Cap array dimensions (versions/sources) as well as byte size; otherwise tiny repetitive objects cause disproportionate UI work. Export bounds must fail the whole selection before `downloadBlob`, never silently omit a conversation.

## JSON validation and backwards compatibility

- Accept the actual legacy v1 shape from `session-export.ts`: `{version:1,exportedAt,configurationScope:'playground',sessions:[...]}`. Do not confuse it with `{version:1,data:...}` local storage or an array of OpenAI messages.
- Reuse the exported message/conversation/project/config/toggle schemas as bases; apply archive-only refinements rather than tightening all existing local-storage reads as a side effect.
- Parse from `unknown`; reject any invalid member for an all-or-nothing result. Check IDs unique within archive, project references, message-key uniqueness within each conversation, required version arrays and allowed enums.
- Validate timestamps as finite, safe, nonnegative milliseconds within the JavaScript date range; durations finite/nonnegative. Do not replace them with `Date.now()` while remapping IDs.
- Preserve `0`, `false` and `seed:null`. The existing fixture deliberately uses temperature 0, seed 0, penalties 0, stream false and web_search true. Do not clamp import snapshots to the parameter panel's temperature slider minimum (0.1).
- Imported source links need absolute http(s), no username/password, matching the existing upstream citation filter (`message-streaming-utils.ts:97-119`). Storage's `sourceSchema.href` is only a string and the `Source` component passes it directly to an anchor.
- Whitelist projected fields; reject or strip forbidden payload fields before any state is published. Never spread unknown parsed objects into config, a storage envelope, or an attachment cache.
- A ZIP with future archive version must fail explicitly; do not silently downgrade it to the legacy JSON path.

## External evidence consulted (read-only HTTP; no product execution)

- WHATWG Compression Standard: <https://compression.spec.whatwg.org/>; source <https://raw.githubusercontent.com/whatwg/compression/main/index.bs> — raw DEFLATE framing and unsupported-constructor exceptions.
- MDN DecompressionStream constructor: <https://developer.mozilla.org/en-US/docs/Web/API/DecompressionStream/DecompressionStream>.
- MDN compatibility data: <https://raw.githubusercontent.com/mdn/browser-compat-data/main/api/DecompressionStream.json> — `deflate-raw`: Chrome 103, Firefox 113, Safari 16.4, Bun 1.3.3; Node 20.12/21.2 branches. Feature detection remains necessary.
- MDN TextDecoder constructor: <https://developer.mozilla.org/en-US/docs/Web/API/TextDecoder/TextDecoder> — `fatal` defaults false.
- MDN Blob arrayBuffer: <https://developer.mozilla.org/en-US/docs/Web/API/Blob/arrayBuffer> — rejects asynchronously and differs from event-based FileReader.
- fflate README/API/source/changelog/license: <https://github.com/101arrowz/fflate> (upstream master at time of research, not a pinned installation).

Root/P11 resolve the remaining runtime capability check by running method-0 and method-8 archive fixtures, output-limit rejection and reader-cancellation tests in Actions on the integrated branch. This research establishes source contracts, not passing browser/codec execution.

STATUS: DONE — read-only P3 contract/dependency research
