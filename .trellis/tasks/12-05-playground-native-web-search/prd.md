# P2 playground native web search

## Goal

P2 playground native web search

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 playground native web search

## User requirement

Brief 2026-12-05: “游乐场联网搜索：当前只在 Chat 请求里加 web_search_options，上游不认这个字段就静默无效。先查清用户在用的模型/渠道为什么搜不了，再做到：开启后实际发生搜索（Responses web_search、Claude web_search、Gemini googleSearch 等），回复里显示引用来源；不支持时开关处直接提示不支持。”

## Acceptance criteria

- Supported protocols receive native web-search tools when enabled.
- Responses, Claude and Gemini are mapped to native mechanisms; unsupported providers do not receive an ignored generic field.
- Responses display citation/source information.
- Unsupported capability is shown before sending.
- Focused tests cover payloads, unsupported messaging and citation rendering.
- Existing non-search and streaming behavior remains.
- Hosted backend/frontend checks pass on the exact pushed SHA; no local build/test.

## 2026-12-17 source-bound audit evidence and open requirement

- Conversion and citation path exists: `relaykit/relayconvert/internal/toolconv/encode.go` maps hosted search to Responses, Claude and Gemini native tools; `web/src/features/playground/lib/message/message-streaming-utils.ts` extracts safe HTTP(S) citations; `playground-message-content.tsx` renders the shared Sources UI. Existing focused request, relay conversion, citation parsing and streaming-error tests remain.
- The browser toggle and request payload exist, but the selected-model support requirement is still **not implemented**. `getUserModels` returns model names only, selected-channel hydration returns `{id,name,models}`, and automatic group routing resolves a concrete channel/Key only in backend dispatch. There is no authoritative model/Key-level search capability declaration for these routes. `relay/playground_web_search.go` explicitly validates only that request conversion retained search intent, not that the upstream model supports or executes it.
- Do not infer support from protocol/channel type or model name: a protocol-native tool proves only that this gateway can encode it. Correct pre-send status requires a trusted capability contract covering user models, channel/key overrides and automatic routing; server dispatch must enforce the same contract. That contract is outside this narrow UI-only repair and remains an open blocker for the requested unsupported-before-send acceptance.
- No unverified capability badge, fabricated unsupported case, or provider-type gate was added. Search-related existing tooltip key is already present in seven locales. Citation-rendering regression was added to `web/src/features/playground/components/message/__tests__/playground-message-content.test.tsx`. `e2e/web/tests/playground-suite.spec.ts` adds a real loopback Chat upstream and real Playground pin/send/citation case at desktop and mobile; it establishes search intent transport and visible source rendering, not execution of a public web search. Unit, relay and hosted checks remain unrun locally per pi-rules.
