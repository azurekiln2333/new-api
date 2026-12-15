# Account, proxy and CPA credential management (replace sub2api)

## Source

Research by Claude `wAC:pH` (no code changed), handed to root `wAC:pG` on 2026-12-10 at the user's request ("这些东西交付给 herdr 同工作区的 claude 让它去整合并且制定 trellis"). Full research, with every source `file:line` and the CPA live checks, is the local file `E:/MyNewProjects/Temp/new-api-account-mgmt-notes-20261210/handoff-account-mgmt.md`; read it in full before designing any child. The user explicitly asked for Trellis tasks for this work.

Secrets rule: the CPA management key was given only in the `wAC:pH` conversation. It must never appear in the repository, Trellis files, PRs, commits, CI logs or Pi briefs. Root asks the user for it when a live check needs it. The CPA deployment address is kept in the local handoff file only.

## User requirements (original order and meaning)

1. Build an account/credential management page modelled on sub2api (`D:/My2KProjects/sub2api`) that stores account information.
2. One purpose: read each account's plan quota usage in one place instead of switching between sites.
3. Pull CPA (`E:/MyNewProjects/OriginalProjects/CLIProxyAPI`) credential status into the new page. Research: no CPA plugin is needed; CPA's management API is enough.
4. An IP management page compatible with airport (Clash) subscriptions such as `D:/WindowsExt/Downloads/iKuuu_V2.yaml` (contains real node passwords: never copy it into the repo or tests; tests use synthetic data).
5. mihomo is optional: without mihomo in compose the program runs normally; yaml import, IP management and every sub2api feature that does not need mihomo work; only proxying through ss/vmess nodes is unavailable.
6. Move sub2api's whole account management into new-api (create, import/export and the rest), so sub2api is no longer needed. This is the main feature.
7. Channels can be bound to accounts.
8. CPA credential pulling is an extra feature; item 6 is the main one.
9. New features must never affect existing features.
10. UI and interaction follow current new-api (React 19 + TanStack + Base UI + Tailwind 4); port behaviour, never copy Vue code.

## Decisions already made by the user

- Account tokens are stored in new-api and new-api relays with these accounts itself (not only through CPA).
- CPA credential-to-channel binding is a real restriction, implemented with CPA credential prefixes.
- The order of work in "Children" below was approved ("好").

## Children (order approved by the user)

| # | Task | Scope | Touches relay/billing |
|---|------|-------|------|
| 1 | `12-10-account-store` | Accounts table and admin page: CRUD, batch operations, sub2api-compatible JSON import/export, encrypted credentials, plan quota display | No |
| 2 | `12-10-proxy-management` | IP/proxy page with sub2api parity, Clash yaml import, optional mihomo; accounts may select a proxy | No |
| 3 | `12-10-cpa-credentials` | CPA settings (root only, encrypted key) and a CPA source on the account page with status and 5h/7d usage | No |
| 4 | `12-10-account-pool-channel` | New account-pool channel type: bound accounts, token refresh, cooldown/failover; Claude and Codex OAuth first | Yes (read `.agents/rules/billing.md` in full) |
| 5 | `12-10-cpa-channel-binding` | CPA prefix + existing model redirect; one binding group per credential; needs `force-model-prefix` decision | Relay config only |

Children 1–3 do not touch relaying and go first. Child 4 is the largest and runs on its own after 1–3. Child 5 depends on 3 and on the user's `force-model-prefix` decision. Each child has its own `prd.md`, `design.md` and `implement.md`, its own worktree and PR.

## Hard constraints (all children)

- No effect on existing behaviour: only new tables, new endpoints, new pages and a new channel type. A channel with no bound account and no proxy pool behaves exactly as today; the program starts normally without mihomo. Each child adds regression tests for this.
- UI consistent with new-api: read `web/AGENTS.md` and the shadcn-ui skill first; reuse shared components (data table, channel edit drawer pattern, details dialog, `ConfirmDialog`, `CopyButton`, the progress bar/status styles of channel cards and the model square); seven locales through the i18n generator; light and dark; phone width.
- Backend: port logic from sub2api's Ent code to GORM; SQLite, MySQL and PostgreSQL all supported and verified for real in CI, including upgrade from the latest release; JSON through `common.*`; model/service/controller layout.
- OAuth login, token storage and the CPA key fall under AGENTS.md authentication security (OWASP ASVS): encrypted at rest, root-only read/write, masked in the UI, never logged.
- Ported files keep sub2api's LGPL-3.0 copyright notice (new-api is AGPL-3.0; LGPL code may be included).
- Every change ships with tests that fail before and pass after; frontend changes add Playwright specs under `e2e/web/tests/`; a fresh Pi session reviews each PR; merge only with all required CI green.

## Open questions (root asks the user when the child needs the answer)

- Child 4 ships Claude and Codex first. The user approved additional platforms in the queued P2 task `12-12-sub2api-pool-platforms-and-antiban`; no further platform-selection question blocks this child.
- Child 5: whether to turn on `routing.force-model-prefix` on the production CPA (it changes CPA's routing for unprefixed requests).
- Navigation is Admin → Accounts and Admin → Proxies after Channels, root only, as recorded in the implementation plan.

## Cross-child acceptance

- [ ] A sub2api export file (`DataPayload` with `proxies[]` and `accounts[]`) imports into new-api with accounts and proxies linked, and new-api can export the same format back.
- [ ] Account page shows each account's plan usage (Claude 5h/7d, Codex) without visiting other sites; CPA credentials appear as a separate source.
- [ ] Without mihomo the server starts, proxies and Clash nodes import and display, ss/vmess nodes are marked unavailable; with mihomo they are usable.
- [ ] Existing channels, relay, billing and pages behave exactly as before (regression tests in each child).
- [ ] No secret (account tokens, proxy passwords, CPA key) appears in logs, API responses to non-root users, Trellis files or PRs.
