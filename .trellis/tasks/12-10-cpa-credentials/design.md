# Design — CPA credential status and quota

Parent: `12-10-account-management/prd.md`. Research: `handoff-account-mgmt.md` §3.3. CPA source: `E:/MyNewProjects/OriginalProjects/CLIProxyAPI` (v8.0.48 in production).

## 1. Boundary

This child is read-only towards CPA. It adds root-only settings plus a "CPA" source on the Accounts page. It makes no write calls to CPA (prefix writes are child 5) and does not touch relay.

## 2. Settings (root only)

- Options: `cpa.base_url` and `cpa.management_key`. The key is sealed with `common/secret_box.go` (child 1, purpose `cpa-management-key`) and written through a dedicated option writer that never logs the value. It is not in `common.OptionMap` read output: `controller/option.go` GetOptions returns `cpa.management_key_configured: true/false` only.
- The UI uses the existing system settings section pattern with a new "CPA" card. The key input is write-only: empty means keep, and a separate Clear button removes it. A "Test connection" button calls `GET /v0/management/auth-files` once.
- Root enters the key in the UI. It is never put in code, tests, Trellis files, PRs or Pi briefs. Tests use a fake key against an `httptest` CPA.

## 3. CPA client (`service/cpa_client.go`)

- Auth header: `Authorization: Bearer <key>` (CPA `management/handler.go:361-373`). Timeout 15 s. No retry on 401/403.
- `ListAuthFiles()` → `GET {base}/v0/management/auth-files`. It parses the entries (`auth_files.go:695-767`): `auth_index`, `name`, `provider`, `label`, `status`, `status_message`, `disabled`, `unavailable`, `email`, `account_type`, `account`, `last_refresh`, `next_retry_after`, `quota` (signals), `model_quotas`, `success`, `failed`, and `prefix` when present. Unknown fields are ignored.
- `ClaudeUsage(authIndex)` → `POST {base}/v0/management/api-call` with body `{"auth_index": idx, "method": "GET", "url": "https://api.anthropic.com/api/oauth/usage", "header": {"Authorization": "Bearer $TOKEN$", "anthropic-beta": "oauth-2025-04-20"}}` (request shape `api_tools.go:33-49`). The response is `{status_code, header, body}`, and the body is parsed as the same Claude usage struct child 1 uses. new-api never sees the token.
- Codex credentials use the same api-call with the wham usage URL, reusing child 1's parser. Other providers show auth-files status only.
- `/quota/fetch` is not used (returns 501 without a quota plugin).

## 4. Lockout safety

CPA bans an IP for 30 minutes after 5 wrong keys (`handler.go:419-420`). The client keeps a process-wide circuit: after any 401/403 it stops all CPA calls and records `auth_failed_at`. The UI shows "CPA rejected the management key". Calls resume only after root saves a new key or presses Test connection. Multi-node: the circuit state is stored in the options table as `cpa.auth_failed_at`, so every node stops.

## 5. Caching and polling

- There is no background poller. The list is fetched on page open and on Refresh, cached for 60 s in memory, and coalesced by single-flight. Usage per credential is fetched on demand (row refresh, "Refresh all" with concurrency 2), cached 5 minutes, and stored in an in-memory map with fetched time.
- Network failures show inline per row. A list failure shows a banner with the error class.

## 6. API (`/api/cpa`, RootAuth)

- `GET /api/cpa/settings` returns `{base_url, key_configured, auth_failed_at}`.
- `PUT /api/cpa/settings` takes `{base_url, management_key?, clear_key?}`.
- `POST /api/cpa/test`
- `GET /api/cpa/credentials` returns the list (no tokens; CPA never returns tokens here).
- `POST /api/cpa/credentials/:auth_index/usage`

## 7. Frontend

The Accounts page (child 1) gets a source switch: "new-api accounts" | "CPA". The CPA view is a read-only table with name/email, provider, status + message, unavailable/next retry, plan/account type, 5h and 7d bars (same usage cell as child 1, with reset times), last refresh, and a refresh action. A settings link goes to the CPA card. It supports phone width, both themes and seven locales.

## 8. Security (OWASP)

The key is sealed at rest, write-only, root-only, and never in logs, responses, audit params or error strings. The api-call target URL is fixed in code (no user-supplied URLs), so this endpoint is not an SSRF vector. ASVS 5.0 V13/V16 and the Secrets Management cheat sheet are referenced in the PR.
