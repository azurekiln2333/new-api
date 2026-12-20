# CI backend 144837492537 — response-controls failure diagnosis

Read-only semantic diagnosis from source. Evidence: `E:/MyNewProjects/Temp/ci-backend-144837492537.log`
lines 7342-7460 (three failing tests, no other failures in `controller` or `relay/channel/openai`).
No writes to production or test source; no local run. `service/channel_capacity*` untouched.

Failing set (exact):

1. `relay/channel/openai` `TestConvertedStreamFailureWithReportedUsageIsBilled` (`chat_via_responses_test.go:520`)
2. `controller` `TestRealtimeUpstreamErrorProjection/{received forbidden,received rate limited} handshake after downstream upgrade` (`relay_stream_test.go:709`)
3. `controller` `TestResponsesStreamOutcomesPreserveAccounting/http-sse/{failed-null-fixed,failed-missing-fixed}` (`responses_websocket_test.go:1062`)

Common root cause for 1 and 3: when the **upstream HTTP response was received with status 200** (a streaming
200 whose body/SSE then reports failure), `service.prepareSafeClientError` (service/error.go:178-205) classifies
with `classificationStatus = upstreamStatus = 200`. No branch matches 200, so `category` stays `""`
(`model.UpstreamErrorGeneric`) even though the message is still rewritten to the generic text. The original
`error code`/`error type` is replaced by `upstream_error`, and the body still carries `upstream_status: 200`.

Failure 2 is a separate, unrelated defect in the carrier plumbing for WS handshake failures.

---

## Finding 1 — generic (uncategorized) upstream failure loses its category and its status class

### Observed

`chat_via_responses_test.go:519-521` (converted Responses→chat stream, `response.failed` on a 200 SSE):

```
expected: {error:{code:upstream_unavailable, message:"The upstream provider is temporarily unavailable. ...", type:upstream_error}}
actual  : {error:{code:upstream_error,       message:"The upstream provider returned an error. ...",        type:upstream_error}, upstream_status:200}
```

`responses_websocket_test.go:1005-1007, 1061-1063` (real HTTP `/v1/responses` SSE, terminal
`response.failed` with `usage:null` and with `error.code=server_error`, no prior substantive output):

```
expected 502 / actual 200  (failed-null-fixed, failed-missing-fixed)
error-log line 7332: channel error (channel #1, status code: 200)
```

### Contract source

- service/error.go:182 `upstreamStatus, receivedResponse := apiErr.GetUpstreamStatusCode()`.
- service/error.go:194-205: `classificationStatus = upstreamStatus` whenever a response was received, then
  category from `Quota / RateLimit / Concurrency / >=500 / 400..499`. A received **2xx** matches nothing.
- service/error.go:230 `projected.StatusCode = upstreamStatus` — outbound `HTTP` status becomes the received
  200 for an in-band failure. This is what makes the Responses HTTP path answer 200.
- relay/channel/openai/relay_responses.go:335-337: the "stream ended before completion" truncation path always
  maps to `502` with `ErrOptionWithUpstreamStatusCode`; that error only surfaces on a non-terminal stream
  (line 328 returns nil once `ResponseOutcome != unknown`), so it never covers `response.failed`.
- `relay/helper/stream_commit.go` is not involved: for the real-HTTP fixture the failure is the first output,
  `gate.Commit()` happens (`relay_responses.go:152`), the error event is written as SSE, and the loader sees 200.

The PRD/design wording is relevant here: *"preserve the original upstream HTTP status"* applies to an
upstream that **returns an error status**; for an upstream that answered `200` and then reported failure
in-band, `200` is not an error status, and the design's own rule for already-committed transports is
*"status is shown in supported error details rather than claiming an existing 200 can change"*.

### Minimal correction (backend, owner B — `service/error.go` only, no relaykit change)

Insert the in-band-failure case between `Concurrency` and the `>=500` branch at service/error.go:201-205:

```go
case rejection == UpstreamRejectionConcurrency:
    category = model.UpstreamErrorConcurrency
case classificationStatus >= 200 && classificationStatus < 300:
    // A provider answered 200 and reported the failure inside its own
    // envelope: its status is not an error status, so the failure is
    // classified by the gateway. The received status is still reported in
    // the error details, never as the outbound HTTP status.
    category = model.UpstreamErrorUnavailable
case classificationStatus >= http.StatusInternalServerError:
    ...
```

