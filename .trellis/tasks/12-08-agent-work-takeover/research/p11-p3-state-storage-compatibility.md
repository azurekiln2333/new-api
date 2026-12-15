# P11 / P3 — state, storage, configuration and attachment compatibility

## Conclusion

**Import belongs in `usePlaygroundState` as a validated append-only batch, with message writes first and the index last; it must not become a loop of `createConversation`/`updateConfig` calls.** Keep current global settings and active chat unchanged. New project/chat/message/attachment identities must not reuse imported live identities. Preserve attachment descriptors without importing their bytes.

All paths refer to `E:/MyNewProjects/Temp/new-api-ui-navigation-playground-20261212`, HEAD `4671c810d9ed35cffedd1993d4b14ac8b75b9a9f`. Recommendations are unimplemented; checks remain owned by root/P11 in Actions.

## Source/data flow read in full

### Export

1. `web/src/features/playground/components/conversations/conversation-list.tsx:137-144` wraps `onExport` in a synchronous try/catch. `:148-174` handles selected export/clear. Project menu `:263-279` selects from **all** conversations, not just visible/open group members.
2. `components/conversations/conversation-panel.tsx:43,88` passes the callback. `index.tsx:175-192` wires the real state callback to both desktop/mobile hosts.
3. `hooks/use-playground-state.ts:469-490` filters requested IDs against current conversations and resolves history in this precedence: pending unsaved messages -> active in-memory messages -> `loadConversationMessagesForExport`.
4. `lib/storage/storage.ts:594-602` reads inactive saved messages without normal display trimming/rewriting and throws on corrupted history. Missing saved history is an empty array; corrupt history is not.
5. `lib/conversation/session-export.ts:31-62` builds one current shared config snapshot, strips `channel_id`, writes the v1 JSON envelope and uses `downloadBlob`.

Preserve this precedence. Do not switch chats or flush pending writes for export; users need export as a recovery path when storage is full. If export becomes asynchronous, take immutable validated snapshots of selection/project metadata/messages/config **before** the first await, then check the owning mounted account before initiating the download. Do not resolve each chat at a different time after awaiting compression.

### Persistence and pending changes

- Local-storage prefix constants: `constants.ts:74-80`: config, toggles, conversations index, per-conversation messages; the old messages key remains migration-only.
- `storage.ts:76-86`: resolves signed-in owner at call time, returns null signed-out, removes legacy ownerless globals. Dynamic message key is `playground_conversation_messages:<conversationId>:<userId>` (`:478-480`).
- Every saved value is `{version:1,data:...}` (`:131-155`); the index contains `conversations`, `activeId`, optional `projects` (`storage-schema.ts:136-141`). No server chat/project table or archive endpoint participates in these paths.
- `hooks/use-playground-state.ts:114-120`: authoritative refs include conversations, projects, active ID, messages and a pending map.
- `:161-208` flushes pending messages then the index. Any message failure retains **all** pending arrays and leaves the durable index alone. Only a successful index write clears pending data/migration state.
- `:324-336` `persistIndex` returns early when any pending save exists. This is intentional data-loss prevention, not an import batch API.
- `:138-147` `applyActiveConversation` reads a pending array or the **normalizing display loader**.
- `:339-361` `createConversation()` reuses an existing empty active chat. It also creates current timestamps and changes activation. It cannot implement collision-safe import.
- `:498-586` project mutation helpers normalize names and use fresh timestamps for ordinary editing; deleting a project only ungroups its chats. Import should not call these repeatedly and emit intermediate indexes.
- `index.tsx:49-58` remounts `PlaygroundSession` by account ID. An old asynchronous import can still complete after unmount, so the importer needs an operation/mounted/account guard, not just component remounting.

## Critical preservation conflict: export is lossless, ordinary load is not

This must be resolved explicitly before claiming ZIP round-trip preservation.

