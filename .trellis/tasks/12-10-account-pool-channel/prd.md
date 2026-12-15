# Account-pool channel type

Parent: `12-10-account-management`. Depends on children 1 and 2. Largest child; starts after 1–3 ship. Billing gate applies: read `.agents/rules/billing.md` in full before design.

## Goal

A new channel type relays with accounts bound to it: pick an account, use its token, refresh tokens automatically, cool down and switch accounts on errors. Claude and Codex OAuth first.

## Requirements

- R1. New channel type; existing channel types and their code paths unchanged.
- R2. Bind accounts (child 1) to the channel; selection respects account status, expiry, concurrency, priority and cooldown; each account may use its proxy (child 2).
- R3. OAuth token refresh for Claude and Codex before expiry and on 401, with single-flight per account; refreshed tokens stored encrypted.
- R4. Error handling: rate-limit/quota/auth errors put the account into cooldown with the reason visible on the account page; the request fails over to another bound account.
- R5. Billing reuses the existing relay billing; usage comes from upstream responses as for existing Claude/Codex channels.
- R6. This child ships Claude/Codex. The user approved other platforms in queued P2 task `12-12-sub2api-pool-platforms-and-antiban`; that task also owns quota-paused scheduling, admin account log attribution and per-channel priority/weight overrides with the shared dual-entry dialog.

## Acceptance

- [ ] Relay through a bound account works for Claude and Codex (mocked upstream), including refresh-on-401 and failover on 429.
- [ ] Channels without bound accounts behave exactly as before (regression tests); billing tests unchanged and green.
- [ ] Three-database CI matrix for new tables/fields; Playwright for binding accounts in the channel editor.
