# R44 integrated source handoff

SOURCE_READY_NOT_VERIFIED on c4cb8e0c396e63a99ba3fd3fa8637388449e1c3b.

The existing merged PR111 file was changed by six matching R44 hunks. Four overlapping R49 fixture/import/read-only-card hunks were already present and skipped. Every byte before the first capacity test remains logically identical after newline normalization. This preserves the complete R49 suite, exact full-route reorder/CAS behavior and the existing provider-icon wait. The test delta is 196 inserted lines and four deleted lines, with two new test declarations and six new malformed-input table rows. The frozen original999431/authorizedEA2E1F evidence remains untouched in the source trees.

Production has exactly 13 paths: six model files and seven locales. Card and section only gained capacity props/hooks/observer/render/error wiring. All six model files equal the published frozen implementation after newline normalization. Each locale only gains the same eight R44 keys; all pre-existing values and keys, including four R49 labels, remain unchanged. The model list, drag hook, preferences store and locale generator are unchanged from integration HEAD. Protected attribution/license text is retained.

r44-integration-source-manifest.json records full raw-byte hashes. r44-integrated-tests-only.patch contains only the test delta; r44-integrated-production13.patch contains the separate production slice including three new sources.

Checks run: read-only git diff --check passed; deterministic source-preservation checks passed for all excluded paths, all previous locale entries and all pre-capacity test content. No product tests, typecheck, lint, formatter, build, browser run, dependency installation, wrapper, staging, commit or push was run by this implementer. Root independently committed the frozen test as 58f35f8a7 while this capture was being finalized; the tests patch is explicitly relative to c4cb8e0c3.

Remaining root checks: source-bound focused src/features/models/__tests__/model-key-route.test.tsx plus typecheck; affected lint/format/build; real backend contract and Redis/three-database held-lease semantics; browser 1440/375 layouts, tooltip bounds and preserved route editing; final independent review/CI/merge/release. The existing provider SVG assertion remains intact; no passing claim is made for that historical local failure.

STATUS: SOURCE_READY_NOT_VERIFIED
