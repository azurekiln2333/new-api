# Execution plan

- [x] Read current pi-rules; verify isolated worktree, branch and clean baseline; record user speed order and no-commit/push boundary.
- [x] Persist scoped requirements, design and curated spec context before activation.
- [x] Read `plan-concurrency-restart-precision.md` and `team6-lead-guidance.md`; restrict this tree to p41 and persist Team 5 ownership/integration gates.
- [ ] Read complete requested implementations and complete matching tests; use indexed `git grep` / `git ls-files` limited to relevant source directories for direct callers/callees. Read sensitive-line Git history before patches.
- [ ] Audit five-layer pool acquisition, wait, renew, owner release and rate-limit boundary against the shared Team 5 `node_name + boot_id` member protocol without implementing boot assignment/startup purge.
- [ ] Check WebSocket and `releaseUnlimited` only for cross-layer protocol compatibility; do not edit those owned surfaces. Record p3W code/test exports as required integration dependency.
- [ ] Add targeted behavior regressions in existing focused service/middleware test files before fixing each demonstrated p41 defect; cover node/boot ownership only via the agreed interface/fixture, never invent a competing key layout.
- [ ] Record concrete confirmed defects and distinguish already-fixed historical issues; add compact behavior regressions to existing suites before fixes.
- [ ] Repair demonstrated ownership/expiry/isolation bugs in their owning layer without cross-layer duplicate authority.
- [ ] Check tests cover miniredis and optional real Redis, cross-client grants, stable Key/group ownership, failed/expired/replayed release and queue/lease expiry as applicable.
- [ ] Update the five-layer contracts and remove contradictory obsolete admission guidance in `.trellis/spec/backend/node-coordination.md`.
- [ ] Perform source/diff review; `git diff --check`; run only bounded targeted verification via external verify.ps1 if needed. Root CI owns full integration/real Redis; report all unexecuted gates.
- [ ] Write exact file:line references, concrete findings, tests and verification state to external handoff with final `STATUS: DONE`. Keep Git uncommitted.

## Context safety

At 65–70% context, first compaction with substantive work remaining, or 60–70 tool/dialog rounds, stop at a safe code boundary and write the same handoff with `STATUS: HANDOFF_NEEDED`, exact next actions and verification status. Do not continue into a second compaction.
