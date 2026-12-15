# Notice frontend host integration — independent review (file:line only)

Reviewer: Pi (queue 2)
Tree: `E:/MyNewProjects/Temp/new-api-notices-read-like-20261212` (read-only, no edits)
Scope: the six authorized paths only.

Baseline hashes before this review round are preserved under
`.trellis/tasks/12-08-agent-work-takeover/research/notice-frontend-integration-before/`:

| path | before | now |
| --- | --- | --- |
| `web/src/features/announcements/notice-panel.tsx` | `AA73694E…` | `D1AD2417…` |
| `web/src/features/announcements/use-notice-stats.ts` | `615C8015…` | `094B981F…` |
| `web/src/hooks/use-notifications.ts` | `AB648DA4…` | `11869F14…` |
| `web/src/components/notification-popover.tsx` | `D3F9A72D…` | `B56BFD1E…` |
| `web/src/features/announcements/__tests__/notice-panel.test.tsx` | `06FEC866…` | `A3173FEB…` |
| `e2e/web/tests/notice-interactions.spec.ts` | `539CE7F3…` | `33196994…` |

## Verified correct (no action)

- **A→B hash recovery is real, not cosmetic.** `notice-panel.tsx:99-105` passes
  `(await refetchNotice()).trim() === props.notice` as `refreshRevision`;
  `use-notice-stats.ts:275-291` refreshes the body **first** and returns early
  when it changed, so the keyed `NoticeRevision` (`notice-panel.tsx:71`,
  `key={notice}`) remounts and queries B instead of re-querying A. The
  comparison operand is already trimmed at `notice-panel.tsx:47`, so both sides
  use the same ECMAScript-trim normalization the backend hashes.
- **Refetch plumbing is correct.** `notification-popover.tsx:289` uses
  `useNoticeContent(false)` (no extra mount fetch,
  `use-notifications.ts:62-70` keeps the original `['notice']` key,
  `staleTime` and `enabled` semantics for the only other consumers,
  `app-header.tsx:136` / `public-header.tsx:310` unchanged) and unwraps
  `result.data?.data` (`notification-popover.tsx:360-363`), which is the
  `getNotice()` payload shape — not the axios envelope.
- **Failure/retry does not leave a permanently busy bar.** `retrying` is
  `refresh.isPending` (`use-notice-stats.ts:311`), the Retry button is disabled
  only while retrying (`notice-panel.tsx:223`), and a rejected body refetch
  routes to `onError` → `handleServerError` (`use-notice-stats.ts:292-297`).
  `pending` includes `refresh.isPending` (`:303`) so `aria-busy` is truthful.
- **Timeline is byte-preserved.** `:380-470` `AnnouncementsContent` is untouched;
  only the Notice body swapped (`:355-367`). `Bell`, `Megaphone`, `ScrollArea`,
  `Separator`, `RichContent`, `EmptyState`, `TFunction`,
  `formatDateTimeObject` all remain used, so no dead imports.
- **A→B write safety.** All writes stay keyed to the new hash because
  `onMutate`/`onSuccess`/`onError` resolve the key from
  `operation.noticeHash` (`use-notice-stats.ts:160-230`); the stale A write
  cannot land because `submit` requires
  `client.getQueryData(queryKey)?.notice_hash === noticeHash` (`:236-241`).
- **i18n complete.** All nine new keys (`Failed to mark notice as read`,
  `Failed to update notice like`, `Like notice`, `Notice activity`,
  `Notice activity is unavailable`, `Notice content`, `Notice read`,
  `Retry marking as read`, `Unlike notice`) exist in all seven locales
  (`en`, `fr`, `ja`, `ru`, `vi`, `zh-TW`, `zh`); `noticePanel` text uses
  `t()` only.
