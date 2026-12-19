# Design — Playground Web Search pre-send notice

## Change boundary

- Smallest gap: the current Search control only exposes a transient hover tooltip. When enabled, the composer has no persistent pre-send explanation of what the gateway knows about the selected model's native search support.
- Data trace: `Playground` receives `config.model` and `config.web_search`; `PlaygroundInput` owns the selected model and sits directly above `PromptInput`; the nested `PlaygroundInputTools` owns the existing toggle. The supported-tool payload is still produced by `buildChatCompletionPayload`; no request behavior is changed.
- Files: `web/src/features/playground/components/input/playground-input.tsx` adds the notice at its existing composer boundary; `components/input/__tests__/web-search-support.test.tsx` verifies behavior; `e2e/web/tests/playground-websearch-hint.spec.ts` validates the actual screen. Seven locale JSON files are updated through a temporary copy of the sanctioned i18n input script and normalized by `bun run i18n:sync`. Existing `Alert` / `AlertTitle` / `AlertDescription` and `Button` are reused.
- Explicitly out of scope: no fabricated per-provider/model support matrix, no backend endpoint/schema, no routing changes, no auto-disable, no send blocking, no payload/billing changes, no protocol/citation changes, and no changes to locked batch/t8 worktrees.

## Capability evidence and truthful state

Main exposes ordinary group model IDs and optional selected-channel model IDs but no search capability. `Model.supported_endpoints` and pricing `supported_endpoint_types` denote transport endpoints. Pricing TS declares a `capabilities` field (including `web_search`) but `model.Pricing` and `/api/pricing` do not populate it. `resolveModelProvider` is display-only. Automatic routing may choose different channel/Key allocations. Therefore no trustworthy capability predicate exists at the UI boundary today.

The hint says explicitly that native Web Search support is *not verified by the gateway for the selected model* and that the upstream may reject the request. It does not label a specific model “unsupported” based on name, vendor, channel, or endpoint. A true supported/unsupported hint requires a future dispatch-authoritative model/Key capability contract and is recorded as unresolved in the feature PRD/handoff.

## Interaction/accessibility

When `config.web_search` is true and `modelValue.trim()` is nonempty, show a compact `Alert` above `PromptInput` with `role="status"`, polite live announcement, a model-interpolated title, a concise upstream-rejection explanation, and an explicit “Turn off Web Search” button. Button only invokes `onConfigChange('web_search', false)`. Turning Search off removes the notice; selected model, draft, Send state and request routing are unchanged. No user-visible copy is added through a non-script locale edit.

## Validation

Use a deterministic RTL behavior test and a real-app Playwright test at desktop/mobile. Assert warning visibility and current model, no warning while off, dismiss updates only the setting, and no `/pg/chat/completions` submission occurs. Run only `git diff --check` locally per pi-rules; final unit/type/lint/E2E execution is by integrated Actions.
