# Design

## Boundaries

Keep the original three tasks as acceptance owners. This child records the scoped audit under `12-08-agent-work-takeover`; it is not a new feature request. Baseline is `8c72298c4`. Later requirements and merged PR #139 supersede the old JSON-export wording: retain ZIP v2 and legacy JSON import.

## Reuse

Reuse `ModelGroupSelector`, its existing sorting suite, `ConversationPanel` as a black-box test consumer, the ZIP reader/manifest contract, `PlaygroundMessageContent` and shared Sources. Do not modify project creation/import UI owned by the separate navigation worktree. Extend existing unit suites and use one independent browser spec for this audit to avoid overlapping its existing E2E file.

## Data and compatibility

The archive contains one manifest and safe numbered JSON member names. Export tests must read the members rather than infer correctness from a PK signature or imported count. Pin routing is ephemeral, never exported. Imported configuration snapshots are provenance, not active config. Selection tests assert exact IDs and no unselected project/history members. Browser fixtures use public import UI and authenticated management APIs; no SQL writes or fabricated successful API catalogs.

Web-search request conversion is already implemented in RelayKit and citations normalize to Chat annotations. No authoritative search capability exists in current user-model or selected-channel APIs, including automatic candidate routing. This audit must record that pre-send capability remains an open contract instead of guessing from model names. A new model/Key capability contract would cross routing, configuration and server enforcement; it is not silently implemented as frontend-only validation.

## Validation / rollout

No schema, routing, billing or auth changes. Use small deterministic unit and real-app browser cases; only diff whitespace validation locally. Codex Review and integrated Actions execute them. Test-only changes are independently revertible. A task is not archived as fully accepted while its hosted or capability gate remains open.
