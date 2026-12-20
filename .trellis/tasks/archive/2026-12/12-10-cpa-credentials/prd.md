# CPA credential status and quota

Parent: `12-10-account-management` and the local research file §3.3 (CPA management API, auth, live checks). Depends on child 1 (account page).

## Goal

The account page also shows CPA credentials as a separate source, with status and Claude 5h/7d usage, without installing anything on CPA.

## Requirements

- R1. Root-only settings: CPA base URL and management key. The key is encrypted at rest, write-only from the UI (masked after save), never returned to the browser or logged. Ask root for the value; never ship it in code, tests, Trellis, PRs or Pi briefs.
- R2. Pull `GET /v0/management/auth-files` (status, status_message, unavailable, next_retry_after, last_refresh, plan_type, quota signals) and, for Claude credentials, usage through `POST /v0/management/api-call` with `auth_index` and the `$TOKEN$` header (new-api never sees the token). Do not rely on `/quota/fetch` (returns 501 without a CPA quota plugin).
- R3. Respect CPA's lockout (5 wrong keys per IP → 30 min ban): stop polling after an auth failure and surface it; poll on demand with caching, never in a tight loop.
- R4. The account page shows a "CPA" source with these credentials read-only (status, plan, 5h/7d utilization and reset times, last refresh); no write actions on CPA in this child.

## Acceptance

- [ ] With a mocked CPA server: list and usage render; 401/403/network errors show an inline error and stop polling.
- [ ] Key never appears in any API response, log line or test fixture (tests).
- [ ] Non-root users cannot read or change CPA settings (tests).
- [ ] Playwright covers settings save (masked) and the CPA source list.
