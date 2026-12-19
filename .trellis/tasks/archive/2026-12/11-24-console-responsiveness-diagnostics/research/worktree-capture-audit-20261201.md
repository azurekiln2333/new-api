# Worktree capture audit — December 1, 2026

## Updated publication and residual disposition

The following historical inventory is retained, but its pending PR19/release/E:
statements are superseded. PR19 merged as `cfa467fea096bb52a2e44a56c8dfe50513e182ee`;
release `46655869771` passed and the independent destination checkout received
that exact revision. The parent report holds the evidence and current reopen.

The later 30-local-branch inventory found 25 strict ancestors of `cfa467f`, one
equal branch and four non-ancestor tips. Mapping `ef695ce97` is patch-equivalent
to captured `4296396df`; console/fingerprint `f2c97a574` to `47a1d40d5`.
Runtime `adaf6c0b6` and discovery `97b062c14` have independently reviewed
composition captures `034022cee` and `6a4f7f9fa`. These four original commits
are not ancestry-merged and their local refs remain preserved. All 21 observed
fork branches are ancestry-contained at this snapshot; local `main` is stale
and is not the release anchor.

All 15 formerly clean old worktrees remain clean for tracked/ordinary untracked
paths. Five also contain ignored Python caches; the statistics worktree contains
two ignored Trellis session records. Those names were inventoried without reading
their contents. Every linked worktree depends on the original root's shared
`.git`; deleting that root would damage the retained worktrees.

Five old dirty trees remain preserved: original 72 paths, console 47,
coordinator 7, duplicate-key 2 and relay-safety 46. Coordinator residual hunks
are captured in `deabcb63d`. Independent review confirmed the duplicate-key
pre-schema allocation guard gap and assigned an exact controller/test correction;
normal migrated installs are not demonstrated affected. The relay-safety audit
confirmed missing image/audio SSE error projection and persisted public
stream-error projection; these are reopened in the integration tree. Console
formatting/mock differences are not automatically missing features; the bounded
identity/rejection traces found no concrete defect. Original source stays protected.

No worktree, branch, cache or local session has been removed. None is certified
disposable by this inventory. Detailed reviewer receipts are retained as
`D:/AppData/Local/Temp/new-api-final-audit-{p2,pH,p5,pJ,p4,pK,p6,pM}-20261201.md`.

## Earlier inventory snapshot

This is a read-only Git/metadata inventory, not a deletion approval or proof that
every residual source hunk is integrated. No directory was removed or reset.
GitHub main was read directly as `7a1013a9fff1ca15606cf7eae5f42e70c36b6dce`.
PRs 1–18 are merged; PR19 remains open at
`26e3ac6f58c47c87dea53d4e663b337ff00a675f`.

The repository registers 21 worktrees under `D:/My2KProjects`. Twelve old trees
are clean and their HEAD commits are ancestors of both main and the integration
branch. One more clean tree has a patch-equivalent commit in main. Two clean
trees now have independent composition-level source review. Five old trees have residual
uncommitted paths. The remaining tree is the active integration tree.

| Directory basename | HEAD | Uncommitted paths at inventory | Capture evidence |
| --- | --- | ---: | --- |
| new-api | a484445ef | 72 | HEAD in main; residual source not audited for disposal |
| new-api-announcement-publication-20261128 | 554746d36 | 0 | HEAD in main |
| new-api-announcement-save-20261127 | 79cabd2b0 | 0 | HEAD in main |
| new-api-channel-integration-20261128 | 26e3ac6f5 | 18 | Active PR19; additional authorized corrections continue |
| new-api-channel-key-hotfix-20261127 | 9cb7f168f | 0 | HEAD in main |
| new-api-channel-runtime-20261127 | adaf6c0b6 | 0 | Independent source review finds meaningful contracts composed into integration |
| new-api-console-followups-20261126 | f2c97a574 | 47 | HEAD not ancestor; residual source not audited for disposal |
| new-api-coordinator-hotfix-20261127 | b21e47e2c | 7 | HEAD in main; residual source not audited for disposal |
| new-api-duplicate-key-hotfix-20261127 | 9cb7f168f | 2 | HEAD in main; residual source not audited for disposal |
| new-api-hotfix | f9b8038b7 | 0 | HEAD in main |
| new-api-key-discovery-20261127 | 97b062c14 | 0 | Independent source review finds meaningful contracts composed into integration |
| new-api-key-mapping-20261127 | ef695ce97 | 0 | `git cherry main lane` reports patch-equivalent commit |
| new-api-key-mapping-release-20261128 | ad790d24d | 0 | HEAD in main |
| new-api-log-scopes-20261127 | accaffa6f | 0 | HEAD in main |
| new-api-model-case-policy-20261127 | 4a347d074 | 0 | HEAD in main |
| new-api-multikey-hotfix-20261126 | 2fd6fb27a | 0 | HEAD in main |
| new-api-node-reliability-20261127 | deabcb63d | 0 | HEAD in main |
| new-api-playground-channels-20261128 | 566f9441d | 0 | HEAD in main |
| new-api-relay-safety-20261127 | 60928d8f2 | 46 | HEAD in main; residual source not audited for disposal |
| new-api-statistics-20261127 | 866db88ad | 0 | HEAD in main |
| new-api-verification-hotfix-20261127 | ba947304d | 0 | HEAD in main |

Counts are snapshots, not missing-feature counts. Historical branches may have
been copied, cherry-picked or composed before later fixes. Clean ancestry does
not account for ignored files, local databases, user configuration or active
agent dependencies. Preserve every directory until final provenance and any
explicit cleanup authorization are handled. The original root remains protected.

The runtime/discovery review compared their exported committed patches with
integrated source, without reading or changing either worktree. It found the URL
pool/getters, stable protocol/mapping/context projection, final wire guard,
post-admission one-draw discovery, stable identity-only response, all-Key union,
preview/apply and duplicate-static credential contracts. Current anchors include
`model/channel.go`, `middleware/distributor.go`,
`controller/channel_upstream_update.go`, `controller/channel_model_sync.go`, and
their existing regression suites. Intentional later changes preserve structured
settings while replacing unsupported raw fields and allow sibling status changes
without invalidating an otherwise identity-fenced sync preview. This is source
capture evidence only, not a runtime or directory-removal acceptance.

Hosted run `46581738811` failed all three top-level jobs. Its observed failures
are tracked in the parent implementation notes. No worktree inventory command
ran a test, build, formatter, lint, type check, database tool or generator.
The final E: pull and Herdr handoff remain pending.
