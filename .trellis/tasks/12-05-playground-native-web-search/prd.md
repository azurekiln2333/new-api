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
