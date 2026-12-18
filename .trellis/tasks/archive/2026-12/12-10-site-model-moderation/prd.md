# AI review of flagged requests with a site model

## Source

User requests, 2026-12-09/10 (Claude root session `wAC:pG`):

- "能不能ai自动识别cyber之类的内容进行请求拦截 / 能不能直接调用站内模型进行审查 / deepseek-v4.1-flash能不能来审查"
- "请求的话要先审查一边延迟会不会变高 输出会不会变慢" → answered: only the requests that are reviewed wait longer before the first token; streaming speed is unchanged. The user then asked how to set it up and approved this task ("这个建trellis").
- Earlier queue item R10 (`E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/small-steps-5.md:110-111`, 2026-12-07) asked for the same design and was never dispatched; its note `pi-ai-moderation.md` does not exist.

## Facts on main (`c95a53384`)

- `plugins/tasks/content-moderation/plugin.js` only speaks the OpenAI moderation protocol (`POST {input, model}` → `results[].flagged/categories`, `:252-263`), with the 13 fixed OpenAI categories (`:2-16`); there is no cyber category. Pointing its URL at a chat model makes every check throw (`:259-260`), and the plugin refuses the request on failure, so every request would be rejected.
- `plugins/tasks/request-filter/plugin.js` runs the global instance "违禁词" (868 preset words, mostly cyber abuse: `setting/request_plugin_setting/blocked_words_preset.txt`), installed enabled and global on startup (`model/sensitive_word_migration.go:108-112,186-187`). It matches locally with `utils.keywords` and checks the whole request text, including system prompts, tool declarations and tool results (`plugin.js:222-269`), so coding-agent prompts produce false positives. Matched words are recorded in the plugin record (`c68785b18`).
- Request plugins may `utils.fetch` any host named in their own config URLs (`service/provider_plugin.go:79-91`, `pkg/jsplugin/request.go:31-40`); limits: 4 fetches per hook call, 15 s per fetch, 30 s per hook call (`docs/plugin-api/v1.md:613-614`). `ingress` runs before the request is forwarded; `report` runs after the response, off the request path, and cannot stop a request (`docs/plugin-api/v1.md:2699-2729`).

## Goal

When a request hits the blocked-word list, a site model (for example `deepseek-v4.1-flash`) decides whether the request really violates the policy, including cyber abuse (malware, exploits, intrusion, credential theft, DDoS, jailbreak prompts). The request is rejected only when the model confirms. Requests without a hit gain no latency and no extra model call.

## Requirements

- R1. Two-stage check. Stage 1 is the existing local keyword match (no network call). Stage 2 runs only on a stage-1 hit: one review call to a site model. Reject only when the model's verdict is "violates"; otherwise forward the request unchanged.
- R2. Admin configuration, per plugin instance: review model, the site API key the review call uses (sent as Bearer, stored as a password-format field, never logged), review endpoint (default: this site's `/v1/chat/completions`), timeout, failure policy on timeout/error/unparseable verdict (allow or reject; the design states the default), review prompt/policy text with a default that covers cyber abuse, and which text is sent for review (at least: last user message, all user messages).
- R3. The review call must never be reviewed again by any request-processing instance (no recursion, no extra latency stacking), and must be identifiable in logs as a review call.
- R4. The review call is billed through the normal relay to the configured review key's owner; the reviewed user's request is not charged for it. No change to the billing of the reviewed request itself.
- R5. Streaming output speed is unchanged. The new behaviour adds no reply-stage holding; existing reply checks keep their current defaults.
- R6. On rejection, the plugin record shows the matched words (existing behaviour), the review model and the verdict category. It never stores the request text around the match beyond the existing contract.
- R7. Existing instances keep their behaviour: the current "违禁词" instance and other request-filter / content-moderation instances behave exactly as today until an admin turns the review on. No change to the preset word list.
- R8. Latency is bounded and stated: requests without a stage-1 hit have zero added latency; a reviewed request waits at most the configured timeout before the failure policy applies.

## Open design questions (answered in design.md, then confirmed by the user)

- New plugin vs. a new option on `request-filter` vs. a new option on `content-moderation`; whether a minimal host API (for example a site-internal model call that skips request plugins) is better than `utils.fetch` to this site's public URL.
- Whether keyword hits that come only from system prompt / tool declarations / tool results trigger a review (latency and cost for coding agents), and which text the model sees.
- Verdict format (strict JSON vs. one word), `max_tokens`, temperature, and how parsing failures map to the failure policy.
- Loop-avoidance mechanism (dedicated review key, header, path, or host flag) and how it is protected from abuse by ordinary clients.
- Expected added latency and token cost per reviewed request, from existing log fields (`frt`, usage) rather than guesses.

## Acceptance criteria

- [ ] Keyword hit + model verdict "violates" → request rejected with a stable error code; plugin record shows matched words, review model and category.
- [ ] Keyword hit + model verdict "allowed" → request forwarded unchanged.
- [ ] No keyword hit → zero review calls (asserted by fetch count in the plugin test).
- [ ] Review timeout, HTTP error and unparseable verdict follow the configured failure policy.
- [ ] The review call is not reviewed again and is billed to the review key, never to the reviewed user.
- [ ] Existing request-filter and content-moderation tests stay green; the existing "违禁词" instance behaves the same with the review off.
- [ ] Tests fail before the change and pass after it (extend the existing plugin tests, e.g. `plugins/request_plugins_test.go`); any admin UI change has a Playwright spec under `e2e/web/tests/`.
- [ ] All three required CI jobs green on the final PR head; independent review by a fresh Pi session.

## Out of scope

- Changing the preset word list; reply moderation defaults; the OpenAI moderation protocol of the existing `content-moderation` plugin.
- After-the-fact (`report`) review and user banning.
