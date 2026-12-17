# P2 playground session export

## Goal

P2 playground session export

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 playground session export

## Original user request

Brief 2026-12-05: “游乐场导出：当前没有任何导出。加：多选会话批量导出、按项目导出整个项目的全部会话。导出 JSON（含消息、模型、参数、时间）。”

## Superseding archive contract

Merged PR #139 (`f6069deed8d127213e8fcdd86c1d80677771918d`, in baseline history) supersedes the initial single-JSON container wording: export a versioned `.zip` containing `manifest.json` plus one JSON member per session; continue accepting both this ZIP and legacy `.json` on import. `.trellis/tasks/12-12-ui-navigation-and-playground/prd.md` P3 is the later requirement.

## Acceptance criteria

- Multi-selected sessions export as a versioned ZIP containing exactly those selected sessions, with messages, model, parameters, timestamps and only their referenced projects.
- Project export includes every saved session belonging to that project (including archived sessions), and excludes unrelated/ungrouped sessions.
- Empty projects and empty selections produce no download; invalid/nonexistent selected IDs cannot widen the export.
- ZIP member paths are safe, members match the manifest, and ZIP size/schema boundaries remain enforced.
- Legacy JSON import remains supported alongside ZIP import; imported IDs/project IDs are remapped without overwriting existing data.
- Focused unit/browser regression covers package contents and selection boundaries, in addition to ZIP round-trip and import.
- Hosted frontend checks pass on the exact pushed SHA; no local build/test.

## 2026-12-17 source-bound audit evidence

- Later ZIP contract is implemented by `808d96890`, formatted at `37bf9a57c`, and merged in PR #139 (`f6069deed`), all ancestors of the specified baseline.
- Existing `web/src/features/playground/__tests__/session-export.test.tsx` covers selected/project ZIP JSON members, archived project sessions, empty selection/project, unsaved history, read failures, imported provenance, rollback and reload; `lib/conversation/__tests__/session-archive.test.ts` covers ZIP and legacy JSON parsing and bounded archive validation.
- This slice extends the existing export suite for duplicate/nonexistent selected IDs and inert per-chat provenance. The independent `e2e/web/tests/playground-suite.spec.ts` reads real downloaded ZIP members and checks multi-selection versus whole-project boundaries, including archived sessions, JSON fields, manifest/member IDs and unchanged navigation/selection at 1440 and 375 pixels.
- No production format/import/UI or conversation-list/panel changes were made. No new locale key is needed; existing Export selected chats / Export project are present in all seven languages.
- Final hosted frontend/type/lint/browser validation remains required; these new cases were not executed locally.