and make the outbound status projection refuse a success status, service/error.go:230:

```go
if receivedResponse {
    projected.UpstreamStatusCode = &upstreamStatus
    // A 2xx was an in-band answer; outbound keeps the gateway failure status.
    if upstreamStatus >= http.StatusBadRequest {
        projected.StatusCode = upstreamStatus
    }
}
```

Result with the two hunks together:

- Test 1 expectation at `chat_via_responses_test.go:520` becomes correct **except** the extra top-level
  `upstream_status: 200` (see Finding 4) and it should gain `upstream_unavailable` code — i.e. the production
  change alone cannot satisfy the current assertion; the assertion needs the same one-member fix as Test 3.
- Test 3 `failed-null-fixed` / `failed-missing-fixed` become `502` again (message/code preserve their current
  generic-aware handling), the refund path runs unchanged, and the stream status stays `failed`.
- Real 4xx/5xx upstreams keep their original status because `>= BadRequest` is the only projected case.
- The log line changes from `status code: 200` back to `502`, matching the attempt's own status while
  `upstream_status` stays available for diagnostics.

Prior art in this repository: `af8dccba1` is explicitly a *fixture/assertion* correction commit while
`service/error.go` classification stayed untouched — the missing "200-and-failed ⇒ gateway-classified
failure" rule is a production gap, not a test drift, because the generic fallback silently rewrites the
outbound code and drops the status class.

## Finding 2 — `WssError` never reports `upstream_status` for a real WS handshake failure

### Observed

`relay_stream_test.go:709` `require.NotNil(t, event.Upstream)` fails for both `403` and `429` upstream
handshakes after a successful downstream upgrade. `wantStatus`/`event.Upstream` come from the real
`channel.DoWssRequest` carrier.

### Contract source

- `relay/channel/api_request.go:648-663`: the dial failure carries
  `types.ErrOptionWithUpstreamStatusCode(resp.StatusCode)`. (This file is the only modified tracked file in the
  worktree — peer hunk on the websocket request path; untouched by this finding.)
