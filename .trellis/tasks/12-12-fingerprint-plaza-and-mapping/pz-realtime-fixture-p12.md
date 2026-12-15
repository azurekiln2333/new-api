# pZ real-HTTP fixture — calibrated Probability through the unchanged paid path (p12)

Status: source contract read from the frozen Plaza backend worktree
`E:/MyNewProjects/Temp/new-api-fingerprint-plaza-20261212` (base `3de2bc138`).
No local build/test/seed/endpoint added. This note only states what the real
route already does and what a stub upstream must return so the existing paid
probe yields a **calibrated** `Probability` (never `Score` as percent).

## 1. Reference data actually compiled into the binary

| file | bytes | SHA-256 |
|---|---|---|
| `pkg/lmfp/data/unified_bank.json` | 8,941 | `85C7887BFF9C1FD066666C23733EC259FACC8F62D3F86A89D1795D088B6ECCD6` |
| `pkg/lmfp/data/shared_detector.bin` | 5,443,668 | `A55D4BB275B09B630D9DEEEAC5A119077869A40DC65132FFFF0AB87E58B7C9E9` |

Pins live in `pkg/lmfp/lmfp.go` (`vendoredBankSHA256`,
`vendoredDetectorSHA256`); `lmfp.Load` re-verifies both on every load and
materializes them under the OS cache dir. No download, no `FINGERPRINT_DATA_DIR`
needed.

Inside `shared_detector.bin` (plain header, read as text):

- `"schema":"shared-detector-v2"`
- `"source_run":".training/20261119T052610599Z-66422e21/fit"`
- `"base_sha256":"10da64ce705d214e8e481fdb17080da8d39ebf5f494744611eb3a17341652743"`
- `"source_reference_sha256":"2d9f091dadb14fee92cc958c822040c928630a252a40a58de14fe70d0c2a0635"`
- `"bank_built_at":"2026-11-19T05:26:09.347356+00:00"` (equals
  `unified_bank.json`'s `built_at`, so `newDetector` accepts the pair)
- calibration head: `"schema":"shared-confidence-v2"`, `"method":"ranking-temperature"`,
  `"tau":4.741562337281572`, `"calibration_run":".training/20261119T052610599Z-66422e21/calibration"`,
  `"calibration_sha256":"af2f6a61c5b101e64025c5d764985fbb56cc727a0a4b4a34d314cba167a3b4dc"`,
  `"probability_status":"reference_calibrated"`,
  binding `model_ids` = the bank's 75 ids in the **same order** (verified).

Consequence: `Probability` exists only for a `scored` decision, i.e. **three
accepted replies** (`Detector.Analyze` → `calibrate` requires
`len(b.ModelIDs) == len(ranking)` for all 75 bank models). One or two replies give
`partial` and no probability. `Score` (ranking) is never persisted.

## 2. Challenge shape the stub must satisfy

`lmfp.Challenges(3)` (`pkg/lmfp`, SDK `GenerateChallenges`): three prompts, each
asking for an integer count drawn without replacement from 292..332, values
1..355, no semantics. Each is sent as a single `user` text message through the
unchanged channel-test relay (chat completions by default).

Acceptance per reply: `len(parsed) >= max(80, ceil(0.55 * ExpectedCount))`, so
≥ 183 numbers for the smallest challenge count. Parsing takes the longest digit
run, and a letter between numbers splits the run.

## 2b. Known calibration sample (the anchor that fixes the contract)

`pkg/lmfp/lmfp_test.go` `TestAnalyzeRanksKnownSample` is the one sample whose
scoring against the pinned reference library is already recorded in the repo. It
uses `knownReplies()`: three replies, `ExpectedCount = 100`, each a two-band
alternation `300-(i+round)%30` / `5+(i+round)%20`. Pinned outputs on this exact
bank/detector (`85C788…` / `A55D4B…`):

- `Decision == "scored"` (so calibration runs; a `partial` decision has no
  probability)
- `Prediction == "qwen3.8-27b"` (the requested `gpt-4o` is NOT the top match for
  this shape — the mismatch flag is expected)
- `UsedOutputs == 3`
- `Analysis.BankSHA256` / `DetectorSHA256` equal the two digests in section 1
- `Analysis.Probability` is `>= 0` and `<= 1` when the calibration head is present
  (the existing assertion is a bound, not a literal)

**Why the E2E must not hardcode a numeric probability:** the real challenge's
`ExpectedCount` is drawn at random from 292..332 and the reply is truncated to
the challenge's own count, so the scored prefix (and therefore the ranking and
`Probability`) differs per run. The contract that is stable, and that proves the
value came from the pinned calibration rather than from `Score`, is the
**derivation identity** on the real admin snapshot:

```text
requested_match_percent == round4(requested_probability * 100)
top_match_percent       == round4(top_probability * 100)
is_routed_mismatch      == (top_matched_model != "" && top_matched_model != "gpt-4o")
```

If a literal is wanted for the anchor itself, the one deterministic run is the
backend library test, not the E2E: run
`go test ./pkg/lmfp -run '^TestAnalyzeRanksKnownSample$'` once, extend that
existing test with `require.NotNil(analysis.Probability)` and the recorded
constant, and it becomes a permanent calibration regression. That single command
is root/pJ-owned; p12 did not run it and therefore does not forge the number.

