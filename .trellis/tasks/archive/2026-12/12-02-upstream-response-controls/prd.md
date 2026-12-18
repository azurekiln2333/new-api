# Upstream response controls and channel diagnostics

## Goal

Let administrators customize filtered upstream error messages from the actual built-in defaults, preserve the upstream HTTP status, and inspect channel-test response details. Keep requests to periodically closed upstreams bounded by configured retry and health policies.

## Requirements

- R1: System settings > Request policies > Upstream error responses. Show default messages as editable values, not empty placeholders; edit/save/preview/restore defaults.
- R2: Preserve original upstream HTTP status. Customize only filtered outbound error text after classification. Do not expose upstream private prose or alter internal retry/health/billing decisions.
- R3: Explain and protect finite retries and status-based disable/recovery for client-restricted channels with header passthrough when the upstream closes periodically.
- R4: Connection-test results include actual upstream status and clickable bounded sanitized response details. No response means no invented HTTP status.
- R5: Reuse existing normal-reply filtering under /request-processing: request-filter has Check replies and Rejection message; request-redact masks to fixed ***. Do not build a second normal-response rewriting engine.
- Eight existing Pi panes, E: only, no local executable checks, no worktrees/copies/backups/deletion. Preserve the priority task and peer edits.

## Acceptance Criteria

- [ ] Real defaults initially fill controls; save survives reload; reset restores dynamic default localization. Unchanged defaults are not persisted as fixed-language overrides.
- [ ] 400/401/402/403/429/5xx upstream errors retain upstream HTTP status after projection; local failures retain their own status. Internal errors remain unmodified.
- [ ] JSON/SSE/WS use the same message policy. Already-committed HTTP/SSE/WS headers remain valid; status is shown in supported error details rather than claiming an existing 200 can change.
- [ ] Test success and failure show upstream status when received and expandable bounded response detail; local admission failure shows no upstream response. Key/identity changes clear stale details. No usable credential is returned.
- [ ] Status-code health rules, finite retry counts, existing recovery interval and stable Key/revision checks have focused regressions. Client-header rejection alone is not treated as proof of a global outage.
- [ ] Shared UI, seven locales, existing permissions and GitHub-hosted validation pass on the delivered SHA.

## Notes

- Evidence: service/error.go:154 fixed outbound projection; controller/channel-test.go:1128 current diagnostic response; model/request_policy.go atomic settings; request-policies/section-registry.tsx settings entry; request-filter/plugin.js:80-98,426-437 existing reply rejection.
- Scope excludes arbitrary success-JSON rewriting, credential overrides, new schedule/calendar features and production policy changes.
- User explicitly requested immediate plan/dispatch, default-filled editing and original status preservation on 2026-12-02.
