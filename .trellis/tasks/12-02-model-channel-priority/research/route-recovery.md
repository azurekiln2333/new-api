# Research: Key-level routing implementation and workspace recovery audit

- Query: For task `12-02-model-channel-priority` and brief section 4, compare `main`, `feat/model-channel-priority-20261202`, the current worktree, and `D:\My2KProjects\new-api`; list concrete commits/files where Key-level routing is implemented and which workspace staged/unstaged files belong to whom.
- Scope: read-only Git object inspection. No file modification, no `checkout`/`reset`/`restore`, no commit, no push.
- Date: broken during prior attempt; audit re-run 2026-12-05.
- Repository: E:/MyNewProjects/My2KProjects/new-api (branch `feat/upstream-response-controls-20261202`, HEAD `5ce0fd506`).

## Headline conclusions

1. **Key-level routing is implemented nowhere.** No branch, commit, or worktree in any of the four sources contains a Key-level priority table, candidate enumeration, or ordered Key selection. Symbol searches for `model_channel_key_priority`, `ModelChannelKeyPriority`, `KeyPriorityOrder` return zero hits across `main`, `origin/main`, `feat/model-channel-priority-20261202`, `fix/channel-overrides-save-20261205`, and the whole `git log --all -S` history. **There is no Key-level implementation to recover.**
2. **Brief section 4 / PRD R7 and the two Key-level acceptance criteria are unimplemented.** On the task branch, candidate discovery returns channel IDs only (`model/model_channel_priority.go:334` `modelChannelPriorityCandidates(...) ([]int, error)`), and the branch contains no "saved order" Key selection in `model/`, `service/` or `middleware/`.
3. **The staged index is not the task-branch snapshot.** 99 files are staged against HEAD; 93 of them are byte-identical to `feat/model-channel-priority-20261202`, and 6 are not (all residual peer content, listed below). The prior destructive `git checkout feat/model-channel-priority-20261202 -- .` therefore overwrote 93 files that were not on that branch's content and left 6 modified files alone.
4. **Recoverable baseline: yes. Recoverable peer WIP increments: no, for the 93 overwritten files.** The committed HEAD content is intact (`5ce0fd506`), so every lost file can be restored to its committed state. The uncommitted deltas peer workers had on top of HEAD were never written to the object database (`git fsck --lost-found` yields exactly 1 unrelated dangling blob), so they cannot be reconstructed from Git.
5. **`D:\My2KProjects\new-api` is not a recovery source.** It is on `fix/channel-card-invitation-layout-20261126` at `a484445ef` with 72 dirty entries, and it does not contain `TestableModels` at all — it predates the work now on E:.

## Source-by-source comparison

| Source | Ref | HEAD | Key-level routing present |
| --- | --- | --- | --- |
| `main` (local) | `main` | `68eee7184` | No |
| `origin/main` | `origin/main` | `365f7b73a` | No |
| Task branch | `feat/model-channel-priority-20261202` | `6bb054c57` | No — channel scope only |
| Current worktree | `feat/upstream-response-controls-20261202` | `5ce0fd506` | No |
| Hotfix branch | `fix/channel-overrides-save-20261205` | `d534e447e` | No |
| D: checkout | `fix/channel-card-invitation-layout-20261126` | `a484445ef` | No |

Search evidence for Key-level routing (all empty):

```
git grep -l -E 'model_channel_key_priority|ModelChannelKeyPriority|KeyPriorityOrder' <ref> -- '*.go'
  main: 0 files; feat/model-channel-priority-20261202: 0 files
  origin/main: 0 files; fix/channel-overrides-save-20261205: 0 files
git log --all --oneline -S'model_channel_key_priority' -- '*.go'         -> no commits
git log --all --oneline -S'ModelChannelKeyPriority'                      -> no commits
```

## What the task branch actually implements (channel scope)

`feat/model-channel-priority-20261202` (17 commits over `main`) implements the channel-level half of the PRD only:

| Commit | Subject | Relevance to brief section 4 |
| --- | --- | --- |
| `138b25735` | feat(models): add model priority API contracts | Frontend DTOs, channel scope |
| `a3259ff87` | feat(channels): expose model priority management endpoints | 4 endpoints, channel scope |
| `2b33b82cc` | feat(models): add scoped channel priority editor | UI |
| `d0bada103` | feat(routing): apply model priority overrides and prune on deletion | Channel-level routing |
| `0ff648709` | feat(routing): persist scoped model channel priorities | `model_channel_priorities` table |
| `4d274566c` | test(routing): cover model priority persistence and fallback | Channel-level tests |
| `b879b50c8` | test(migration): preserve model priority scopes across upgrades | Migration probe |
| `62dcaeba9`, `04a5d0a04`, `0dca397ac`, `227dd7e50`, `6bb054c57` | fixture/gofmt/i18n repairs | none |

