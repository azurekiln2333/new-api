# R34 saved source freeze — 2026-11-27

Active task: `.trellis/tasks/11-24-console-responsiveness-diagnostics`.
Tree: `D:/My2KProjects/new-api-relay-safety-20261127` only.

## Disposition

The saved R34 source slice below is frozen for root integration, independent
review and hosted validation. This is a source readback/correction handoff, NOT
an executed test, formatter, build, database-compatibility or release acceptance.
No local validation, Git command, browser operation, E-drive operation, locale
write, peer-tree write, overwrite or revert was performed in this continuation.
The task was already `in_progress`; no new task or planning loop was created.

The parent JSONL/PRD/design/implementation artifacts, full billing gate, relevant
backend error/logging/quality/database guidance, and the saved source were read.
The local tree does not contain the Trellis continuation skill named in the
injected other-tree context; no skill or source was read from that other tree.

## Contract retained

- Only errors carrying actual upstream-response provenance receive the five
  existing fixed safe client categories. The host localizes those categories
  and adds request correlation. No dictionaries or new category keys are added.
- Internal Err, RelayError, raw provider code/type/metadata, HTTP status,
  Retry-After, retry flags and explicit no-record policy remain separate from
  client DTOs. Fee normalization copies internal evidence instead of round-
  tripping through a safe public DTO.
- Retry/health/fee decisions use original internal evidence. Accounting reads
  original upstream events before projecting the detached output/report copy.
  Successful model text/media is not treated as an error to be filtered.
- Error-log content and public metadata use stable safe categories. Stream
  end/soft-error evidence and earlier-attempt policy codes are redacted only
  in detached log copies; internal evidence stays available for control flow.
- Existing framing, terminal handling, refusal retry boundaries and settlement
  remain authoritative. No new pricing, quota arithmetic, database schema,
  authentication, channel configuration or task-plugin contract is introduced.

## Final source corrections saved

- Marked the already-parsed native provider error exits in the named parser
  seams below, retaining their existing statuses and internal messages/codes.
- Closed message-only Claude errors and Responses-to-Chat/compact/image JSON
  errors that could bypass a type-only check; kept provider metadata and the
  original numeric provider-code value in internal stream failure evidence.
- Projected recognized image and audio SSE errors only after original usage
  processing. Image event names derive from the projected envelope, avoiding
  a provider-controlled event-name leak. The `upstream_error` alias is covered.
- Recognized known error frames even with a provider-controlled or malformed
  top-level type, without rewriting successful/unrecognized passthrough bytes.
- Kept local policy codes intact when they happen to equal an upstream code;
  only the detached upstream/legacy-unattributed log evidence is scrubbed.
- Final HTTP/WebSocket process-error lines now use the safe masked projection
  rather than directly emitting marked provider prose.
- Extended the existing consolidated controller regressions for native parser
  exits, metadata/numeric-code preservation, malformed/error aliases, image
  usage and immutable internal/log evidence. Updated the existing image and
  WebSocket assertions to distinguish original internal errors from safe wire
  output; no assertions claiming raw provider output remain in those cases.

## Exact frozen product-source inventory (45 paths)

This explicit inventory is the reviewed R34 slice, including saved prior-session
work and necessary existing-suite corrections. It is not a Git-derived diff or
an authorization to copy unrelated hunks from the root or another worker tree.
Root must capture these exact paths from THIS tree and review its own integration
hunks; no path wildcard is intended.

```text
controller/relay.go
controller/relay_error_log_test.go
controller/responses_websocket.go
controller/responses_websocket_test.go
pkg/perf_metrics/outcome.go
relay/channel/ali/embedding.go
relay/channel/ali/rerank.go
relay/channel/baidu/relay-baidu.go
relay/channel/claude/relay-claude.go
relay/channel/claude/relay_responses.go
relay/channel/coze/relay-coze.go
relay/channel/gemini/relay-gemini.go
relay/channel/gemini/relay_responses.go
relay/channel/jimeng/image.go
relay/channel/minimax/image.go
relay/channel/minimax/tts.go
relay/channel/ollama/relay-ollama.go
relay/channel/openai/audio.go
relay/channel/openai/chat_via_responses.go
relay/channel/openai/helper.go
relay/channel/openai/image_stream_test.go
relay/channel/openai/relay-openai.go
relay/channel/openai/relay_image.go
relay/channel/openai/relay_realtime.go
relay/channel/openai/relay_responses.go
relay/channel/openai/relay_responses_billing_test.go
relay/channel/openai/relay_responses_compact.go
relay/channel/openai/responses_via_chat.go
relay/channel/palm/relay-palm.go
relay/channel/replicate/adaptor.go
relay/channel/tencent/relay-tencent.go
relay/channel/volcengine/tts.go
relay/channel/zhipu/relay-zhipu.go
relay/channel/zhipu_4v/image.go
relay/common/stream_status.go
relay/helper/stream_result.go
relay/requestplugin/reply.go
relay/requestplugin/report.go
relay/responses_websocket.go
relaykit/types/error.go
relaykit/types/error_test.go
service/error.go
service/log_info_generate.go
service/relay_error.go
service/violation_fee.go
```

Bookkeeping output: this `research/r34-source-freeze.md` only. Parent shared
PRD/design/implementation/report, JSONL, task metadata, global specs, workflows,
i18n dictionaries and locale JSON/YAML are not edited by this continuation.
`model/log.go` was read to trace persistence but is NOT an R34 capture path.

## Regression source and hosted handoff

Authored/extended sources include `TestSafeUpstream*` in the existing controller
suite, the consolidated independent-module `relaykit/types/error_test.go`, the
existing image error/stream cases, and existing Responses HTTP/WebSocket and
post-commit stream-accounting cases. They cover fixed localization/correlation,
403 promotional text, safe DTO metadata, no-record fallback exclusion, raw
internal evidence, original numeric code types, fee/retry classification,
successful bytes and delivered usage. Source presence is not passing evidence.

Root owns all execution: final integrated root and independent relaykit build/
tests (`GOWORK=off` inside relaykit), formatting, race selectors and the existing
real SQLite/MySQL/PostgreSQL plus separate log-store/ClickHouse gates as applicable.
No local command was run for these gates, and no exact hosted SHA/result is
claimed for this freeze. No new database version/result is asserted.

## Explicit limits / non-claims

This is provenance-aware protection at the inventoried shared error boundaries
and parsed/native seams, not a guarantee for arbitrary successful model output,
unknown vendor passthrough bodies, debug-only raw-response logging, native task
plugin presenter payloads or new unreviewed provider converter contracts. Those
surfaces must not be called safe merely because this slice exists. The existing
R29 inventory remains source research, not an implemented monitoring feature.
Independent source review and root's exact-tree hosted regressions remain the
acceptance gate; no production deployment or incident-resolution claim is made.
