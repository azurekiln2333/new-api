# Notice frontend host integration — p1G

## Authorized boundary (2026-12-13)

Active task: `.trellis/tasks/12-08-agent-work-takeover`. Sole product tree: `E:/MyNewProjects/Temp/new-api-notices-read-like-20261212`.

The approved gap is the unmounted existing NoticePanel and retrying statistics for cached body A after the server has published revision B. Preserve strict revision/hash validation, every Timeline numeric-ID/read-on-open behavior, notification local mark-on-open state/storage, and the existing Close action. Backend endpoints/storage and M2c settings are assigned separately.

Expected edits:
- `web/src/components/notification-popover.tsx`: replace only the obsolete Notice tab body with the existing NoticePanel; keep its activity bar outside body scrolling and above Close.
- `web/src/hooks/use-notifications.ts`: export/reuse the existing Notice content query and its refetchNotice action, retaining the exact request/cache/unread behavior for existing consumers. A disabled host observer exposes this action without an additional mount fetch; no header/caller edits.
- `web/src/features/announcements/notice-panel.tsx` and `use-notice-stats.ts`: retry refreshes the authoritative Notice body before retrying same-revision stats. When the body changed, let the host propagate B and the keyed panel re-hash/re-query B instead of querying A again. Existing HTTP adapter, hash rejection, session guards, independent mutations and rollback stay intact.
- Extend the same `notice-panel.test.tsx` with the actual NotificationPopover + useNotifications host and real SHA-256 at the crypto boundary, including a deferred/failed content fetch. Stats stay B throughout; no mocked switch back to A.
- Extend only the existing Notice block in `notice-interactions.spec.ts` to 1440/375 × light/dark with real API fixtures, cached A → published B → Retry/body B, independent like/read, close/reopen/reload, fresh revision, pinned/bounded controls and screenshots. Keep its explicit skip until the separately owned backend is ready; preserve active Timeline cases byte-for-byte.

No Git, wrapper, tests, builds, formatter, install or browser execution in this continuation. Source-only review and authored regression coverage are not execution green. Preserve all previously frozen adapter/locales/Timeline/overview/settings source. New UI text is unnecessary; reuse shipped translated keys/components.

## Validation / delivery

1. Capture pre-edit hashes and non-Git source snapshots.
2. Add regressions before production edits; record their exact expected red reason.
3. Implement only the six authorized product/test paths.
4. Independently source-review identity/revision recovery, mounted host lifecycle and browser fixture preservation.
5. Deliver exact non-Git unified diff, hashes and remaining backend/E2E execution gates to wAC:pJ immediately; then continue the browser preservation-matrix audit.

STATUS: IN PROGRESS
