# 设计文档：`CPU queue wait timed out` 根因拆解、修复方案与代码清理清单

## 1. 故障全链路复盘

线上报错截图：
```text
azurekiln (deepseek-v4.1-flash-1214) at high reasoning answered 429 · rate limited,
and nobody else is left to ask — a failure that may pass, so it is tried again in 1.0 s,
before any of the reply reaches chatluna.
It said: azurekiln: CPU queue wait timed out
```

完整触发链（精确到源码位置）：

1. **进入队列条件**（`middleware/performance.go:31-62`）：
   - `SystemPerformanceCheck()` 检查 `overload := systemOverload()`。
   - 仅当 `overload == nil && !cpuQueue.draining.Load()` 时走快速路径 `c.Next()`。
   - 一旦发生过一次 CPU 过载（`common/system_monitor.go:81`：连续 3 次 5s 采样超过阈值，即持续 15s > 90%），第一个 `>= 256 KiB`（`admissionGiantRequestBytes`，`middleware/performance.go:20`）的请求进入 `cpuQueue.serve(c)`，并将 `q.draining.Store(true)`（`middleware/cpu_queue.go:115`）。
2. **放行后长期占槽**（`middleware/cpu_queue.go:154, 176-177`）：
   - 请求满足放行条件后执行 `q.active++`，然后 `defer q.complete(time.Now()); c.Next()`。
   - 在 `router/relay-router.go:81-116` 中，`SystemPerformanceCheck()` 位于 `Distribute()` 和 `controller.Relay()` 之前。因此 **`c.Next()` 覆盖了整个上游 LLM HTTP 请求与 SSE 流式输出的全部时间**（高推理模型常见 30s–300s）。
   - 这段时间里网关几乎不消耗 CPU，纯在等待上游网络 I/O，但 `q.active` 一直为 `1`。
3. **AIMD `limit` 永远锁死在 `1`**（`middleware/cpu_queue.go:58, 184-199`）：
   ```go
   var cpuQueue = admissionQueue{limit: 1, rejected: make(map[string]uint64)}
   ...
   func (q *admissionQueue) complete(start time.Time) {
       q.mu.Lock()
       defer q.mu.Unlock()
       q.active--
       if systemOverload() != nil || time.Since(start) > 5*time.Second {
           q.limit = max(1, q.limit/2)
           q.healthy = 0
       } else {
           q.healthy++
           if q.healthy >= q.limit {
               q.limit = min(q.limit+1, common.GetPerformanceMonitorConfig().CPUQueueMaxLength)
               q.healthy = 0
           }
       }
       q.notifyHead()
   }
   ```
   - `limit` 初始值是 `1`。
   - 只要上游请求耗时 `> 5s`，`complete()` 就把 `limit` 减半并清零 `healthy`。对于长上下文 / 高推理 LLM 请求，**100% 会超过 5 秒**，因此 `limit` 永远不可能涨到 `2`。
4. **亚稳态 `draining` 活锁**（`middleware/cpu_queue.go:91-102`）：
   ```go
   func (q *admissionQueue) notifyHead() {
       if head := q.waiting.Front(); head != nil {
           ...
       } else if q.active == 0 {
           q.draining.Store(false)
           q.limit, q.healthy = 1, 0
       }
   }
   ```
   - 即使 CPU 采样在 5 秒后已经恢复正常（`systemOverload() == nil`），只要当前仍有 1 个大请求在流式输出（`q.active == 1`）或队列非空（`q.waiting.Len() > 0`），`q.draining` 就保持 `true`。
   - 新到达的每一个 `>= 256 KiB` 请求都会因为 `cpuQueue.draining.Load() == true` 被强制塞进 `cpuQueue.serve(c)`，然后卡在 `blocked := !head || q.active >= q.limit || overload != nil`（`q.active == 1 >= q.limit == 1`）。
   - 结果：**一次瞬时 CPU 过载就能让整个网关对所有大请求永久降级为全局并发度 = 1 的串行队列**，直到某段时间内恰好没有任何大请求到达且当前请求刚好结束。
5. **60 秒超时 + `Retry-After: 1` 重试风暴**（`middleware/cpu_queue.go:111, 170-172`）：
   - 默认 `CPUQueueMaxWaitSeconds = 60`（`common/performance_config.go:24`）。只要前面 1–2 个推理请求耗时超过 60 秒，后面排队的请求就会全部超时返回 `429 Too Many Requests` + `Retry-After: 1` + `"CPU queue wait timed out"`。
   - 客户端按 `Retry-After: 1` 在 1 秒后立刻重试，重新进入队列尾部，进一步延长 `q.waiting.Len() > 0` 的时间，形成正反馈死循环。
