# Navigation and Playground archive boundary

The approved parent takeover task owns integration. This existing child covers
S1–S3 and P1–P4 from its PRD. N1 is implemented by p18 in PR #114; its acceptance
remains part of the parent integration review, not a waiver or a second edit here.

Reuse the current sidebar-module parser, ConversationPanel/List, shared buttons,
Tooltip, project dialog and conversation state. Keep existing direct routes and
retired-setting compatibility. No backend, authentication or billing change.

ZIP v2 contains one manifest and exactly its uniquely referenced conversation
JSON files. Names are flat generated basenames. ZIP32 accepts STORED and bounded
raw DEFLATE when the browser supports it. Local and central metadata must agree;
unsupported flags including data descriptors are rejected. Each entry is at most
4 MiB, expanded total at most 32 MiB, and the complete file including ZIP metadata
at most 16 MiB, shared with the import input ceiling. CRC and UTF-8 are validated.

Import parses before mutating, assigns fresh IDs, writes messages before a single
combined index and rolls new message keys back on failure. Capture mounted
operation generation, user and session before asynchronous reads. Owner/session
changes, replacement operations or unmount cancel without writes or notifications.
Flush existing pending saves successfully before committing the append.

Imported conversations have an optional typed configurationSnapshot containing
inert model/parameter provenance and export time. Storage version 1 remains valid
for old records. Runtime global configuration and active chat stay unchanged.
Imported records load through the existing strict lossless history reader and save
without the normal 100-message trimming path. An initial import exceeding 100
messages or the existing serialized 1 MiB storage envelope fails as a whole.
Accepted versions, source lists, long text and aggregate history remain intact
through selection, reload, subsequent saves and re-export. Normal existing chats
retain their established loader and save policy. Pending archive replies become
inert completed snapshots; unsafe citation URLs are excluded.

New copy is authored directly in all seven locale files. Existing translation
generator edits are removed after preserving their exact patch outside the tree.
