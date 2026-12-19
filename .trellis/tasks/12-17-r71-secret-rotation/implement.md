# R71 execution and handoff

1. Add R71 child scope only after comparison against current main.
2. Integrate versioned key-ring and tests from the exact R71 commits; review legacy compatibility, key-ring bounds, fingerprints, secret clearing and fail-closed parsing.
3. Integrate current-node heartbeat fingerprint and live-node classifier; preserve instance stale-age semantics and deterministic sorting.
4. Add a root-only status endpoint and UI warning with tests; use existing API/components and localized strings in all seven locales without modifying the forbidden locale helper.
5. Review entire changed files/call paths. No local test, build, typecheck, formatter or verify commands. Run `git diff --check` only after full integration.
6. Record exact changed paths, API contract, no-local-test gate, Codex review and hosted verification in the parent handoff.