| Behavior | Exact evidence |
| --- | --- |
| Save keeps only the last 100 messages | `storage.ts:166-171,453-454`; `MAX_STORED_MESSAGES` in `storage-schema.ts:28`. |
| Save rejects a serialized **character-length** envelope over 1 MiB | `storage.ts:142-148,469-470`; despite the `_BYTES` name it uses JS string `.length`, not UTF-8 bytes. |
| Load refuses/removes a too-large stored message value | `storage.ts:94-104`. |
| Normal display load truncates each version/reasoning at 40,000 chars, collapses repeated section snapshots and trims aggregate text to 120,000 chars | `storage-schema.ts:30-31`; `storage.ts:259-352`. |
| Normal display load persists its normalized result | `storage.ts:420-443`; merely viewing a chat can rewrite the durable history. |
| Pending normalization can flatten versions | `storage.ts:310-330` calls `finalizeMessage`; `message-streaming-utils.ts:159-187` -> `message-utils.ts:63-72` rewrites `versions` to one entry. |
| Current export deliberately bypasses the display loader | `storage.ts:593-602`; existing `__tests__/session-export.test.tsx:133-139,309-366` exports a saved inactive **40,001-character** message exactly. |

Therefore `saveConversationMessages(newId, imported)` followed by `applyActiveConversation(newId)` is not a lossless importer. Neither is testing only immediate in-memory state. A later switch/reload can delete the 40,001st character or older versions.

Smallest robust boundary for P3:

- Reject incoming histories above the supported persisted message-count/envelope budget **before** calling the ordinary saver; do not silently trim them and announce success. Measure both UTF-8 archive bytes and exact serialized storage-character envelope separately.
- Retain the already-supported 40,001-character inactive export case. For imported/provenance-marked records, use a **lossless bounded archive load path** in the hook (the existing strict export reader already reads raw schema-valid messages without rewriting) instead of the truncating normal loader. Preserve normal existing-chat loading behavior; do not broadly rewrite the old load policy in this UI slice.
- Display already bounds initial history rendering to the last 24 messages (`components/chat/playground-chat.tsx:47,86-91`) and falls back to plain escaped text for very long Markdown (`components/ai-elements/response.tsx:40,66-76`). Keep source messages intact; presentation limits must not become storage edits.
- Treat imported loading/streaming records as inert snapshots. Stabilize their UI status/stream flags without calling version-flattening helpers or inventing new historical timestamps. Complete/error messages, all version contents and supplied timings survive exactly. Cover interrupted replies explicitly.
- A destructive normalize-on-view policy is not fixed by a larger ZIP byte limit. If the implementation chooses to reject a lossy case instead, it must explain that exact rejection and cannot claim full current-export round trips.
- Export can recover live pending histories beyond the current durable limits. Do not silently trim those to make import pass; return an explicit unsupported-history result on import or obtain an approved bounded storage extension. This is distinct from the 40,001-character case, which already fits current storage.

The new archive limits in the contract note do not alter existing gateway billing multipliers or request admission. Imported parameter snapshots remain inert.

## Global configuration: preserve information, do not apply settings

Facts:

- `types.ts:148-161` defines one `PlaygroundConfig`; `types.ts:187-196` conversation metadata has no model/parameter fields.
- `use-playground-state.ts:65-69` explicitly states model and parameters remain global. `:265-293` config/toggle updates persist immediately; changing group also clears the ephemeral channel pin.
- `session-export.ts:39-54` labels the exported settings as a playground-wide snapshot, **not historical chat settings**.
- Config schema (`storage-schema.ts:35-49`) excludes `channel_id`. Existing state tests lock pin persistence/identity rules (`hooks/__tests__/use-playground-state.test.ts:185-274`).
- `hooks/use-playground-options.ts:384-426` already reconciles unauthorized/missing current model/group after catalog reads. Import must not trigger a new configuration selection; this independent existing fallback still works. Tests claiming no settings mutation must initialize valid, stable current options rather than attributing an ordinary mount-time fallback to import.

Required import behavior:

1. Do not call `updateConfig`, `resetConfig`, `saveConfig`, `updateParameterEnabled` or `saveParameterEnabled` during import or when selecting an imported chat. Do not silently choose a model/group/channel from the archive or authorize an otherwise unavailable channel/model.
2. Validate and retain the imported `model`, `parameters` and `parameterEnabled` as **inert archival provenance**, because otherwise the current conversation schema strips them at the next index save and the P3 preservation requirement is not met.
3. The minimal durable extension is an optional, explicitly named `configurationSnapshot` / import-provenance field on conversation metadata, with `scope:'playground'`, original capture/export time and typed snapshot fields. Extend `types.ts` and `conversationSchema` together; keep storage version 1 and all old records valid. Do not introduce a per-conversation runtime settings store.
4. Re-export preserves an imported snapshot and its original capture time as provenance; ordinary conversations use the current shared snapshot. Keep the scope clear per conversation file/manifest. Different imported snapshots can coexist without selecting one as global truth.
5. An explicit “apply imported settings” action would be a separate user-controlled feature and is not necessary for P3. No silent import-time setting application is justified.

Use exact values rather than UI-control normalization: exported fixture temperature/seed/penalties are `0`, stream is `false`, seed also supports `null`. Imported legacy snapshots can omit fields added later; absence is not a request to reset the current setting.

## Project grouping and ID remapping

- Source types: `PlaygroundConversation` / `PlaygroundProject` in `types.ts:187-203`.
- `groupConversationsByProject` (`lib/state/playground-state-utils.ts:49-84`) only groups chats whose project ID exists; orphan IDs render as ungrouped. Projects are ordered by creation time, empty projects remain visible.
- New ZIP must include **project metadata** for referenced groups. Same name is not same identity. Preserve original names/timestamps and generate a fresh project ID for each distinct source project; never merge into existing projects by ID/name.
- Legacy v1 export has `projectId` on each session but no project metadata. Restore equality of project membership with one fresh synthetic project per distinct legacy source `projectId`, e.g. localized `Imported project 1`, ordered by first occurrence; derive synthetic project times deterministically from member timestamps. Do not claim the missing original project name is recovered. Do not reuse an existing local `research` project merely because the incoming legacy ID is `research`.
- For new ZIP v2, reject duplicate projects, unknown references and mismatched manifest/session IDs. Orphans coming from existing local storage should be exported consistently as ungrouped, not rebound.
- Generate fresh **conversation and project IDs for every import**, not only the ones colliding today. Reimport appends a second independent copy; does not overwrite the first.
- Reserve existing IDs, IDs assigned earlier in the same batch and any occupied target dynamic-storage keys. UUID/fallback generators are not a proof against a mocked collision; regenerate with a bounded retry and fail cleanly rather than loop forever.
- Regenerate message keys and version IDs, preserving order/content/timing and within-record relationships. `PlaygroundChat` retains per-message view state by key (`playground-chat.tsx:83-109`); imported copies should not inherit another chat's source-toggle identity. Reject duplicate message keys within a conversation instead of relying on React's duplicate-key behavior.

## Attachment safety — descriptors only, fresh unavailable identity

Read complete `lib/input/playground-attachments.ts`, `hooks/use-playground-conversation.ts`, `lib/streaming/payload-builder.ts`, `components/message/playground-message-content.tsx` and existing payload-builder tests.

Existing contract:

- `types.ts:27-33`: descriptor only `{id,filename,mediaType,size}`.
- `storage-schema.ts:69-85`: <=4 descriptors/version, <=2 MiB each; unknown URL/Base64 fields stripped by Zod.
- `playground-attachments.ts:28-44`: 4 files, 2 MiB/part, 4 MiB/request history, 16 MiB transient tab budget, 30-minute idle lifetime, six allowed MIME types.
- `:103-111` account change clears all transient bytes.
- `:123-145` resolution is by **descriptor ID + account + metadata + expiry**, not by conversation ID. Reusing a live descriptor's ID/name/type/size can bind an imported message to unrelated bytes already in the same tab.
- `:147-179` removing descriptors releases their transient IDs; removing an imported descriptor with a reused ID can delete the original chat's bytes.
- `payload-builder.ts:41-65` validates all resent attachment occurrences, resolves real bytes and builds inline parts. It does not silently send text-only when a descriptor is unavailable.
- `playground-message-content.tsx:111-205` displays missing attachment recovery and supports reselection/removal.

P3 rules:

1. Export every descriptor from active/pending/saved histories through the **same** safe projection. Active/pending arrays must not bypass schema stripping; never serialize a cache entry or `resolveAttachment` output.
2. Import whitelisted descriptors only, validate six MIME types and exact finite integer size/count bounds, strip/reject `url`, `file_data`, `bytes`, provider file IDs and embedded payload fields. Do not fetch an archive URL or read any attachment file member.
3. Assign fresh archive-import namespace IDs, preserving repeated references to the same validated source descriptor within the imported batch. Never reuse current live IDs or call `retainAttachments` to “restore” metadata-only imports.
4. Imported descriptors are intentionally unavailable, even when imported into the exporting tab. Send, edit-submit and regenerate keep using the existing reselect/remove guard. Removing imported copies cannot release original media.
5. Preserve the descriptor if bytes are unavailable; dropping it silently creates an unsafe text-only replay. Label archive policy `descriptors-only` and show a concise success/reselection notice.
6. Attachment filenames are labels, not paths. Never use them for ZIP entries or localStorage keys. Disallow control characters on imported labels; preserve ordinary Unicode names.

## Recommended atomic import sequence

Prefer a typed parsed archive result returned by a single validation boundary. No mutations in the parser.

1. At file selection capture the mounted owner, operation generation and selected File. Allow one pending import; file cancel does nothing. Reset the picker value after processing so retrying the same file fires `change` again.
2. Read/validate the **entire** archive and every record under limits. No localStorage writes, project changes, chat activation, stream cancellation, draft clearing or global setting updates occur on parse failure.
3. After async work completes, check the same mounted owner/generation again. Build the append plan against **current** conversation/project refs, not render-time arrays from before the file read.
4. Flush only legitimate existing pending saves before a durable import commit. If pending data remains or a storage operation fails, report storage failure and abort import without adding new records. `persistIndex`'s early-return behavior is why it cannot be used as a success signal.
5. Synchronously write validated messages under fresh IDs, tracking only newly created keys. On any failure remove only those keys and leave the original index authoritative. Cleanup failure leaves unreachable new keys, not altered existing chats. Never delete/overwrite pre-existing dynamic keys.
6. Save one final combined index containing existing and appended metadata/projects, with the **existing active ID**. Write the index last, as the existing migration/flush code does. An index failure rolls back only the new message keys; success state is not published early.
7. Only after index success update hook refs/state together. Preserve active messages, composer text, edit state, config/toggles and current generation. Announce imported chat count. Users select the new chat explicitly.
8. Reconcile/refuse a changed durable index before commit; the current storage layer has no cross-tab transaction. Do not claim a generic multi-tab transaction from a read-then-write check or introduce a broad storage migration in this slice.

If P11 elects to activate an imported chat instead, stop the old generation **only after validation succeeds**, through the existing `index.tsx:129-159` conversation-action boundary, then activate once. Never stop a paid/live reply merely because a malformed file was selected.

## Minimal production touchpoints (recommendation, not edits)

- `lib/conversation/session-export.ts`: ZIP writer/manifest, selected-project metadata, safe session serialization.
- One feature-local archive codec/parser module: bounded container + legacy JSON validation; not a second settings/store layer.
- `types.ts` and `lib/storage/storage-schema.ts`: matching optional inert provenance/snapshot field and archive refinements.
- `lib/storage/storage.ts`: explicit strict/lossless batch persistence boundary reusing existing key/envelope behavior; preserve ordinary load/save defaults.
- `hooks/use-playground-state.ts`: append plan/commit, owner guard, project/ID mapping, lossless imported history loading.
- `components/conversations/conversation-panel.tsx`, `index.tsx`: Import action/pending/error wiring, shared Button/Input/Dialog reuse as needed. Use native hidden file input only for the file-picker capability not expressed by an existing business import component.
- `components/conversations/conversation-list.tsx`: only if export turns asynchronous; callback type/error handling must match.

No backend API, database schema, billing, permission, channel pin, normal project-delete behavior or general attachment runtime changes are required to store a validated metadata-only import.

STATUS: DONE — read-only state/storage/attachment research