- `relaykit/types/error.go:423-432`: `ErrOptionWithUpstreamStatusCode` is **first-writer** ("If a status is
  already recorded, return"). Nothing else on a fresh dial error records a status, so that is not the cause.
- `relaykit/types/error.go:140-141`: `GetUpstreamStatusCode` validates `100..599`, so `403`/`429` are valid.
- `controller/relay.go:128-131`: forwards `newAPIError` to `helper.WssError`.
- `relay/helper/common.go:313-327`: reads the carrier only from `apiErrors[0]` — the **original** error.

The test's own path (relay_stream_test.go:644-651) wraps the dial error with
`types.NewError(fmt.Errorf("relay dispatch: %w", dispatchErr), types.ErrorCodeDoRequestFailed)`.
`types.NewError` allocates a new `NewAPIError`; the carrier lives on the **inner** `*NewAPIError` held in
`Err`, so the outer wrapper has `UpstreamStatusCode == nil`. Line 650's `require.Same(t, apiErr, wrapped)`
is a membership/identity assertion satisfied only by construction in the test, not by the wrapper carrying the
status. `WssError` then omits the field, and every later assertion in that block (`Upstream`, error
category, `projected.StatusCode`) fails from the same single missing status.

### Minimal correction

Make the carrier lookup resolve through the wrapped chain, at the single call site that consumes it
(`relay/helper/common.go:321-325`, `relaykit` untouched):

```go
if len(apiErrors) > 0 {
    status, ok := apiErrors[0].GetUpstreamStatusCode()
    for current := apiErrors[0]; !ok && current != nil && current.Err != nil; current, ok = asAPIError(current.Err) {
        _ = current
    }
    ...
}
```

Concretely, without a new helper and without chain walking inside `relaykit`:

```go
if len(apiErrors) > 0 {
    var status int
    var received bool
    for current := apiErrors[0]; current != nil && !received; current = wrappedAPIError(current.Err) {
        status, received = current.GetUpstreamStatusCode()
    }
    if received {
        errorObj["upstream_status"] = status
    }
}
```

with a single-use local closure `wrappedAPIError` (`errors.As(err, &next)` → `next`). If owner B prefers zero
new symbols, the equivalent minimal change is to pass the **dial** error (`wrapped.Err` chain member) to
`WssError` from `controller/relay.go:130` while still using `newAPIError` for `PrepareSafeClientError`; the
classification assertions in the test then come from the projected error and the status from the carrier error.
Either variant is one hunk; do **not** change `relaykit` first-writer semantics, and do not add
`upstream_status: null`.

Second, smaller gap in the same block: `relay/helper/common.go:314` builds a map, but `controller/relay.go:127`
sets `c.Header("Content-Type", "application/json; charset=utf-8")` before the WS branch even when `ws != nil`.
That is pre-existing and not asserted, so it is out of scope for this CI slice.

## Finding 3 — `responses_websocket_test.go:1062` is a symptom, not a stale expectation

`httpRejected := transport == "http-sse" && tc.preOutputFailure` and
`assert.Equal(t, http.StatusBadGateway, response.StatusCode)` is the repository's established contract for
"no output delivered, upstream failed, attempt replayable" (compare `relay_responses.go:325-337` and
`controller/channel_test_request_test.go:986` which asserts `StatusServiceUnavailable` there). The two failing
subcases are exactly the ones whose only reference status is the received `200`, so they become `502` again with
Finding 1 and the assertion must stay as written. No test edit needed.

## Finding 4 — carried `upstream_status` in already-committed envelopes is unasserted, not wrong

`convertResponsesForClient` → `writeConvertedTerminalError` (`relay/channel/openai/chat_via_responses.go:517-519`,
`:527-529`) and `relay_responses.go:163-168` add the top-level `upstream_status` to the OpenAI/Chat and
Responses envelopes, and `relay/channel/claude/relay_responses.go:109-113` already adds it to the Claude
converted frame and `relay/channel/gemini/relay_responses.go:114-116` to the Responses frame. This member is the
carrier the design mandates for transports that cannot change status, so it must be **kept**; it is simply not
covered by the three failing assertions.

### Test-side correction manifest (exact, D owner, no new files)

1. `relay/channel/openai/chat_via_responses_test.go:520` — one added member, no other change:
   `...,"code":"upstream_unavailable"}}` → `...,"code":"upstream_unavailable"},"upstream_status":200}`.
   Also add, in the same test, `assert.NotContains(t, got, "upstream exploded")` is already present; keep it.
   Rationale: the frame is a `data:` envelope on an already-open chat stream; `upstream_status` is the only
   place a converted stream can report the received status.
2. `relay/channel/openai/chat_via_responses_test.go` `TestConvertedStreamFailureWithReportedUsageIsBilled` gets
   no other change, and **no** expectation may be lowered to `upstream_error`.
3. `controller/responses_websocket_test.go:1062` — leave `502` unchanged; no edit.
4. `controller/relay_stream_test.go:705-720` — no edit once Finding 2 lands. Do not relax
   `assert.NotContains(t, fields, "upstream_status")` on the pure-dial subcase; a real dial failure still has no
   received response.
5. Optional, same test file, one line each (only if root wants the carriered status pinned): in
   `relay_responses_billing_test.go:828` and `:901` the `"upstream_status":200` expectations are already correct
   and must not change.

If root prefers zero production change in `service/error.go` instead, the only consistent test edit would be
`chat_via_responses_test.go:520` → `upstream_error` **and** `responses_websocket_test.go:1062` → `200`. That
combination contradicts the PRD acceptance item "400/401/402/403/429/5xx upstream errors retain upstream HTTP
status after projection; local failures retain their own status" (a 200-answered in-band failure is neither), and
it silently records `status code: 200` for refunded failed attempts in the consume/error log. Recommend Finding 1.

## Ordering / ownership

- B: service/error.go two hunks (Finding 1) + relay/helper/common.go carrier resolution (Finding 2). Publish the
  produced/consumed status contract to C/D before they freeze anything else.
- D: `chat_via_responses_test.go:520` single-member update (manifest item 1). No other test edits.
- Relay: conversion service must keep refusing an outbound status change after `SetEventStreamHeaders`
  (`controller/relay.go:386-421`) — already the case; `writeRelayStreamError` continues to put the received
  status in the frame, never in the already-sent HTTP status.
- Nothing here requires a `relaykit` change, a schema change, or a database touch.
