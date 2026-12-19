# Chat message layout contract

## Ownership and behavior
- `PlaygroundChat` owns the centered reading column and uses `Conversation` / `StickToBottom.Content` for scrolling. The actual scroll viewport is the outer Content node, not its inner `className` node; `scrollClassName` targets the viewport.
- `getMessageAlignmentClass` positions a message content column within a parent flex column. Default user bubbles sit at the right; text inside remains left aligned. Preserve the explicitly selected left layout.
- Bound every content child that can acquire intrinsic width, including the message bubble, reasoning and raw-code display. A max-width on the outer reading column alone does not constrain auto-sized descendants under `items-start`.
- Long prose, links and inline code must wrap without clipping. Fenced code keeps its whitespace and scrolls within its existing CodeBlock/CodeMirror viewport. Do not disable wrapping for all `code` descendants to preserve fenced code.
- Do not add page-level overflow clipping as a substitute for bounding the content.

## Regression checks
Use the real `PlaygroundChat` and a browser with compiled current CSS. Feed incremental content through mounted React components; measure both streaming and completed/remounted states at 390px and 1440px.

Check document and actual conversation viewport `scrollWidth <= clientWidth`, message bounds within the reading column, user bubble right-edge alignment, and computed left text alignment. Check long URLs, inline code, unclosed/closed fences and reasoning. Wide fenced code must have a usable independent horizontal scroll range.

jsdom class assertions can protect a deliberate layout contract, but cannot prove browser geometry. A static HTML snapshot of completed content does not exercise the live path. Negative controls should use temporary source overrides or fixtures, never reset a shared checkout.

## Review mistakes to avoid
- `cn` uses `tailwind-merge`: inspect the final DOM/classes before reasoning about competing utility specificity. The overridden user `max-w-[80%]` class may already have been removed before CSS applies.
- The stream fade span is inline and its animation only changes opacity. Do not claim it changes width without an observed reproduction.
- A user's live-only observation does not prove every overflow is streaming-only. Record which fixtures fail in live, final and restored states separately.

## Project navigation and saved state

`ConversationPanel` owns the single New project control above New chat and reuses
`ProjectNameDialog`. Creating a project persists the project record without
creating a placeholder conversation or switching the active chat.
`groupConversationsByProject` includes each saved project in created-time order,
even when its open-conversation list is empty. `ConversationList` must render
those groups alongside the no-chats message rather than returning before them.
Rename/delete/move/archive behavior and existing message history stay attached to
their original identities. The existing conversation-list, playground-state and
conversation-storage suites cover keyboard/create/cancel, empty-project reload,
moving chats, preserved history and absence of dummy chats.

`switchConversation(activeConversationId)` is a no-op and does not retry failed
storage writes. A storage-recovery regression must retain the quota warning and
unchanged durable index for that no-op, then switch to a distinct saved/in-memory
conversation to trigger a real flush. Switching back and remounting must preserve
the original messages, project and active conversation ID.

Accessible-name assertions must match the actual composition: adjacent project
name/count spans currently yield `Research0`, not `Research 0`. Keep exact names
and counts rather than broad regexes. In jsdom, the shared test setup supplies
`HTMLElement.prototype.getAnimations = () => []` only if absent, so Base UI can
inspect active animations without unhandled timer errors. Do not add another
suite-local shim for the same missing API or replace a real implementation.

## Temporary Playground attachments

### 1. Scope / Trigger

Applies to attachment input, stored conversations and every send/edit/regenerate
path. Shared `PromptInput` remains the picker/drop/paste owner; feature code adds
the Playground byte-store and payload contract.

### 2. Signatures

`POST /pg/chat/completions` retains existing config/messages. Text-only content
stays a string. Mixed content carries text and either
`{type:"image_url",image_url:{url:"data:<MIME>;base64,..."}}` or
`{type:"file",file:{filename,file_data:"data:<MIME>;base64,..."}}`.
There is no new upload endpoint or provider file-token API.

### 3. Contracts

Allowed MIME types are `image/png`, `image/jpeg`, `image/webp`, `image/gif`,
`application/pdf` and `text/plain`. Count actual resent history occurrences:
at most four parts, 2 MiB decoded per part and 4 MiB decoded total per request.
The server independently validates inline content before relay initialization.
Client MIME declarations do not prove valid media; server signatures/text/Base64
validation remains authoritative.

Attachment bytes live only in an account-scoped tab store, at most 16 MiB with a
30-minute idle lifetime. Local storage holds descriptors only. Reload, expiry or
owner replacement may leave descriptors whose bytes are unavailable; send, edit
and regenerate must stop with reselect/remove recovery. Removing conversations
releases references without dropping bytes still referenced by another message.

