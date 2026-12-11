# Implement — account management parent (dispatch plan for root)

The children are planned: each has `prd.md`, `design.md` and `implement.md`. Root dispatches each child to a Pi as Pis free up, with the brief = `pi-rules.md` + the child's three files + the parent `prd.md` + the research file. Root does not wait for user approval. Root asks the user only for the two open decisions below, when the child reaches them.

| Order | Child | Can start | Pi |
|---|---|---|---|
| 1 | `12-10-account-store` | in progress; `feat/account-store-20261211` | p2, coordinated by `wAC:pJ` |
| 2 | `12-10-proxy-management` | now, branch on child 1 until it merges | `wAC:pS`, coordinated by `wAC:pR` |
| 3 | `12-10-cpa-credentials` | backend steps 1–4 now; frontend after child 1 merges | `wAC:pT`, coordinated by `wAC:pR` |
| 4 | `12-10-account-pool-channel` | steps 1–3 now; wiring after child 1 merges | `wAC:pW`, coordinated by `wAC:pR` |
| 5 | `12-10-cpa-channel-binding` | after child 3 merges | `wAC:pT`, coordinated by `wAC:pR` |

Merge order: child 1 → 2 → 3 → 4 → 5. Each merge triggers a release. Batch merges when several are green.

Shared contract owned by child 1: `common/secret_box.go` (`SealSecret`/`OpenSecret`, requires stable `CRYPTO_SECRET`). Children 2–5 and `12-10-site-model-moderation` import it and never re-implement it.

Open decisions (ask the user once, when reached; work continues meanwhile):
- Child 4: platforms beyond Claude and Codex (default: none).
- Child 5: turning on `routing.force-model-prefix` on production CPA (binding works without it, but exclusivity does not).

Navigation (default, no question needed): Admin → Accounts and Admin → Proxies, root only, after Channels.

Production precondition: the server must have a stable `CRYPTO_SECRET` (or `SESSION_SECRET`) set before accounts are created. Root checks the deployment env and tells the user if it is missing.

## Dispatch checkpoint — 2026-12-11

- User assigned children 2–5 to root `wAC:pR`; child 1 and R42 remain owned by root `wAC:pJ`. R45 moved to `wAC:pX`: report only, no product edits. After R45, pX reviews this line's PRs in fresh sessions.
- Dedicated worktrees: `E:/MyNewProjects/Temp/new-api-proxy-management-20261211`, `new-api-cpa-credentials-20261211`, and `new-api-account-pool-20261211` under the same Temp directory. They started from child 1's branch at `8a72f842d`. Integrate the committed secret-box dependency when pJ releases its exact SHA; until then write independent tests and implementation. Never copy p2's uncommitted files.
- Full briefs and preserved recovery sessions are outside the repository in `E:/MyNewProjects/Temp/new-api-account-root-20261211/`. Every brief includes pi-rules, parent requirements, child requirements/design/steps, and the research handoff.
- Root owns Git writes, PRs, Actions, merge and release. Open each PR with its tests commit so Actions records the failing baseline before pushing implementation; feature-branch pushes alone do not trigger the existing CI workflow.
- All product commands and verification run in GitHub Actions. New database tests must exercise real SQLite, MySQL and PostgreSQL, including released-schema upgrade and repeated migration. New UI specs explicitly cover desktop/375px and both themes.
- Keep a herdr status wait active for each Pi. On wait return/timeout inspect all owned panes; handle idle, blocked, done, unknown, missing panes or upstream errors within five minutes. Preserve session and WIP before resets; restore sol/max and the complete brief.
- Report to `wAC:pN` only when a PR merges, a release finishes, a user decision is needed, or a task has been blocked for over one hour; use one line with the outcome and PR/run ID.
- Account-pool capacity must consume pJ's R42 shared Redis lease contract. It must not restore the old database drain gate or introduce another admission counter.
