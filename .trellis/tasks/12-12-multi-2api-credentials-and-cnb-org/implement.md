# Execution — frozen slice A, canonical CNB continuation B

## A. Retained source freeze (2026-12-13)

- [x] Confirm unique product tree and HEAD `a95868acc63e652194a3be3e25452d174040b905`; retain all WIP and leave other trees untouched.
- [x] Read AGENTS, task PRD/design/implementation, relevant backend/database/security/cross-layer specs, external v1/v2 source/quota contracts, pW canonical-CNB research, complete changed source/tests and relevant upstream sources. No old session read.
- [x] Keep twelve existing added regressions in `service/account_data_test.go`; do not duplicate implementation or recreate withdrawn generic authorization seams.
- [x] Retain seven production service paths for native validation, additive quota DTO/parsers/fixed-host fetching, organization projection and existing view/usage integration.
- [x] Run `E:/ProgramFiles/go/bin/gofmt.exe -w` only on those eight Go files; `gofmt -l` empty and read-only `git diff --check` successful. No build/test/vet/wrapper/DB/CI executed by pS.
- [x] Synchronize plan with current source paths, root ownership and latest unified-account policy (ordinary create/update/import policy owned elsewhere; cleartext export/delete policy retained there).
- [x] Freeze exact file bytes/hashes and separate tests versus production externally under `E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/pS-native-quota-slice-a-20261213/`; notify `wAC:pR` for test-first commit/hosted red, then implementation. Keep snapshot immutable.
- [ ] Root validation/review/integration: focused service source/usage tests through approved wrapper, hosted full security + SQLite/MySQL/PostgreSQL + race. Record exact versions and named results before claiming green or compatibility.

### Red-before truth

The supplied baseline has no new quota DTO/parser/org symbols: quota and new projection tests first produce compile-red, not observed parser behavioral-red. CNB org/repo/endpoint validation and trimmed-email fallback have concrete baseline behavioral gaps; their expected failure must be distinguished from executed hosted evidence. pS has not run them. Existing unsupported snapshot omission already passes baseline; it is a compatibility guard, not a claimed failing regression. The root records actual run IDs/results when testing the freeze.

## B. Continue without waiting for CI

- [x] Read `cnb-canonical-registration-contracts-pW-20261212.md`, pT enrollment research, original CNB app/store/relay/sender and quota source. Preserve no-alias/top-level-ok/server-owned-port contract.
- [ ] Read complete host audit/outbox, row-locking/migration, rate-limit, registration/route and publication/engine seams needed by B; identify narrow new feature files and external integration hooks.
- [ ] Record CNB model/wire/ownership contract externally; notify root/pT/binding owner without editing their product trees.
- [ ] Add one consolidated deterministic callback regression fixture (extend an existing appropriate suite first). Root stages tests first; local Go verification remains root-owned.
- [ ] Implement dedicated canonical-CNB persistence/registration service with current-token/generation recheck, exact endpoint revision, reusable keepalive, audit rollback and bounded receipts/obligations. Do not edit `model/account.go` / `service/account_data.go` or UI.
- [ ] Provide exact canonical handler/router registration seam outside account RootAuth; shared one-line router/migration wiring is root-integrated. Keep user/SPA registration unchanged.
- [ ] Add independent IP+token shared limiter and safe parsing/SSRF transport only within B scope; no permissive fallback or alias.
- [ ] Freeze B test/source manifest separately and continue unaffected backlog while coordinator runs hosted gates.

## Validation and rollback gates

Only gofmt/source-hash/read-only-diff checks are authorized in this pane. No naked compilation/testing, wrapper slot, install, Git writes, CI cancellation or Docker cancellation. Root owns approved `env.ps1` + verify wrapper scheduling, actual three-engine/race/Redis/fresh-release migration acceptance and final independent review. Unrun gates stay explicit.

B acceptance covers canonical route only; bounded duplicate/invalid headers/body/URI/template-port negatives; constant-time current credential check and shared throttling; same-URI keepalive; changed endpoint revision; in-flight old-token rejection after rotation; ambiguous org/token rejection; atomic audit/receipt/endpoint rollback; stale probe/publication fences; secret-free errors/audits; optional relay restart replay; actual fresh/released-upgrade/startup-twice on real SQLite/MySQL/PostgreSQL. Account-pool publication and enrollment observation require their owners' integrated tests; a source-only hook is not delivered routing or enrollment.

Rollback removes only new B wiring while preserving imported/encrypted account rows and source exports. Do not withdraw frozen A files or another owner's changes to repair integration.