Conversions/submissions capture account, conversation and draft identity. A late
result must not insert into a replacement identity. Rejected async submissions
preserve text/previews/attachments and restart draft availability; pending work
disables conflicting mutation. Accepted submission clears only the unchanged
submitted draft. Read the named input's value when comparing: disabled controls
are omitted from `FormData`. Every object URL is released on removal/unmount.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Unsupported MIME, malformed inline data or exceeded decoded budgets | Reject before dispatch; keep recoverable draft |
| Missing/expired bytes in any resent historical message | Block request and offer reselect/remove |
| Replaced account/conversation during conversion | Discard late result; preserve current draft |
| Network/conversion/send rejects or returns false | Keep submitted draft and previews |
| Successful send with later user edits | Preserve the later edits |
| Reloaded descriptor | No Base64 in persistence and no silent text-only replay |

### 5. Good / Base / Bad Cases

Good: four small historical/current occurrences become exact inline parts and
remain within both budgets. Base: text-only chat retains its original string DTO.
Bad: count only new files, persist Base64, or silently omit missing attachments.

### 6. Tests Required

Existing payload-builder tests cover DTOs, full-history occurrences/bytes,
descriptor-only serialization, owner boundaries, TTL and tab capacity. The
focused attachment UI suite exercises real picker/drop/paste, previews, pending
controls, failed-submit retention, reselect/remove and actual edit/regeneration.
FileReader mocks must dispatch the actual `load`/`error` events consumed by
`addEventListener`; calling an unused `onload` property leaves conversion pending
and can make no-submit assertions vacuous. Before advancing pending-submit idle
time, await a barrier resolved by the actual submit callback. Preserve exact
expiry boundaries before, during and after rejected submission.
Run existing Playground and shared composer callers plus the server
`TestPlaygroundAttachmentAdmission` suite on the same integrated source.

### 7. Wrong vs Correct

Wrong: clear a draft before awaiting submit or reconstruct missing bytes from a
descriptor. Correct: commit clearing only after accepted submission and require
explicit reselection when transient bytes are gone.

## Playground archive import and durable history

### 1. Scope / Trigger

Applies to project/multi-chat export, ZIP or legacy JSON import, and subsequent
loading, editing, streaming and saving of an imported conversation.

### 2. Signatures

`parseSessionArchive(bytes)` returns validated archive sessions and projects.
`importConversations(file)` returns `ok`, `cancelled`, or a typed error. ZIP v2
uses format `new-api-playground`, one manifest and unique conversation files;
legacy version 1 JSON remains accepted. The later P3 requirement in
`12-12-ui-navigation-and-playground` and merged PR #139 supersede the old
`12-05-playground-session-export` single-JSON container wording. Keep ZIP exports
and ZIP/legacy-JSON import compatibility; archived sessions remain part of whole-
project export while multi-selection includes only the explicitly selected IDs.

### 3. Contracts

Bound complete input/output ZIP bytes including headers to 16 MiB, each expanded
entry to 4 MiB, and expanded total to 32 MiB. Local and central names, flags,
method, CRC and sizes agree; reject data descriptors, unreferenced members and
duplicate references. The archive stores model/parameter provenance without
applying it to the active global Playground settings.

Capture user, session, mounted state and operation generation before async reads.
Owner/session replacement, including change-away-and-back, cancels late work.
Flush prior pending saves, generate fresh identities, write message keys first
and publish the merged index last. Roll back the new keys when publication fails.

Reject an initial history above 100 messages or its 1 MiB serialized envelope as
a whole. Accepted versions, sources and long text survive normal selection,
reload, later saves and re-export. Imported interrupted replies still use the
existing pending-to-complete recovery without trimming retained versions.

### 4. Validation & Error Matrix

| Condition | Result |
| --- | --- |
| Oversized ZIP metadata/output or expanded history | Reject; no partial import |
| Header disagreement, descriptor or extra member | Invalid archive |
| User/session/generation changes while reading | Cancel without writes or toast |
| Existing save or final index persistence fails | Preserve old index; roll back new keys |
| Accepted imported history reloads | Preserve content and finalize interrupted replies |

### 5. Good / Base / Bad Cases

Good: 51 versions and long text round-trip unchanged within the envelope. Base:
old ordinary chats retain their existing storage policy. Bad: accept an archive
and silently truncate it later through the ordinary 40k/120k loader.

### 6. Tests Required

Archive and session-export suites assert header/size/member rejection, delayed
owner cancellation, storage rollback, long history, re-export and later stream
recovery. Browser acceptance uses real ZIP downloads/import and reload. jsdom
File fixtures use FileReader to supply only the missing `arrayBuffer` boundary.

### 7. Wrong vs Correct

Wrong: validate only expanded payload bytes, or check the current owner only
before awaiting file reads. Correct: bound the completed archive and revalidate
the captured identity after each asynchronous boundary before any mutation.