6. **单元测试为何没有拦住这个 bug**（`middleware/long_context_admission_test.go:535-583`）：
   - `TestAdmissionCPUQueueRecovery` 使用 `synctest` 且 handler 立刻返回（耗时 `0ms`，远小于 `5s`），从未覆盖真实 LLM 请求耗时 `> 5s` 的场景，因此 `limit` 在测试中顺利增长，掩盖了生产环境必现的锁死问题。

---

## 2. 现有代码中的「屎山」与技术债盘点

除上述致命故障外，PR #159 及其周边准入控制/日志代码存在以下结构性问题，需要一并清理：

| # | 位置 | 问题描述 | 影响 |
|---|---|---|---|
| 1 | `middleware/cpu_queue.go:18-88` | **职责混杂的全局单例 `cpuQueue`**：把「CPU 准入排队状态」和「全局网关拒绝计数器 `rejected map[string]uint64`」塞在同一个结构体与同一把 `mu` 锁下 | 即使关闭 `cpu_queue_enabled`，所有路由的 401/403/429/400 统计仍争抢 `cpuQueue.mu`；且单例无 reset，测试间状态互相污染 |
| 2 | `middleware/cpu_queue.go:126-152` | **非队头 1 秒忙轮询**：队列中所有等待 goroutine（最多 64–1024 个）每秒都被 `timer.Reset(min(remaining, time.Second))` 唤醒加锁检查，但非队头永远无法放行 | CPU 过载期间反而增加锁争用与调度开销 |
| 3 | `middleware/logger.go:18-22`<br>`middleware/request_log.go:30-59`<br>`middleware/performance.go:146` | **网关未读拒绝统计散落在 3 个中间件中且逻辑重复**：`RouteTag("relay")`（在 `logger.go` 里）与 `RequestLogDiagnostics()` 重复判断 `unrecordedRelayError && channel_id == 0 && !RequestBodyReadAttempted`，依赖 3 个隐式 Gin Context 字符串 key 协调 | 维护困难，职责倒置（日志标签中间件掺杂指标计数） |
| 4 | `middleware/cpu_queue.go:33-56`<br>`relay/responses_websocket.go:108, 199-219, 296-306` | **自定义 `AdmissionWait` 取消机制与脆弱跨协程写入**：为了单个 WebSocket 场景绕开标准 `context.WithCancel`；`state.cancelEventID` 在读协程写入（`responses_websocket.go:202`）、在 worker 协程读取（`responses_websocket.go:298`），没有独立锁保护，仅靠 channel 时序隐式保证 | 容易在超时/断连竞态下触发数据竞争，且增加阅读与维护负担 |
| 5 | `middleware/performance.go:49-60` | **单次请求内重复读取配置、分支啰嗦**：`common.GetPerformanceMonitorConfig()` 在 `SystemPerformanceCheck` 中被读两次，进 `serve()` 又读两次 | 控制流冗余，存在同一次请求读到前后不一致配置快照的边界 |
| 6 | `middleware/performance.go:128-137` | **死代码 `checkSystemPerformance()`**：生产代码零调用，仅被 `middleware/long_context_benchmark_test.go:135` 调用 | 误导阅读者以为存在第二条过载检查路径 |
| 7 | `controller/performance.go:114-121` | **无效赋值**：先用 `systemStatus.DiskUsage` 构造 `diskSpaceInfo`，下一行立刻用 `common.GetDiskSpaceInfo()` 覆盖；且 `PerformanceConfig` 结构体遗漏了 `CPUQueue*` 字段 | 代码冗余，API 返回结构不对称 |
| 8 | `common/performance_config.go:26` vs<br>`setting/performance_setting/config.go:44` | **默认阈值漂移**：`common` 初始化 `DiskThreshold: 90`，`performance_setting` 初始化 `MonitorDiskThreshold: 95` | 测试或未触发 `syncToCommon()` 的包级初始化行为不一致 |
| 9 | `router/relay-router.go:68-70` | **无请求体的 `GET /pg/channels*` 挂载了 `SystemPerformanceCheck()`** 而非 `SystemPerformanceCheckNoBody()` | 与其他无体路由不一致 |
| 10 | `common/system_monitor.go:130` | `exceedsThreshold` 使用 `int(usage) > threshold` 截断浮点小数（`90.9%` 截断为 `90`，不触发 `> 90`） | 语义与阈值展示轻微偏差（可统一为 `usage >= float64(threshold)` 或保持显式说明） |

