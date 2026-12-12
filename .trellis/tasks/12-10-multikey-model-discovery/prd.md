# Fix Multi-Key model discovery and scoping

## Goal

Create one channel from multiple credentials, discover all supplied credentials rather than only the first, and save explicit upstream selections on the corresponding stable Key allocations.

## User requests (verbatim)

1. “多key的 我在添加渠道的时候 为什么添加模式有一个批量添加一行1个密钥还有一个多密钥模式？？不是保留一个多密钥模式就好吗不都一样的吗”
2. “我添加了多个密钥从上游获取模型为什么只能拉取一个密钥的模型？？”
3. “多key管理从上游同步模型拉取完每个key选完保存 为什么每个key还是所有模型 还要一个一个单独拉取一遍保存才能只设置该key有的模型”

## Requirements

- R1. Channel creation offers Single Key and one Multi-Key mode. Multi-Key creates exactly one channel, retaining random/polling strategy and existing credential formats. Preserve the existing batch-creation HTTP contract for API clients; do not silently reinterpret that contract.
- R2. Creation-time upstream discovery visits every credential supplied in Multi-Key mode, preserving exact model IDs and overlapping IDs. Its union is a channel-catalog candidate list only, never a scope copied to every Key. Single-Key, structured credentials and existing saved-preview behavior remain compatible.
- R3. The manager discovers and presents each saved Key separately using its decimal stable allocation ID and revision. Explicit Apply saves only that Key's selected models plus its pre-existing explicit list as an allowlist, including Keys previously in list-free all mode. Never materialize the channel union into every selected Key.
- R4. Fetch does not select or save. R19 remains: Add all adds exactly the current candidate source, preserves existing selected draft entries and exact-ID deduplication, Save/Apply is explicit, mapping-source assistance is retained. Failed, empty, canceled, expired and obsolete results cannot offer unrelated candidates or write scopes.
- R5. Preserve unchanged Keys, mappings and mapping modes, stable identity, Name/Remark, owners, enabled state, pagination/filter preferences and concurrency settings. Preserve add-only partial-success recovery and source/revision/owner/expiry/replay guards. No database schema change.
- R6. Preserve server authorization and secret-free audit. All execution is GitHub Actions only; root wAC:pY owns Git/PR/CI/merge/release. This worker writes only E:/MyNewProjects/Temp/new-api-multikey-model-discovery-20261211 and its external report.

## Acceptance criteria

- [ ] Creation UI contains a single multi-Key entry, submits multi_to_single and creates one channel containing every supplied credential; legacy batch API and special credential formats still work.
- [ ] Two different/overlapping upstream inventories both contribute candidates; failed/empty responses remain distinct and cannot turn a partial inventory into deletion authority.
- [ ] After one manager batch Apply and reload, each selected stable Key has its own explicit allowlist, never All models or another Key's candidates. Existing explicit entries and mapping source IDs remain usable.
- [ ] Focused backend and frontend tests are authored first and show actual named behavioral failures on baseline and passes after implementation in Actions.
- [ ] Real SQLite/MySQL/PostgreSQL verification records engine versions and exact tested SHA; cancellation, stale identity/configuration, owner, preview expiry/replay, rollback and permissions are covered.
- [ ] Real binary Playwright acceptance passes at 1440px and 375px with saved/reopened values and viewport-bounded actions; screenshots are reviewed by root.
- [ ] Fresh independent Pi bug review and all final-head CI gates pass before root merges/releases.

## Current evidence

Baseline df4c120fa. Verified source locations and execution boundary are recorded in design.md and implement.md. An authored test is not a passing test; no hosted results are claimed by this plan.
