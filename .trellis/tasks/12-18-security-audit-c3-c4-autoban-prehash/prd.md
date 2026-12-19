# C3 auto-ban + C4 pre-hash

## Requirement
Part C of `.trellis/tasks/12-12-security-audit/prd.md`:
- C3: per-user suspicion score accumulates confirmed violations within a window; auto-ban default off; threshold/window configurable; ban writes an audit record and notifies by email; unban is root only, requires step-up re-authentication, and is audited; ban/unban effective across nodes.
- C4: a message confirmed violating blocks the same content synchronously with no AI call; only self-contained violations above a minimum rune length, or root-confirmed content, enter the global list; contextual fragments go to session/suspicion only; a benign acknowledgment such as "继续" never enters the global list; single delete and clear-all need re-authentication and write audit; effective across nodes.
- Guardrail (prd line 84): contextual/multi-turn violations must never add benign standalone messages to the global synchronous pre-hash blocklist.

## Acceptance
1. Auto-ban is off by default; a confirmed review verdict that rejected the request increments the user's score; reaching the threshold within the window bans the account.
2. An administrator account is never auto-banned; a banned account is never banned twice.
3. A banned account is rejected by the auth middleware on the next request and after an unban is restored; unban is root-only with a `audit.unban` one-time proof bound to the user id and writes an audit record.
4. A message on the global list blocks synchronously at ingress before any site-model review call; a reformatted repeat of the same message is still blocked; "继续" is never blocked.
5. Contextual or short confirmed messages never enter the global list automatically; root can confirm one explicitly.
6. Delete/clear require step-up and write audit records; the next request on any node sees the change.
7. `GET /api/security-audit/risk-control` returns the `RiskControlRuntime` contract the security center renders.

## Status
Implemented; targeted Go tests cover the invariants in `model/security_audit_risk_test.go`, `service/audit_risk_test.go`, `relay/requestplugin/requestplugin_test.go` (`TestPrehashBlocksBeforeReviewWithoutAICall`).
