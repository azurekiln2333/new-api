# R71 secret rotation and node mismatch status

## Goal

Integrate only the missing R71 secret-box key rotation and cross-node fingerprint reporting behavior against clean released `origin/main` `8c72298c`; retain all current instance/DNS/auth behavior.

## Acceptance criteria

- Existing v1 encrypted values remain readable with the current configured fallback; new values use fingerprinted v2 envelopes under `CRYPTO_SECRET` (or existing `SESSION_SECRET` fallback when crypto secret is absent).
- Explicit bounded previous keys are read-only, invalid/duplicate configuration fails closed without returning secret material, and v1/old-key values can be rewrapped idempotently.
- Current system-instance heartbeat records only the local current fingerprint; status comparison ignores stale nodes and distinguishes live mismatches from nodes that do not report fingerprints.
- A Root-only API provides mismatch and unreported node names. The system instance UI displays both warning categories, translated in en, zh, zh-TW, fr, ja and vi, with tests covering the API/status and visible warning behavior.
- Preserve the DNS rotation API and existing instance table/mobile behavior from main; do not import unrelated post-main branch deletions.
- Only source/diff checks locally; no tests/builds per task-wide urgent verification rule. Codex review and shared CI remain the test gate.