Relevant table shape on the branch (`model/model_channel_priority.go`): primary key `(scope_key, channel_id)` — **no Key/entry dimension**. This is exactly the limitation reported earlier: the sequence `Channel 1 Key 1 -> Channel 1 Key 2 -> Channel 2 Key 1` cannot be expressed.

### Files that would have to exist for brief section 4 (none of them exist today)

- a Key-level priority table/struct (no such file on any ref)
- candidate enumeration over `(channel, allocation)` pairs (branch only has `modelChannelPriorityCandidates` returning `[]int`)
- ordered Key selection inside `GetNextEnabledKeyFor` / `SetupContextForSelectedChannel*` (branch unchanged from HEAD in this area)
- an `int64`-keyed move planner (existing `planChannelPriorityMove` operates on `map[int]ChannelPriority` in `model/channel_priority.go:156`)

## Current workspace file attribution

Command basis: `git status --short`, `git diff --cached --name-only`, `git diff --name-only`, plus a per-file `git diff --cached --quiet 6bb054c57 -- <file>` comparison.

### Staged (index vs HEAD): 99 files, 2000 insertions / 10398 deletions

- **93 files: index content is byte-identical to `feat/model-channel-priority-20261202`.** These are the files the destructive `git checkout <branch> -- .` replaced. They belong to **no single owner**: the group mixes task-branch work (model priority files) with files a peer had modified in the worktree (e.g. `controller/channel.go`, `service/channel_capacity.go`). For every one of them, the **committed HEAD (`5ce0fd506`) version is the recoverable baseline**; the peer's uncommitted delta on top of HEAD is unrecoverable.
  - Representative losses (HEAD content absent from the index):
    - `controller/channel.go` — `KeyStatus.TestableModels *[]string` field, `channelModels := channel.GetModels()` hoist, and the per-Key `testableModels` population loop (all present at `5ce0fd506:controller/channel.go:2408,2412,2666`, absent from the index).
    - `service/channel_capacity.go` — index shows 99 deletions and 7 insertions vs HEAD.
- **6 files: index differs from the task branch.** These retain content that is not the branch snapshot (residual peer work or newer HEAD content):
  - `web/src/components/model-group-selector.tsx`
  - `web/src/components/model-group-selector/__tests__/layout.test.ts`
  - `web/src/components/model-group-selector/__tests__/sorting.test.tsx`
  - `web/src/components/model-group-selector/layout.ts`
  - `web/src/features/playground/components/input/playground-input-controls.tsx`
  - `web/src/features/playground/lib/input/input-control-utils.ts`

### Unstaged (worktree vs index): 6 files — peer work that survived

```
web/scripts/add-missing-keys.mjs
web/src/features/channels/components/__tests__/multi-key-key-scope.test.tsx
web/src/features/usage-logs/components/__tests__/mobile-card.test.tsx
web/src/features/usage-logs/components/common-log-mobile-row.tsx
web/src/features/usage-logs/errors/components/error-monitor-filter-bar.tsx
web/src/features/usage-logs/errors/index.tsx
```

These are newer peer edits written after the destructive checkout; they are intact.

### Untracked: task/research documents only

`.trellis/tasks/11-24-.../research/ci-47095824356-triage.md`, `.trellis/tasks/12-02-upstream-response-controls/research/*`, and the `12-05-*` task stubs. No source.

## Recovery options (analysis only, nothing executed)

| Goal | Path | Status |
| --- | --- | --- |
| Restore overwritten files to committed state | `git reset --mixed HEAD` then re-apply intended edits | Available; HEAD `5ce0fd506` intact |
| Recover peer uncommitted deltas in the 93 files | Git object database | **Unavailable** — never objectified |
| Recover peer deltas from another checkout | `D:\My2KProjects\new-api` | **Unavailable** — older ref, no `TestableModels` |
| Key-level routing implementation | any ref | **Does not exist**; must be written from scratch |

## Caveats / Not Found

- One stray object was created by this audit: `git write-tree` (a write to the object database, not to the index or worktree) produced tree `28c8a754922655efacf75acfbda436e277cfc1a2`. It is unreachable and harmless; it does not alter any ref, index entry or file.
- `git fsck --lost-found` reports 3 dangling commits, all from earlier `WIP on feat/upstream-response-controls-20261202` stashes captured on 2026-12-02/03, plus 1 dangling blob. None contains the overwritten deltas.
- No query plan, build, test or typecheck was run. All conclusions come from Git object reads.
- This audit did not modify, stage, commit or push anything beyond the research note itself.

## Related references

- `.trellis/tasks/12-02-model-channel-priority/prd.md` R7, and the two acceptance criteria mentioning "one stable channel-Key candidate per eligible allocation" and "With a Key-level order, the saved candidate sequence controls attempts".
- `.trellis/tasks/12-02-model-channel-priority/design.md` sections 1-4: define channel scope only; the design does not cover Key-level ordering.
- `.trellis/tasks/12-02-model-channel-priority/implement.md` section 2: ownership split has no Key-level deliverable.