- **Deleted `['wrong revision', …]` case is covered elsewhere.**
  `notice-panel.test.tsx:645-760` now drives the real mismatch: cached body A
  hashed, server returns B's hash, `validateNoticeStats`
  (`notice-stats.ts:49-50`) rejects it and the panel shows
  `Notice activity is unavailable`. Removing the duplicate named case is
  correct consolidation, not lost coverage.

## Real defects found

### D1 — `e2e/web/tests/notice-interactions.spec.ts:185-188` creates an admin option row that never existed

```ts
const originalTheme = options.data?.find((option) => option.key === 'ThemeSettings') ?? {
  key: 'ThemeSettings',
  value: '',
}
```

`ThemeSettings` is deliberately **not** seeded by `model.InitOptionMap`
(`model/option.go:49-229` contains no `OptionMap["ThemeSettings"]`), and
`model/option.go:410` defines it only as a validation key. `/api/option/`
therefore omits it (`controller/option.go:88` reads `common.OptionMap`), so on a
fresh site the fallback object is taken, and the `finally` at `:431-436` PUTs
`{key:"ThemeSettings", value:""}` — **inserting a persisted row** and then
asserting it equals the fallback. Empty value is behaviourally inert
(`validateThemeSettings`, `model/option.go:416-418`), so the assertion passes,
but the test mutates administrator state it did not find. This is the only
restore in the file that can create rather than restore.

Fix (narrow): keep the sentinel out of the restore list.

```ts
const storedTheme = options.data?.find((option) => option.key === 'ThemeSettings')
const themeModeValue = JSON.stringify({ ...(storedTheme ? JSON.parse(storedTheme.value || '{}') : {}), mode: theme })
// batch write uses { key: 'ThemeSettings', value: themeModeValue }
// finally: options: storedTheme ? [original, storedTheme] : [original]
//          restore assertion: only assert entries that were read back
```

### D2 — `e2e/web/tests/notice-interactions.spec.ts:174-175` registers four permanently skipped tests

`for (const theme of ['light','dark'])` × `for (const width of [1440,375])`
inside `test.skip(…)` produces four skipped cases. `playwright.config.ts:7-8`
uses `fullyParallel: false` / `workers: 1`, so these do not race, but the
Notice browser gate is now four skips rather than one. The handoff requires the
skip to stay until the backend lands, so keep it — just be aware the unskip
diff is 4 cases, and the report evidence must say "0 executed" until then.

### D3 — `web/src/features/announcements/__tests__/announcement-surfaces.test.tsx:88-172` duplicates two scenarios already in `announcements-panel.test.tsx`

- `:109` "a failed stats response preserves announcement content…" overlaps
  `announcements-panel.test.tsx:314` (`'failure'` branch of
  `test.each(['anonymous','failure','pending'])`).
- `:147` "notification trigger, tabs and independent detail button…" overlaps
  the trigger/tab/detail assertions already in
  `announcements-panel.test.tsx:274-292`.

The two *new* behaviours (`:88` delayed batch snapshot, `:122` Space-vs-Enter
sibling keyboard isolation) justify a file, but per `AGENTS.md` test-quality
rules the duplicated cases should be dropped from the new file and kept in
`announcements-panel.test.tsx`.

## Not defects (checked and cleared)

- `originalTheme` key-order/whitespace round-trip: the restore writes the
  original string verbatim; the modified value is a separate object at `:220`,
  so `toEqual(option)` cannot fail on re-serialization.
- `page.on('request')` + `request.postDataJSON()` (`:203-211`): the filter
  excludes GET, so the body-less stats request is never parsed.
- `hashNotice` browser fallback (`notice-stats.ts:33-42`): matches the existing
  `password-encryption.ts:153` `node-forge` path and is a real dependency.
- `notice-panel.tsx:224` `disabled={activity.retrying}` while `hashFailed`: the
  hash-retry path has no hash, so `refresh.isPending` is false and the button
  stays enabled.

## Execution status

No test, build, lint or browser run performed here. D1 has no effect while the
block stays `test.skip`; fix it before unskipping. D3 is source-only.
