# R69 execution and handoff

1. Inspect the exact target commits against current main and read complete affected caller/callee and test files.
2. Implement inline media byte subtraction before media counting/clearing and preserve media-specific quota estimation. Verify DTO source behavior for Base64 vs URL and malformed/oversized cases.
3. Implement cumulative Realtime billing through the existing BillingSession APIs. Review arithmetic overflow/negative upstream usage, failed reserve, authoritative response usage replacement, disconnect, error closure and concurrency between readers.
4. Extend existing regression tables in the three established files; keep cases deterministic and business-contract focused.
5. No local tests/builds/typechecks/formatter or verify wrapper. Run only source/diff review and `git diff --check`.
6. Record validation intentionally deferred to independent Codex review and consolidated hosted Actions in the parent handoff.
