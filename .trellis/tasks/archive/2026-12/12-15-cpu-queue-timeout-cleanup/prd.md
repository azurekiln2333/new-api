# 修复 `CPU queue wait timed out` 活锁并清理准入控制技术债

## 背景与故障现象

2026-12-15 合并 PR #159（`67b6f17bd`，`feat(admission): queue large requests under CPU pressure`）后，线上长上下文 / 高推理（如 `deepseek-v4.1-flash-1214` high reasoning）请求在正常转发阶段频繁触发：

- 上游客户端（如 ChatLuna）收到 `429 · rate limited`：`CPU queue wait timed out`
- 响应头携带 `Retry-After: 1`，客户端 1 秒后立刻重试，再次进入同一队列等待直至取消或再次超时
- **即使节点 CPU 负载已经回落至正常水平，所有 `>= 256 KiB` 的大请求仍被串行化阻塞，陷入持续性的超时与重试死循环**

## 根因摘要

`middleware/cpu_queue.go` 的 `admissionQueue` 将「网关本地 CPU 准入控制」错误地绑定到了「整个上游 LLM 请求与流式响应生命周期（`c.Next()`）」：

1. **持锁跨越整个上游 I/O**：`q.active++` 与 `defer q.complete(time.Now())` 包裹了 `c.Next()`（`middleware/cpu_queue.go:154, 176-177`）。长推理 LLM 请求耗时通常为 30s–300s，绝大多数时间在等待上游网络 I/O（几乎不占本地 CPU），却一直占着 CPU 队列的并发槽位。
2. **5 秒慢请求判定把 `limit` 永久锁死在 `1`**：`complete()` 在 `time.Since(start) > 5*time.Second` 时强制 `q.limit = max(1, q.limit/2)` 且清零 `q.healthy`（`middleware/cpu_queue.go:188-190`）。几乎所有长上下文 / 推理请求都超过 5 秒，因此 `limit` 永远无法从初始值 `1` 增长。
3. **亚稳态 `draining` 活锁**：`q.draining` 只有在 `q.waiting.Front() == nil && q.active == 0` 时才会重置为 `false`（`middleware/cpu_queue.go:98-100`）。只要一次 CPU 过载触发了 `draining = true`，随后只要不断有 `>= 256 KiB` 请求到达，即使 CPU 已降到 1%，队列也会永远维持 `draining = true, limit = 1` 的全局串行状态，排队请求在 `CPUQueueMaxWaitSeconds`（默认 60s）后全部报 `CPU queue wait timed out`。
4. **`Retry-After: 1` 放大重试风暴**：超时或队满时固定返回 `Retry-After: 1`（`middleware/cpu_queue.go:111, 171`），导致客户端 1 秒后立即重新入队，持续续命活锁。

## 目标

1. **彻底消除 `CPU queue wait timed out` 活锁**：CPU 准入排队不得占用/限制上游 LLM 网络 I/O 并发，不得以端到端 LLM 耗时（`> 5s`）作为 CPU 过载信号。
2. **清理 PR #159 及周边准入/日志代码中的耦合与冗余（「清理屎山」）**：
   - 将网关拒绝计数器从 `cpuQueue` 单例中解耦
   - 消除 `middleware/logger.go` 与 `middleware/request_log.go` 之间重复的未读拒绝统计逻辑
   - 清理 `relay/responses_websocket.go` 中脆弱的 `AdmissionWait` 通道与无锁 `cancelEventID` 传递
   - 清理 `middleware/performance.go`、`controller/performance.go`、`common/performance_config.go`、`router/relay-router.go` 中的重复配置读取、死代码与默认值漂移
3. **保持核心保护语义与兼容性**：
   - 内存/磁盘过载继续全量快速熔断（503），不走大请求放行
   - CPU 过载时短请求（`< 256 KiB`）与已建立流继续优先放行
   - 管理员仍可通过现有性能设置面板查看状态并开关控制（或按选定方案平滑演进）

## 非目标

- 不修改 `common/system_monitor.go` 的 cgroup 采样口径与 90% 默认过载阈值
- 不引入新的渠道/Key 并发控制源（遵守 R42/R45 约束）
- 本分支当前阶段**仅产出问题分析与重构设计文档**，待确认方案（方案 A 保留并重写为轻量节奏门控 vs 方案 B 彻底移除队列）后再实施代码修改

## 验收标准

- [ ] 构造长耗时（如 `> 10s`）模拟上游请求的回归测试：CPU 恢复正常后，多个 `>= 256 KiB` 请求并发放行，不会被串行化卡在 `limit = 1` 或触发 `CPU queue wait timed out`
- [ ] CPU 持续过载时，短请求立刻放行；大请求在队列上限和等待上限内受控等待或快速退避（合理的 `Retry-After`）
- [ ] 非队头等待请求不再每秒轮询加锁，客户端断开或 WebSocket 取消可无竞态释放队列槽位（`go test -race` 通过）
- [ ] 网关拒绝计数与 CPU 队列完全解耦，且 `middleware/logger.go` 不再包含重复的错误统计逻辑
- [ ] `middleware/performance.go`、`controller/performance.go`、`common/performance_config.go` 的死代码与默认值不一致全部清理
