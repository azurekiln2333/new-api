# p1D handoff — 2026-12-12 (rev 2)

Worktree `E:/MyNewProjects/Temp/new-api-perf-filter-go-20261212`,
branch `perf/request-filter-go-cache-20261212`, PR #115.

## 1. #115 backend red — FIXED, gofmt only

Log `E:/MyNewProjects/Temp/new-api-perf-coordination-20261212/r9-failure-48878463389.log`,
line 687: `ok github.com/QuantumNous/new-api/msgscan 0.039s` — every msgscan
test passed. The job failed at "Go file requires gofmt" (lines 421–507).

Both patches taken verbatim from the CI notice diff and applied:

- `msgscan/msgscan.go` — `Segment` field alignment.
- `msgscan/msgscan_test.go` — aligned `name:`/`body:` keys in the case table.

Also normalised `msgscan/msgscan_test.go` from CRLF to LF (my editor wrote
CRLF; git flagged the whole file as rewritten). All nine files I own verified
LF, 0 CRLF.

**Status: ready for root to commit. No behavioural change in either file.**

## 2. RELEASED files — FROZEN, do not parallel-edit

| File | Content |
|---|---|
| `msgscan/msgscan.go` | gofmt alignment only; frozen API untouched |
| `msgscan/msgscan_test.go` | gofmt alignment + LF only |
| `pkg/jsplugin/engine.go` | `Engine.SourceSHA256() [sha256.Size]byte` |
| `pkg/jsplugin/keywords.go` | `LoadedPlugin.MatchKeywords(tctx, field, text, caseSensitive) []string` |
| `pkg/jsplugin/keywords_test.go` | `TestMatchKeywords`, `TestSourceSHA256` |
| `plugins/tasks/request-filter/plugin.js` | `hitAction` reject/observe, `scope` user/all |
| `plugins/request_plugins_test.go` | scope matrix + hitAction regressions |
| `model/sensitive_word_migration.go` | migration writes `"scope":"all"` |
| `model/sensitive_word_migration_test.go` | expectation for that key |

Native implementer owns and I never touched: `relay/requestplugin/filter_scan.go`,
`relay/requestplugin/{plan,record,reply}.go`,
`relay/requestplugin/requestplugin_test.go`, `relay/common/request_plugin.go`.

## 3. Frozen plugin/API surface (confirmed)

```go
func (e *Engine) SourceSHA256() [sha256.Size]byte
func (p *LoadedPlugin) MatchKeywords(tctx TransformContext, field, text string, caseSensitive bool) []string
```

Both shipped. `MatchKeywords` uses the same `instanceKeywordsOf` +
`keywordList.matcher` + `maxKeywordMatches` (32) as `utils.keywords`, so Go and
JS match identically: same words, same order, same limit. Non-keywords field,
empty config, nil plugin → nil.

Plugin config, frozen: `hitAction: "reject" | "observe"` (default `reject`),
`scope: "user" | "all"` (default `user`).

## 4. OPEN: Go/JS `scope:user` role semantics are NOT equivalent

Independent review is correct. Current JS behaviour (this is the JS truth):

| Surface | JS `user` scope keeps | JS `user` scope drops |
|---|---|---|
| chat `messages[]` | any role **except** `assistant`, `tool` — so `user`, `system`, `developer`, and a message with **no role** all stay | `assistant`, `tool`; plus all `tool_calls` inside a kept message |
| Responses `input[]` items | `role !== "assistant"` (any other role or a role-less item), plus role-less `input_text`/`text`/`message` | `role == "assistant"`, `function_call`, `custom_tool_call`, `function_call_output`, `custom_tool_call_output`, `local_shell_call_output`, reasoning summaries |
| Gemini `contents[]` | role not `model` | `role == "model"`; and `functionCall`/`functionResponse` parts inside a kept turn |
| `tool_use` / `tool_result` blocks | never in a user-scope-kept message | always dropped |

Go currently treats `user` as "role == user only", which is **narrower** than
JS. The Go side must widen to match exactly the table above, or JS must narrow
— but JS is the shipped, reviewed behaviour and the tests in
`plugins/request_plugins_test.go` assert it, so **Go should widen**.

Concrete rules the Go scanner must implement to be golden-equal with JS:

1. chat message kept iff `role != "assistant" && role != "tool"`; a missing or
   non-string role is kept. Inside a kept message: drop `tool_calls[]` entirely
   (function and custom), keep `content` but drop `tool_use`/`tool_result`
   blocks, keep `name`, `tools`.
2. Responses input item kept iff it has no `assistant` role, where a role-less
   item is kept when its `type` is absent or one of `input_text`, `text`,
   `message`; `function_call` / `custom_tool_call` / `*_output` are dropped.
3. Gemini content kept iff `role != "model"`; inside it, `functionCall` /
   `function_response` parts are dropped.
4. Claude `document` source text is kept; `tool_result` content is dropped
   wholesale when it lives in a dropped block.

Owned and being fixed by the native implementer — **I am not editing any of the
six Go files**:
`relay/requestplugin/filter_scan.go`, `relay/requestplugin/plan.go`,
`relay/requestplugin/record.go`, `relay/requestplugin/reply.go`,
`relay/requestplugin/requestplugin_test.go`, `relay/common/request_plugin.go`.

Golden parity must be asserted against the JS truth in the table above, not
against a "role == user" assumption.

## 5. hitAction — awaiting p14 confirmation

```go
// relay/common/request_plugin.go — RequestPluginStep
HitAction string `json:"hit_action,omitempty"` // "reject" | "observe", only on an actual hit
```

`observe` → `Step.Action = "continue"`, admin `Findings` unchanged,
`HitAction = "observe"`; `reject` unchanged plus `HitAction = "reject"`.
Public `RequestPluginRecord` writes nothing for filter findings, HitAction or a
suspected marker; an observe hit with no real effect yields no public record.
Owned by the native implementer in `relay/`; p14 still must confirm the field.

## 6. Go fast-path / cache contract (native consumer)

One `msgscan.ScanMessages` / `ScanMessagesReaderAt` per body version, shared by
R9 and R10. Verdict cache key must include `pluginKey`, plugin `version`,
`instance`, `configDigest`, `segmentRawSHA256` **and `hitAction`**. Bounded
entries and bytes. `egress`: unchanged body → no rescan; changed body → scan
only added/changed segments. `scope: all` falls back to the existing full path.
No `Bytes()` on disk-backed bodies.

## 7. Next session

Read-only review of PR #116: complete billing coverage, byte-exact passthrough,
header/body override precedence, pre-consume safety. Do not modify C. Report
the session id to root.