---

## 3. 修复与重构方案对比

核心原则：**CPU 准入控制只能约束「网关本地 CPU 入口压力」，绝对不能跨 `c.Next()` 约束「上游 LLM 网络 I/O 并发」。**

### 方案 A（推荐）：改为「无 `active` 持锁的轻量节奏门控（Paced Admission Gate）」+ 彻底解耦清理

保留「CPU 过载时短暂排队等待而非直接 503」的用户能力（R68），但**彻底删除 `active` / `limit` / `healthy` / `5s AIMD` 状态机**：

1. **准入队列只做两件事**：
   - **CPU 过载期间（`systemOverload() != nil`）**：新来的大请求（`>= 256 KiB`）进入有界 FIFO 队列等待，直到 `systemOverload() == nil`、等待超时或客户端断开。
   - **CPU 恢复后（`systemOverload() == nil`）**：**不等待前序请求的 `c.Next()` 结束**，而是按固定短间隔节奏（例如每 `100ms`–`250ms` 放行 1 个队头，即 4–10 req/s 的本地解析速率）把积压的队头快速排空；一旦 `waiting.Len() == 0`，立即将 `draining` 置为 `false`，后续请求恢复零开销直通。
   - 为什么这样最干净？
     - 网关对单个 2.5 MB 请求的本地 CPU 解析/过滤开销在几十到几百毫秒级别；放行后进入上游 HTTP/SSE 等待就不占 CPU 了。
     - 恢复期以固定短间隔排空既防止 64 个排队大请求在同一毫秒惊群把 CPU 再次打满，又**完全与上游 LLM 耗时（5s 还是 500s）解耦**，从根本上杜绝活锁。
2. **消除非队头 1 秒忙轮询**：
   - 只有队头（`head`）需要等待 CPU 恢复/节奏 tick（例如 `500ms` 或 `1s`）；非队头只监听 `<-wake`、`<-deadlineTimer.C` 和 `<-ctx.Done()`，零无效唤醒。
3. **修正 `Retry-After`**：
   - 队列满或等待超时时，返回 `Retry-After: 5`（与 `systemMonitorInterval = 5s` 采样周期对齐），避免客户端 1 秒高频重试打爆队列。
4. **统计字段简化与兼容**：
   - `AdmissionStats` 保留 `depth`、`oldest_wait_ms`、`last_wait_ms`、`rejections`；`limit` 字段可移除或固定反映当前状态/配置上限（同步更新前端 `performance-section.tsx` 展示，避免继续展示误导性的 `limit = 1`）。

### 方案 B（极简备选）：直接移除 CPU 排队机制，回归直接熔断 + 热路径优化

如果决定在 2C2G 单节点上不做服务端排队（随着 R7/R8/R9/R10 热路径 CPU 优化落地，本身不再轻易触碰 90% CPU 线）：

1. 删除 `middleware/cpu_queue.go`、3 个 `cpu_queue_*` 设置项、前端队列配置表单与 E2E 用例，以及 `relay/responses_websocket.go` 中的 `AdmissionWait` 侵入代码。
2. `SystemPerformanceCheck()` 回归简洁的 R11 逻辑：
   - 内存/磁盘过载 → 立即 `503`
   - CPU 过载 → 短请求（`< 256 KiB`）放行，大请求立即 `503`（附带 `Retry-After: 5`），不挂起连接。
3. 保留独立的网关拒绝计数器（R70 需求）。

### 方案对比

| 维度 | 方案 A（轻量节奏门控） | 方案 B（移除队列） |
|---|---|---|
| 彻底修复 `CPU queue wait timed out` 活锁 | 是（完全解耦 `c.Next()` 与上游耗时） | 是（无队列） |
| 满足 R68「CPU 过载时短暂保活等待」 | 是 | 否（直接 503） |
| 代码复杂度 | 极低（`cpu_queue.go` 可从 200 行缩减至 ~100 行，无 AIMD/active 状态） | 最低（删净相关代码） |
| 前端/配置兼容性 | 100% 兼容现有设置项与数据库已有配置 | 需下线 3 个设置项与对应前端/i18n |

