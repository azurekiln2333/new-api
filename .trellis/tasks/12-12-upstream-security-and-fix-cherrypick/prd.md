# Upstream Security, Billing & Protocol Fix Cherry-Picks (`QuantumNous/new-api:main`)

Category: **Security & Stability Maintenance** | Priority: **P1 (Security Critical — Batch 1 ASAP)** | All builds, tests, Playwright & 3-DB checks run in **GitHub Actions only**.

## Strict Rules

- **NEVER merge `QuantumNous/new-api:main` wholesale and NEVER discard fork commits.** Use clean `git cherry-pick` (or targeted equivalent port) on a dedicated branch/PR.
- **ZERO unintended UI / custom-feature changes**: preserve all custom UI layouts, sidebar/dashboard changes, and our existing `service.PrepareSafeClientError` upstream error sanitization (never re-introduce raw upstream error text leakage to clients).
- **Billing gate**: read `.agents/rules/billing.md` in full before cherry-picking Batch 2 billing commits (`1c0b4d647`, `3333fc676`).
- **OWASP ASVS compliance**: keep all auth/payment regression tests from upstream commits and verify with our existing test suite.

## Batch 1 — Critical Security & Privacy Fixes (Ship First)

1. **`00056f5db`** — `fix(auth): enforce exact email matching and stored address on password reset` (upstream GHSA security fix): prevents accent-insensitive collation look-alike email collisions on login/password reset, enforces atomic constant-time single-use reset token consumption (`common.ConsumeCodeWithKey`), and sends reset emails strictly to the stored normalized address (OWASP ASVS v4.0.3 2.5.1/2.5.2/2.5.3/2.5.6).
2. **`3a407cc9b` (#8381)** — `fix(auth): reject API keys of deleted users with 401`: ensures soft-deleted users' remaining API keys are immediately rejected with `401`.
3. **`1a395c76a` (#8422)** — `fix(payment): verify partner ID on Epay RSA callbacks`: prevents cross-merchant forged Epay RSA callbacks.
4. **`6e40d9a63` (#8558)** — `fix(web): render custom footer HTML through sanitized HtmlContent`: closes custom footer HTML XSS without altering footer layout.
5. **`8542c9d64` + `fde819b05`** — `fix(pricing): hide private groups from Model Plaza` + `fix(groups): skip user group lookup on anonymous public groups endpoint`.

## Batch 2 — High-Value Billing, 2C2G Stability & Protocol Fixes

- **Billing**:
  - `1c0b4d647` (#8523) — `fix(billing): cap subscription usage at settlement instead of rejecting overrun`
  - `3333fc676` (#8193) — `fix(gemini): bill audio inlineData by length, not as images, when usage is missing`
- **2C2G Performance & Stability**:
  - `5911c8cca` (#8512) — `fix(middleware): abort canceled Redis rate-limit checks with 499`
  - `0d0d396f4` (#8529) — `fix(task): find unfinished tasks through the status index`
- **Relay / Model / Stream Protocol Fixes**:
  - `3546e9382` (#8375) — GPT-6 chat param rules for `gpt-6.2-astra` / `gpt-6.2-sol`
  - `a85f7e844` (#8412) — Gemini 4 thinking level family prefix matching
  - `5f8525d83` (#8431) — Claude `output_tokens_details.thinking_tokens` -> `reasoning_tokens`
  - `c53dcf335` (#8333) — Gemini `usageMetadata` cached tokens
  - `5ff8157dd` (#8476) — Flatten top-level `oneOf`/`anyOf`/`allOf` in Claude `input_schema`
  - `caa32a301` (#8474) — Remove trailing newline from `ClaudeChunkData` frame
  - `5f56c685d` (#8522) — Gemini stream `finish_reason` only in dedicated terminal chunk
  - `b69778632` (#8531) — Record first response time on first non-empty OpenAI stream output
  - `50a976702` (#8480) — Return `404` for models missing from all eligible groups
  - `16369071a` (#8534) — Normalize `/pg/` playground path for route matching
  - `bdad04609` (#8602) — Rewrite native Gemini stream URL in advanced custom channels
  - `080997bf2` (#8550) — Stop retrying Claude stream across channels after output started (**red line**: keep `service.PrepareSafeClientError` sanitization so raw upstream error prose NEVER leaks to clients).

## Explicitly Excluded (Do NOT Cherry-Pick)

- `0c1be7b1a` / `dc2750cd5` (`pluginkit` split), `185e1e51a` (`moego` regex upgrade), `944464420` (provider plugin route toggle), `c27abf362` (Model Plaza sorting UI), `ede88eb1c` (plugin batch update) — high conflict surface with active work and not required now.

## Acceptance Criteria

- [ ] Batch 1 security & privacy commits ported cleanly with all regression tests passing in GitHub Actions and zero custom UI regressions.
- [ ] Batch 2 billing, stability & protocol commits ported cleanly (billing rules followed; `PrepareSafeClientError` preserved on `080997bf2`) with green Backend, Frontend, 3-DB & Playwright Actions.
