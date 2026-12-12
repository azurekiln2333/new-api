# Bounded sensitive-action verification

## 1. Scope / trigger

Apply to administrator step-up verification, shared authentication refresh and
password/2FA, Passkey or OAuth proof responses. Cross-node log database latency
must not leave the console waiting indefinitely or bypass audit persistence.

## 2. Entry points

`writeSecurityProof`, the existing durable management audit outbox, frontend
`withAuthRequestDeadline`, shared refresh ownership, and secure-verification API
requests form the boundary. The verification dialog uses the existing loading,
failure and retry states.

## 3. Contracts

All proof response sinks persist the audit before returning a usable proof.
Use the existing outbox and its bounded direct fallback; if both fail, return no
proof. Each audit phase is bounded separately, so this is not a single 10-second
whole-request guarantee. Recheck request cancellation before proof delivery.
Never log passwords, factor codes, proof tokens or usable credentials.

Frontend network/coordination waits have a 30-second bound and caller cancellation.
A caller abandoning a shared refresh stops only its own wait. The refresh owner
has its own deadline, aborts its HTTP/browser-lock operation, and rejects stale
results after abort or authentication epoch change. A timeout is a failure, not
verification success. Requirements loading releases its retry guard in finally.

Refresh before consuming a one-use verification credential. Credential-consuming
verification POSTs must not be replayed after a 401. Preserve target/action/session
binding, single use, expiry, authorization and revocation rules.

## 4. Validation and error matrix

| Condition | Required result |
| --- | --- |
| Remote log store is unavailable, outbox write succeeds | Durable audit permits proof response |
| Outbox and bounded direct audit fallback both fail | No proof returned |
| Request cancelled before proof response | No proof returned |
| One of two shared-refresh callers cancels | Other caller may still finish |
| Owner refresh times out or epoch changes | Late response cannot change auth state |
| Verification returns 401 | Do not replay consumed credentials |

## 5. Good / base / bad cases

Good: queue the audit durably and return proof after its persistence. Base: an
ordinary request completes under the existing permission checks. Bad: remove
audit requirements to hide a slow remote store, or resolve timeout as success.

## 6. Required regressions

Extend the existing administrator verification/enrollment suites and frontend
verification-api, verification-flow, step-up-verification and shared-auth suites.
Cover durable audit with independent log storage, double persistence failure,
redaction, cancellation/late results, blocked browser locks, shared waiters and no
duplicate dispatch. Run affected backend contracts with real SQLite, MySQL and
PostgreSQL and retain the existing audit delivery/ClickHouse coverage.
Source review is not measured production latency or security compliance.

## 7. Wrong vs correct

Wrong: pass one caller's cancellation directly to a shared refresh owner, or use
the generic 401 replay path for a single-use factor. Correct: separate owner and
waiter lifetimes and explicitly mark non-replayable requests before dispatch.

## Root restoration of a soft-deleted account (R54)

### 1. Scope / Trigger

Administrative restoration of a soft-deleted account. This operation restores account visibility, not prior authentication sessions or API credentials.

### 2. Signatures

- Existing `POST /api/user/manage`: `{ "id": positiveUserId, "action": "restore" }`.
- Existing `POST /api/verify`: scope `admin.user.restore`, context exactly `{ "user_id": positiveUserId }`, factor selected by current shared verification policy.
- `model.RestoreUserForSession(ctx, authorization, targetID, audit) (*User, error)` owns the SQL transaction. A non-nil user denotes committed SQL even if post-commit Redis publication returns an error.

### 3. Contracts

- The mixed management route remains AdminAuth. Restore adds an action-specific Root/browser check before target lookup; global RootAuth would incorrectly remove routine administrator access to other actions.
- Proof is bound to current actor/session/AuthVersion, exact action/target, single use and existing one-minute TTL. PAT and legacy bearer callers cannot restore or acquire this proof.
- Transaction revalidates live actor identity and Root role, locks a soft-deleted lower-privilege target, increments AuthVersion, deletes retained PATs, disables retained API tokens, revokes sessions, clears legacy bearer, clears DeletedAt, and enqueues actor-owned secret-free audit atomically.
- Preserve every unrelated user field and configured status. Restoring a disabled account does not enable it.
- Redis uses pre-write fail-closed user-version/token-generation fences plus post-commit token invalidation BEFORE restored-user publication. SQL rollback does not promise rollback of Redis fences.
- Proof consumption remains committed on a failed business transaction. Post-commit cache failure does not erase the committed restoration/audit or produce duplicate success events.

### 4. Validation / Error Matrix

| Condition | Contract |
| --- | --- |
| Non-Root, PAT/legacy or self target | Reject before target read; no target details |
| Missing/wrong/expired/replayed/context/session proof | Existing shared proof error contract |
| Active target | Existing 200 success:false / Invalid parameters |
| Nonexistent target | Existing 200 success:false / User does not exist |
| Root/equal-or-higher target | Reject; no restoration |
| Actor authorization changes after proof | Transaction rejects |
| User/PAT/API/session/outbox write fails | SQL rollback, no success restore audit, proof remains consumed |
| Credential-fence failure | Fail closed before restoration SQL commit |
| Post-commit cache error | Report failure without claiming SQL rollback; durable success audit remains |

### 5. Good / Base / Bad Cases

Good: Root gets a fresh proof for target2, restores its profile/history, and target2 logs in again; all old credentials fail.
Base: existing administrator disable/enable actions and PAT grants are unchanged.
Bad: raw clearing of DeletedAt revives a legacy bearer or active API token, or an audit written only after commit is lost independently.

### 6. Tests Required

Use existing controller/security_account_test.go and TestAdminUserRestore prefix so CI's real three-database selector executes it. Cover independent/shared log stores, actual proof+management HTTP, actor/target audit separation/delivery, deletion+restore version increments, credentials created and warmed before deletion, historical incomplete deletion, expiry/replay/changed factors/other sessions, active/missing/self/root/nonroot/PAT, five-stage SQL rollback and failed token fence. Run existing admin proof/policy regressions too.

### 7. Wrong vs Correct

Wrong: clear DeletedAt, publish enabled user, then disable/invalidate credentials and write remote audit.
Correct: revalidate Root and commit restoration+SQL revocations+outbox together; use existing prewrite generation fences; invalidate retained credential generations before publishing restored user metadata. Redis is not a SQL transaction participant.
