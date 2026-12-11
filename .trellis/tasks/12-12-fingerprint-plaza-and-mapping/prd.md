# Scheduled Channel Fingerprints, 1-Click Mapping Correction & Privacy-Safe Model Plaza Indicator

Category: **Channel Quality & Model Plaza UX** | Priority: **P3** | All builds, tests, Playwright & 3-DB checks run in **GitHub Actions only**.

## Goal

Extend the built-in channel fingerprint detection engine (`controller/channel_fingerprint.go`) with low-cost scheduled whitelist checks, per-channel model fingerprint visibility + 1-click spoof-to-mapping correction for admins, and a strictly anonymized per-group fingerprint match indicator on the Model Plaza for end users.

## Requirements

### 1. Persistent Fingerprint Snapshots & Low-Cost Whitelist Scheduler
- Add a lightweight GORM table (`channel_model_fingerprints`, compatible with SQLite, MySQL >= 5.7.8, PostgreSQL >= 9.6 — verified fresh + upgrade + idempotent in Actions) storing `(channel_id, model_name, effective_upstream_model, requested_match_percent, top_matched_model, top_match_percent, is_routed_mismatch, sampled_at, status, error_code)`.
- Root-only scheduled fingerprint settings (default **OFF** to prevent surprise upstream charges):
  - Explicit **whitelist** of `(channel_id, model_name)` pairs (or opted-in channels + whitelisted models) to probe.
  - Low-frequency schedule (e.g., every 12h / 24h) + strict low concurrency cap (max 1–2 probes concurrently, never competing with 2C2G peak CPU; pause when CPU exceeds safety threshold).
  - Reuse the exact same built-in fingerprint engine & reference library (`controller/channel_fingerprint.go`), plus allow admins to trigger a single-model re-check manually from Channel Details.

### 2. Admin Channel Details — Per-Model Fingerprint Score & 1-Click Mapping Fix (`web/src/features/channels/components/drawers/channel-details-drawer.tsx`)
- Inside each channel's details drawer, show the latest fingerprint match percentage beside each tested model (e.g., `gpt-6-astra · 96%`, with timestamp tooltip).
- **Detected Model Routing / Spoofing Alert**: when the top-matched reference model differs from the requested model (e.g., requesting `gpt-6-astra` matches `gpt-6-luna` at 92%), highlight **Detected as `gpt-6-luna` (92%)** clearly.
- **1-Click Set Mapping (`一键设置映射`)**:
  - Clicking opens a `ConfirmDialog` previewing the exact change before saving (never silently mutating channel routing):
    - Follows `new-api`'s verified `model_mapping` direction (`publicRequestedModel -> upstreamModel`, `relay/helper/model_mapped.go:34`): sets `model_mapping["<detectedActualModel>"] = "<effectiveUpstreamModel>"` (e.g., `"gpt-6-luna": "gpt-6-astra"` so requests for `gpt-6-luna` route to this channel's `gpt-6-astra`).
    - Automatically adds `<detectedActualModel>` (`gpt-6-luna`) to the channel's enabled `models` list if not already present.
    - Offers a default-checked option to remove the spoofed `<requestedModel>` (`gpt-6-astra`) from the channel's exposed `models` list.
    - Guards against overwriting an existing mapping for `<detectedActualModel>` without explicit confirmation and rejects any change that would create a `model_mapping_contains_cycle` loop.
  - Strictly admin/root authorized and recorded in `audit_logs`.

### 3. Public Model Plaza — Strictly Anonymized Per-Group Fingerprint Indicator (`web/src/features/pricing/` / `model-pricing/`)
- **Strict Channel-Privacy Red Line**: NEVER expose channel names, channel IDs, channel counts, upstream URLs, internal model mappings, or spoofed-model alerts to regular users.
- **Per-Group Weighted Aggregation**: compute the model's fingerprint indicator strictly for the user's **currently selected group**, aggregating only enabled/active channels in that group that have fresh fingerprint snapshots (weighted by channel priority/weight).
- **UI Presentation**:
  - **Model Plaza card** (beside the model status indicator): render a compact circular progress/percentage badge (green/amber/red threshold colors) ONLY when the model has valid recent fingerprint data in the selected group — omit completely for untested models (never fabricate or show `0%`).
  - **Model Details dialog/page**: show only anonymized summary copy — e.g., **Group fingerprint match: 96% (range 88%–98%) · Checked 2h ago** (clearly labeled as a reference consistency metric, not an official authenticity guarantee).

## Acceptance Criteria

- [ ] `channel_model_fingerprints` migrates cleanly across SQLite, MySQL, and PostgreSQL (fresh + upgrade + idempotent); scheduled probes default OFF, respect whitelist + low concurrency + CPU guard.
- [ ] Channel Details displays per-model fingerprint percentages, flags routed/spoofed mismatches, and supports 1-click mapping correction (`detectedActual -> effectiveUpstream`) with preview confirmation, cycle/overwrite protection, and audit logging.
- [ ] Model Plaza displays the anonymized per-group circular fingerprint badge (hidden for untested models) and anonymized range/timestamp in details with tests asserting ZERO channel names/IDs/mappings leak to non-admin responses.
- [ ] All 7 locales updated; Go backend + 3-DB + Vitest + Playwright (1440 + 375, light + dark) pass in GitHub Actions.
