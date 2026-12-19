# R69 bounded prompt reservation and realtime billing

## Goal

Integrate only the R69 missing reservation/billing logic and regression cases against clean released `origin/main` `8c72298c`.

## Acceptance criteria

- Realtime WebSocket usage is accumulated once per connection. Each `response.done` reserves only the cumulative cost increase before it is returned; usage from successful upstream responses remains in the final cumulative usage even if a later reservation fails; disconnect finalizes pending estimation once and no late socket reader can reserve after closure. Final `PostWssConsumeQuota` settles the aggregate once.
- Prompt reservation remains a conservative text-byte upper bound after excluding inline base64 media bytes included in parsed request metadata; URL values and ordinary prompt text remain counted. Media token estimates remain separate and intact. Invalid metadata/body bounds fail closed.
- Existing tests are extended: OpenAI realtime/Responses billing, request-estimation boundary table and service accounting matrix. Include inline image, Responses image, audio, Claude, Gemini, large text and multi-response failure/disconnect cases.
- Trace pre-consume -> actual usage -> final settlement/refund and ensure no negative charge, overflow, duplicate reservation, or duplicate settlement.
- No local tests/builds per urgent verification order. Codex review and shared GitHub Actions are required before claiming validation.