**推荐采用方案 A**；若后续确认完全不需要排队能力，也可直接按方案 B 裁剪。

---

## 4. 清理屎山的具体重构清单（方案 A / B 通用）

### 4.1 拆分网关拒绝计数器（`middleware/gateway_metrics.go`）
- 新建轻量文件 `middleware/gateway_metrics.go`（约 40 行），独立管理网关级拒绝计数：
  - 使用独立结构体 + 专用互斥锁（或固定枚举的 `atomic.Uint64`），对外提供 `recordGatewayRejection(c *gin.Context, reason string)` 和 `GetGatewayRejections() map[string]uint64`。
  - 提供包内 `resetGatewayMetricsForTest()`（仅测试文件可见）以消除测试间全局状态污染。
- `cpuQueue` 不再持有 `rejected` map。

### 4.2 收敛未读网关拒绝统计（消除 `logger.go` 中的重复逻辑）
- `middleware/logger.go` 的 `RouteTag` 回归纯职责：只负责给 Gin Context 打 `route_tag`，不再调用 `unrecordedRelayError` / `countUnreadGatewayRejection`。
- 统一在单处（例如 `RequestLogDiagnostics` 或专门的轻量前置中间件，挂载在 `TokenAuth` 之前）处理「鉴权/限流前已 abort 且未读请求体」的拒绝计数，只判断一次。

### 4.3 清理 `relay/responses_websocket.go` 的 `AdmissionWait` 竞态隐患
- 用标准 `context.WithCancel(s.ctx)` 替代自定义 `AdmissionWait`（若采用方案 A）：
  - 在队列等待期间，收到合法 cancel 控制帧时在互斥锁下记录 `cancelEventID` 并触发 turn-level `cancelWait()`（只传给准入阶段使用的子 context 或保留受 `atomic.Bool` 保护的状态），彻底消除无锁读写 `state.cancelEventID` 与 `wait.cancelled` 的潜在 data race。
  - 若采用方案 B，直接删除 `AdmissionWait` 相关全部改动。

### 4.4 清理 `middleware/performance.go`、`controller/performance.go` 与配置漂移
- `middleware/performance.go`：
  - 在 `SystemPerformanceCheck()` 中只调用一次 `cfg := common.GetPerformanceMonitorConfig()`，拉平分支（遵循 `AGENTS.md` 扁平早返回规范）。
  - 删除无生产调用的 `checkSystemPerformance()`，将 `middleware/long_context_benchmark_test.go` 改为直接调用 `systemOverload()` 或 `SystemPerformanceCheck()`。
- `controller/performance.go`：
  - 删除第 114–120 行被立即覆盖的冗余 `diskSpaceInfo` 初始化代码。
  - 视方案 A/B 补齐或对齐 `PerformanceConfig` 字段。
- `common/performance_config.go`：
  - 将 `DiskThreshold` 默认值统一为 `95`，与 `setting/performance_setting/config.go:44` 对齐。
- `router/relay-router.go:68-70`：
  - 将 `GET /pg/channels`、`/channels/options`、`/channels/selected` 改为 `SystemPerformanceCheckNoBody()`。

---

## 5. 实施与验证计划（待方案确认后执行）

1. **先补红测（Tests-First）**：
   - 在 `middleware/long_context_admission_test.go` 新增回归用例：
     - **长耗时上游不锁死**：模拟 2 个 `>= 256 KiB` 请求，首个请求上游耗时 15s（`> 5s`）；CPU 恢复后，第 2、3 个请求必须在节奏间隔内立刻放行进入 handler，不得等待第 1 个请求结束，更不得触发 `CPU queue wait timed out`。
     - **恢复后自动退出 `draining`**：队列排空后即使仍有长流式请求在运行，`draining` 必须立即为 `false`，新请求零排队直通。
     - **非队头无轮询 + 并发竞态检测**：`go test -race ./middleware/... ./relay/... ./controller/...`。
     - **验证 `Retry-After`**：队满/超时返回合理退避值（如 `5`），不再返回 `1`。
2. **落地代码重构**：按第 3、4 节顺序分提交实现（先解耦计数器与清理死代码，再重写/移除排队逻辑）。
3. **端到端核验**：
   - 后端：`go test -race ./middleware/... ./common/... ./controller/... ./relay/...`
   - 前端（如涉及统计面板字段变更）：`bun run test` + `bun run i18n:sync` 检查。