## 3. Stub upstream contract (no new endpoint, no SQL seed)

Create a normal OpenAI-type channel whose `base_url` points at the stub, model id
**`gpt-4o`** (a real bank id and already priced in `setting/ratio_setting`), so
the existing recheck route is the only entry point.

Stub answers every `POST /v1/chat/completions` with HTTP 200:

```jsonc
{
  "id": "chatcmpl-lmfp-fixture",
  "object": "chat.completion",
  "model": "gpt-4o",
  "choices": [{
    "index": 0,
    "message": { "role": "assistant", "content": "<355 numbers, see below>" },
    "finish_reason": "stop"
  }],
  "usage": { "prompt_tokens": 900, "completion_tokens": 1400, "total_tokens": 2300 }
}
```

Content generator (identical text for all three probes; 355 numbers ≥ the 183
minimum, deterministic, no letters inside the run, all values inside 1..355):

```ts
const reply = Array.from({ length: 355 }, (_, i) =>
  i % 2 === 0 ? String(300 - (i % 30)) : String(5 + (i % 20)),
).join(' ');
```

This is the repo-verified alternation shape (`pkg/lmfp/lmfp_test.go`
`knownReplies`), extended to the minimum length the real challenge requires. It
is scored by the pinned calibration; the numeric probability is whatever the
bank returns — do **not** hardcode a percentage in the E2E.

`usage` must be present so the existing billing/log path settles as usual. The
stub must not look at the prompt, so it works for every language template.

## 4. Real entry points (frozen, already routed)

Admin session with channel operate permission:

1. `POST /api/channel/{id}/fingerprint/recheck`, body `{"model":"gpt-4o"}` →
   `data:{job_id, model_name:"gpt-4o", status:"running"}`. A repeated call while
   the pair is active returns the same accepted job (no second paid run).
   503 `channel fingerprint scheduling is paused` = CPU sample missing/stale or
   ≥ 60 % (`channelFingerprintCPUThreshold`); 409 = pair/config stale.
2. Poll `GET /api/channel/{id}/fingerprint/snapshots` (channel read) until the
   item with `model_name == "gpt-4o"` has `status == "completed"`.

Expected snapshot invariants for this stub (assert these, not a percentage):

- `status == "completed"`, `error_code == ""`, `fresh == true`,
  `sampled_at` ≤ now and within 24 h, `revision` non-empty.
- `effective_upstream_model == "gpt-4o"` (no channel mapping on the fixture
  channel).
- `requested_probability` and `top_probability` are non-null finite values in
  (0, 1]; `requested_match_percent == round4(requested_probability * 100)` and
  `top_match_percent == round4(top_probability * 100)`. Asserting the identity
  (not a literal) is what proves `Probability`, never `Score`, drove the percent.
- `is_routed_mismatch == true` **iff** `top_matched_model != "gpt-4o"`.
  The pinned fixture in `pkg/lmfp/lmfp_test.go` shows this bank/detector does rank
  a different model for the same alternating shape (at 100 numbers it predicts
  `qwen3.8-27b`), so a mismatch is the expected outcome — but the E2E must read
  `top_matched_model` from the response and assert the boolean against it rather
  than assuming a model name, because the 355-number variant is not pinned by
  any existing test.

Public indicator (same server, viewer whose usable groups include `default`):

3. `GET /api/model-fingerprints?group=default&model=gpt-4o` →
   `data.items[0] == {model_name:"gpt-4o", match_percent, min, max, sampled_at}`.
   Single fixture channel on the only priority tier, weight `Weight+10`:
   `match_percent == round4(requested_match_percent)`, `min == max == match_percent`,
   `sampled_at == snapshot.sampled_at`. Only these five keys are allowed in the
   item.

Mapping correction (only when invariant 2 reported `is_routed_mismatch`):

4. `POST /api/channel/{id}/fingerprint/mapping/preview`, body
   `{"model":"gpt-4o"}` → `data` with `detected_model == top_matched_model`,
   `effective_upstream_model == "gpt-4o"`, `overwrite_required == false`,
   `remove_requested == true`, `models` without `gpt-4o`,
   `model_mapping[detected_model] == "gpt-4o"`, non-empty `revision`.
5. `POST /api/channel/{id}/fingerprint/mapping` with
   `{"model":"gpt-4o","revision":<from 4>}` → same shape, then the pair is gone
   from snapshots and `/api/model-fingerprints?group=default&model=gpt-4o`
   returns `items:[]`.

If invariant 2 came back with `is_routed_mismatch == false`, step 4-5 must be
skipped and the run is reported as "fixture ranked the requested model"; do not
force a mismatch by editing the DB.

## 5. Explicitly not done

- No SQL seed of `channel_model_fingerprints`, no manual/`Score`/mixed sample.
- No new test-only route, header, env flag or bypass of
  `channelFingerprintAdmission` / `FingerprintDispatchGate` / billing.
- No hardcoded percentage in the E2E; colors/thresholds stay covered by the
  existing frontend unit tests.
- A requested model outside the 75 bank ids would leave
  `requested_match_percent` null and drop the sample from the public projection
  by design; that is why the fixture pins `gpt-4o`.
