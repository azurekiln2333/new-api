# Implement / verify

- [x] Confirm isolated worktree is based on `origin/main` at `ba27908ce`; preserve all three locked worktrees.
- [x] Read required rules, `web/AGENTS.md`, i18n and UI reuse skills, model-selection and shared thinking specs.
- [x] Trace Search toggle, composer model prop, payload and channel/model metadata.
- [x] Confirm no dispatch-authoritative web-search capability source; define the UI truth as “not verified,” not “unsupported.”
- [x] Add the accessible status Alert and explicit turn-off action using existing components, outside the form so the Search locator remains unique.
- [x] Share PromptInput submission state with the notice so the turn-off action cannot change an in-flight request.
- [x] Add translated copy in all seven locales via a disposable script copy, not the protected repository script; run `bun run i18n:sync` and inspect the targeted report.
- [x] Add focused real-component regression in `components/input/__tests__/web-search-support.test.tsx`.
- [x] Extend the existing attachment regression with deferred FileReader conversion and a deferred chat response; assert Search remains enabled in the request and the action re-enables only after completion.
- [x] Add real-login desktop/mobile Playwright regression with a real channel fixture; scope Search to the composer form and the status notice to the surrounding input area; assert no chat POST and draft preservation.
- [x] Update the original native-web-search PRD with precise delivered/open criteria.
- [x] Run `git diff --check`; do not run Vitest, Playwright, typecheck or build locally under the explicit integration workflow.
- [x] Write source-bound external handoff ending `STATUS: DONE`, state capability-contract gap and hosted Actions checks for reviewer.
