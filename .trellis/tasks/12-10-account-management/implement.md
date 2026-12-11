# Implement — account management parent (dispatch plan for root)

The children are planned: each has `prd.md`, `design.md` and `implement.md`. Root dispatches each child to a Pi as Pis free up, with the brief = `pi-rules.md` + the child's three files + the parent `prd.md` + the research file. Root does not wait for user approval. Root asks the user only for the two open decisions below, when the child reaches them.

| Order | Child | Can start | Pi |
|---|---|---|---|
| 1 | `12-10-account-store` | now | first free Pi |
| 2 | `12-10-proxy-management` | now, branch on child 1 until it merges | second free Pi |
| 3 | `12-10-cpa-credentials` | backend now (on child 1 branch), frontend after child 1 merges | third free Pi |
| 4 | `12-10-account-pool-channel` | steps 1–3 after child 1's model exists; wiring after child 1 merges | fourth free Pi |
| 5 | `12-10-cpa-channel-binding` | after child 3 merges | the Pi that finished child 3 |

Merge order: child 1 → 2 → 3 → 4 → 5. Each merge triggers a release. Batch merges when several are green.

Shared contract owned by child 1: `common/secret_box.go` (`SealSecret`/`OpenSecret`, requires stable `CRYPTO_SECRET`). Children 2–5 and `12-10-site-model-moderation` import it and never re-implement it.

Open decisions (ask the user once, when reached; work continues meanwhile):
- Child 4: platforms beyond Claude and Codex (default: none).
- Child 5: turning on `routing.force-model-prefix` on production CPA (binding works without it, but exclusivity does not).

Navigation (default, no question needed): Admin → Accounts and Admin → Proxies, root only, after Channels.

Production precondition: the server must have a stable `CRYPTO_SECRET` (or `SESSION_SECRET`) set before accounts are created. Root checks the deployment env and tells the user if it is missing.
