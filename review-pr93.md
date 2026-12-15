# PR93 独立只读代码审查

## 结论

**未发现确定 bug。** 没有需要按 `file:line — 触发条件 — 结果` 报告的问题，也没有最小修复请求。

- 工作树：`E:/MyNewProjects/Temp/new-api-main-log-retention-20261211`。
- 审查 head：`b586631c11cba947373c5a567acd7211e1239c69`。
- 基线：`82bf991dad7cf644e4d4e287b63d989edb8e0d08`。
- GitHub PR93 与本地完整 diff 一致：仅 `model/log_format_test.go`，+8/-1。生产实现、schema、迁移、workflow 没有变化。

## 合同核对

### 1. Count=0 和逻辑容量=0 是维护完成后的真实可观察结果

`model/log_format_test.go:665-675` 保留 `state == "reusable"`，随后通过数据库重新读取：

- `db.Model(&LogRequestDetail{}).Count(&remaining)` 读取实际日志库表的可见行数，不是内存计数、缓存或模拟结果；错误先由 `require.NoError` 阻断。
- `logRequestCapacityUsage(t.Context())` 在 `model/log_request_capacity.go:57-67` 对当前 `LOG_DB.log_request_details` 执行 `COALESCE(SUM(captured_bytes), 0)`。这是剩余原始捕获字节的逻辑计量，不是 `pg_total_relation_size` 或压缩后文件分配。查询失败不会被当成零通过。
- `LogRequestDetail` 没有软删除字段（`model/log_request_detail.go:147-157`）；本 fixture 先向空的独立库写入一个约 5.38 MiB 的真实 payload，再要求 `deleteRequestContentDetail` 成功（测试 `:575-617`）。PostgreSQL 删除使用真实 GORM DELETE（`model/log_request_detail.go:750-764`），调用结束后才运行维护和两次读取。
- `runRequestLogStorageMatrix` / `useRequestLogTestStores`（测试 `:1219-1257,1322-1334`）明确使传入 `db` 与 `LOG_DB` 指向同一个日志库句柄。共享模式 `DB == LOG_DB`；独立模式主库另建，但新增容量查询仍访问日志库。每个分支创建独立数据库、单连接并顺序执行，未用未提交事务或后台 writer 伪造空表状态。

因此新断言准确保护“维护不恢复已删除 payload，保留的物理分配不计入逻辑容量”。它们不把 SQL 可见行数或逻辑 SUM 冒充物理文件缩小，也不承诺通过这些断言证明 PostgreSQL 空闲页位图或未来插入复用率。

### 2. PostgreSQL 16 的普通 VACUUM 不保证物理缩小

已直接读取官方 PostgreSQL 16 文档：

- https://www.postgresql.org/docs/16/sql-vacuum.html — Description、TRUNCATE 和 Notes：普通 VACUUM 使空间可复用，通常不归还 OS；尾页截断是尝试行为，要求 ACCESS EXCLUSIVE 锁；VACUUM FULL 是另外的整表重写；VACUUM 不能放在事务块内。
- https://www.postgresql.org/docs/16/routine-vacuuming.html#VACUUM-FOR-SPACE-RECOVERY — §25.1.2：只有尾页完全空闲且容易取得排他锁的特殊情况下，标准 VACUUM 才向 OS 归还空间。

实际生产路径 `model/log_request_capacity.go:347-351` 在事务外执行 `VACUUM (ANALYZE) "log_request_details"`，错误返回 failed，成功返回 reusable。PR 没有改成 VACUUM FULL、TRUNCATE、重试或重建表。

`model/log_storage.go:42-43` 读取 `pg_total_relation_size(to_regclass(?))`，包括 relation/index/TOAST 分配。测试仍在维护前后读取并记录该数值（`:609-615,659-664,739`），只删除“必须缩小”的错误前提，没有把实际物理大小伪装成零。

完整读取 `main-retention-postgres-48680000442.md` 及其所指原始 job log `:72418-72477`。失败确为 PostgreSQL16.16 shared/released_upgrade 的旧断言：before=5947392、after=5988352、state=reusable；不是维护返回错误。无需把未记录的服务器内部截断原因当成新的已知事实。

### 3. SQLite / MySQL / ClickHouse 分支没有变化

对修改前完整函数 `:564-734` 和修改后完整函数 `:564-741` 精确比较：新函数等于旧函数仅替换 PostgreSQL 的单条 shrink 断言；函数外整个文件前缀、后缀保持一致。

保留的物理断言包括：

- SQLite `:631`：普通 VACUUM 后真实 `PRAGMA page_count` 必须减少。
- SQLite `:648-650`：incremental vacuum 后真实 page_count 必须减少，freelist 必须清零；共享 writer 延迟检查也保留。
- ClickHouse `:678`：真实 active parts `bytes_on_disk` 必须减少；pending_parts 状态、inactive parts 不伪报回收、维护调用次数限制全部保留。
- MySQL `:696-736`：file-per-table 的真实 tablespace allocation 必须减少；general/shared tablespace 返回 reusable；5.7.8 语法与全局默认开关场景全部保留。
- before>0、两次 migration、真实 payload、维护无错误和物理前后读数均保留。

CI `.github/workflows/ci.yml:796,931,940-953` 继续执行同一个 retention/capacity/reclamation/publication selector、三种关系库及 ClickHouse 拓扑，以及最小 MySQL5.7.8 的必需分支；本 PR 没有改选择器或跳过测试。

## 读取与验证范围

完整读取：PR diff、研究报告、被改测试完整文件及前后完整函数、`log_request_capacity.go`、`log_storage.go`、`log_request_detail.go`、矩阵 fixture/helper、相关 CI 调用上下文、数据库/日志规范和 billing 规则。

只读验证结果：

- `FUNCTION_ONLY_EXACT_REPLACEMENT=True`。
- `UNMODIFIED_FILE_PREFIX=True`；`UNMODIFIED_FILE_SUFFIX=True`。
- 所有上述非 PostgreSQL 物理断言在前后函数中均存在。
- `git diff --check 82bf991d..b586631c`：通过。
- 入场与检查后 tracked 工作树均无变更；已有 untracked `pr-body.md` 保留。本报告是唯一新增文件。

关键文件 SHA256：

| 文件 | SHA256 |
| --- | --- |
| `model/log_format_test.go` | `A4097DE8F55D1C8FC417E2D3A9489B12F20F61A6BF407FA25EBED9BAB03F5CF3` |
| `model/log_request_capacity.go` | `60BDBAE73100B1219929834BE7FA9C01FE26573E5681F75CE5B683C88634EC05` |
| `model/log_storage.go` | `0EB03208AD7DA5EC5304F25B161B8C997FF1B359FE4BB259C5A2265E467D0D2D` |
| `model/log_request_detail.go` | `45C5B6441EB6AC81B767E4B34EAD88DB90ED433E5F78D2F5C7B0F090D502EA96` |

未执行本机产品、测试、构建、格式化或数据库命令，未执行 Git 写操作，未修改源码、任务或已有报告。本结论为精确 head 的代码审查，不替代该 head 的实际 hosted 数据库验证。

STATUS: DONE
