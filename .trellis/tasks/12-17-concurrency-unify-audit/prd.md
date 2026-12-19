# 五层并发边界与 Redis 协调审计

## 用户目标

在隔离工作树 `E:\MyNewProjects\Temp\new-api-fix-concurrency-unify-20261217`（分支 `fix/concurrency-unify-audit-20261217`）审计并修复真实的并发串扰、Redis 多节点过期残留、重启孤儿占位、Key/分组配额超发或漏放问题。只修改该工作树；不提交、不推送。

## 范围

完整检查并追踪相关调用链、类型、Lua 脚本、现有完整测试及历史 P0 修复：
- `service/channel_capacity*.go`
- `service/channel_key_capacity.go`
- `service/channel_wait.go`
- `service/channel_key_wait.go`
- `middleware/rate-limit.go`
- 这些路径直接关联的 admission、释放、续租、计数、队列、重启恢复代码与现有测试。

明确审计五层：请求/用户/IP 限流、渠道并发池、单 Key 并发池、Key 分组并发池、多节点共享 Redis 并发协调。每层说明唯一权威状态、作用域/标识、TTL/续租、获取和释放职责、降级语义及与其他层的边界。

## 验收标准

1. 以具体触发条件和用户可观察结果列出检查到的真实缺陷；每个修复都有针对性回归用例。不得仅做风格重构、测试覆盖率扩充或断言私有实现。
2. Redis 相关行为用现有测试约定覆盖 miniredis，并为可配置真实 Redis (`TEST_REDIS_ADDR`) 提供可运行、明确可跳过且 CI 可识别的集成回归；记录精确测试名与所用后端。真实 Redis 未执行时不得声称真实 Redis 验收通过。
3. 回归至少区分独立渠道、不同 Key、同一分组不同 Key、不同分组、两个 Redis 客户端/节点；覆盖竞争上限、错误释放/跨池串扰、续租及过期/重启恢复等由审计确认的风险。
4. 维持所有既有协议与已确认 P0 约束：请求热路径不对共享 SQL 配置行加锁或写事务；无永久 SQL drain 屏障；Redis 租约/等待票据有限 TTL；不因配置变更重置在途拥有权；管理员后台限流服务端豁免；原限流的主体、响应和故障策略不意外改变。
5. 在 `.trellis/spec/backend/node-coordination.md` 补充准确、可执行的五层职责规范，与当前实现一致并写清禁止模式及验证要求。
6. `git diff --check` 与 `git status --short` 通过；按提速令不跑全量/重复本地构建或测试，只能由 `E:\MyNewProjects\Temp\local-ci-tools\verify.ps1` 对实际触及的 Go 包/测试做定向验证。记录实际验证和未运行的真实 Redis/CI 门槛。
7. 更新交接文件 `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\handoff-20261217-concurrency-unify.md`，末行精确为 `STATUS: DONE`，作为交给 Codex 独立 review 的源交接；未通过的验证必须如实标明，不能据此宣称已合并、已发布或生产验收。

## 用户最新硬要求：重启归属与精准并发（2026-12-17）

按 `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\plan-concurrency-restart-precision.md` 与 `team6-lead-guidance.md` 对齐；手动刷新只是运维兜底，不是并发准确性的根因修复。

### 本工作树职责（Team 6 p41）

- 只审计/修复五层准入、等待、续租、释放中的真实缺陷；给已确认 bug 添加定向回归；补充 `node-coordination.md` 五层职责规范。
- 使用 Team 5 p3W 定义并实现的 `node_name + boot_id` owner/member/index 协议。不得另造 boot ID、Redis key/member 编码、启动 purge 或优雅退出清理，不改 `main.go` 启动清理、Responses WebSocket 生命周期或 `releaseUnlimited`。
- 检查五层准入/等待/释放与该协议的消费兼容：迟到的旧 boot renew/release 只能作用于自身 member；channel/default、独立 Key、共享组及 unlimited 计数都使用同一 node/boot 归属和过期口径。
- 把 Team 5 输出的确切 key/member 格式、原子 purge/fencing 接口、启动/停机调用顺序写入 handoff 的集成依赖；如 p3W 尚未提供接口，记录为未解决的跨组门禁，不能猜测接口或把本地 mock 冒充集成证明。

### 跨组验收依赖（不声称由 p41 完成）

- Team 5 p3W：启动新 boot 后仅清同 `node_name` 旧 boot 的渠道/Key/组/unlimited 占位及索引；保留其他健康 node、新 boot 及活跃请求；优雅停机仅清当前 boot；孤儿由短 TTL 回收。测试覆盖并发启动、旧心跳迟到、Redis 重启、迟到 renew/release。
- Team 5 p3W：Responses WebSocket 单轮租约在成功、取消、错误后立即释放；空闲连接计数为 0；关闭旧 target 不释放新 target。修复 `releaseUnlimited` 的所有 owner ZSET/marker/归属索引完整清理。
- Team 6 p43：刷新 API 只清过期或有权威证据证明已失效的 boot 成员，安全地重算当前数，不盲删在线成员；验证取消、重复刷新、并发续租、分页/批量及权限。
- Team 6 p42：Key 与组读数消费同一有效租约/boot 归属，未知态、零、无限与组总量语义准确。
- Codex p30：独立审查五层行为及跨树合并，逐项核验本地回归和上述 Team 5/6 集成测试实际覆盖；不得把静态检查当真实多节点执行。

Team 5/6 共用唯一身份、key/member 编码、毫秒 Redis TIME 过期语义、renew/release fencing 与 boot 清理协议。最终联审场景至少含 A1/A2 同名两 boot 与 B1 健康 peer：A2 上线精确清掉 A1 的 channel/Key/group/unlimited 及索引，不改 B1；A1 迟到续租/释放不影响 A2；A2 活跃 admission/read count 一致。p41 负责本树五层调用路径的定向测试；跨组整体测试及真实 Redis执行由 Team 5/总协调 CI 负责并在 handoff 明列。

## Approved P0 follow-up (2026-12-17)

- `resolveTarget` and the enforcement-off allocation path still call the management snapshot reader, which takes a channel `FOR UPDATE` on MySQL/PostgreSQL and can migrate legacy allocations. Remove that reader from capacity, queue and directly associated runtime admission paths without changing management migration behavior or bypassing stable allocation/revision validation.
- Use one non-locking repeatable-read admission snapshot (SQLite's native read transaction), preserving a coherent channel/allocation view even on PostgreSQL READ COMMITTED defaults. Startup/management owns allocation migration; an unmigrated traffic snapshot fails closed without a write.
- Retain the original finite lease for failed release cleanup and publish its completion handle before `Release` returns. Cached `EVALSHA`, missing-script fallback, before-write failure and ambiguous successful mutation must be observable in focused regression source.
- Team 5's external `team5-concurrency-contract.md` freezes `ReconcileChannelCapacity(ctx)` and the canonical `c1:<node_hex>:<boot_uuid>:<attempt_uuid>[|<entry_id>]` / indexed-ZSET contract. This tree does not implement another identity/index/reconciler. Shared-file integration is a required gate, not proven by the baseline.
- Latest urgent order prohibits executable local tests/builds. Author exact miniredis/real-Redis and SQLite/MySQL/PostgreSQL cases; run only source review, formatting and Git whitespace/status checks here, with actual execution left to integration CI.

## 不在范围

不编辑主仓库、不改 `web/scripts/add-missing-keys.mjs`、不提交或推送、不做无关重构、不删改用户项目品牌信息；不恢复已修复的 2026-12-16 P0 行为；不运行全量本地测试/构建或启动额外 Redis/数据库服务。