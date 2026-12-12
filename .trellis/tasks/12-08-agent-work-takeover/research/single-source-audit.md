# R45 只读审计：同一个值、状态或列表，为什么会对不上

已完成。共整理 **17 项问题或口径差异**。其中 A02 有用户已报告的线上现象；A10 有 R46 的相关线上报错记录，但这次没有重放该报错。其余按源码列出具体触发条件，统一标为潜在问题，不当作生产事故。

审计人：Pi `wAC:pX`。接收人：root Codex `wAC:pR`。报告时间：2026-12-12 04:00 +08:00。

源码最终基线：`234f4496595a7901a1f4efc4964254613742c7d1`。从 `pX-checkpoint.md` 和 `pX-audit-20261212-023947.md` 接续，保留草稿十二条线索为 A01–A12，补查剩余调用链及 A13–A17。恢复后的主线增量已检查：#83 改分组模型展示、#87 改隐藏渠道筛选；后来的 #103 是并发 drain 修复，不改变本文非并发结论。逐项复核基线 `7177ce9fb` 到最终基线只增加账号交接及 Playground/侧栏需求记录，未再改产品源码。未合入 PR、其他工作树 WIP 不算主线已修复。

会话证据：root 本轮核实当前 session 为 `01a26690-88f4…`，2026-12-12 03:57:42 的单请求 `input=45134`、`cacheRead=600758`，合计 **645892**。这是 root 对当前请求的核证，不是累计 UI 计数。旧草稿的 `01a26649-73e6-7183-84ff-64e890121493` 及其中 834984、646286、681142 全部属于已结束会话的历史记录，不能作为当前会话证明；外部旧草稿相应段落也已更正为历史。

这次只读取源码、已有测试、任务记录及 Git 差异；只在指定临时目录写报告。没有修改仓库文件，没有运行产品、测试、构建、数据库、浏览器或生产管理请求。本文的“潜在”指源码上存在可到达的条件，不代表执行过复现。文中 `file:line` 均相对仓库 `E:/MyNewProjects/My2KProjects/new-api/`。

“存了几份”按同一业务数据的持久记录、缓存和重复计算分别说明；用户钱包、API 令牌限额、渠道本地预算、上游余额是四种不同账户，不能硬凑成一份余额。用量事实及其可重建汇总也不是天然有问题：真正的问题是读者换了来源、派生规则不同、漏同步，或者失败后仍说已经同步。

## 先看清单

| 编号 | 用户看到什么 | 对不上的主要原因 | 证据性质 |
| --- | --- | --- | --- |
| A01 | 分组列表、倍率 | 同一个倍率有新旧两个可持久化 option key | 潜在，配置入口可制造冲突 |
| A02 | 删除分组后，模型路由仍列出它 | 配置分组与渠道/abilities 的分组引用各管各的 | 已报告，R43 |
| A03 | 相同渠道权重的分流结果 | 缓存路径和数据库路径用了不同抽签公式 | 潜在，正常配置即可触发 |
| A04 | 同步后的模型列表 | channels.models 与 abilities 分两次提交 | 潜在，中间失败后留下分歧 |
| A05 | “节点已同步”、当前路由和价格 | 子数据加载失败没有传给同步确认 | 潜在，失败可被确认成成功 |
| A06 | 钱包余额、令牌余额、已用额度 | SQL、Redis、内存待写增量之间切换依据 | 潜在，缓存故障或批量写丢失 |
| A07 | 邀请额度转钱包后的余额 | 只增加 SQL，漏了现有 Redis 余额 | 潜在，正常转入即可触发 |
| A08 | API 令牌“启用”标签 | 标签读存储 status，使用时另算到期和耗尽 | 潜在，正常到期即可触发 |
| A09 | 模型成功率、延迟、吞吐量 | 查询拼 SQL 与本节点热数据，没读已写的共享 Redis | 潜在，多节点当前桶不同 |
| A10 | 亲和命中、绑定渠道及缓存命中统计 | 绑定只在缓存中，日志不是恢复源，且没绑定 Key | R46 有相关报错；具体归因未重放 |
| A11 | 日志总额、看板、渠道详情“消耗额度” | 留存日志、耐久事实、旧看板及旧累计列混用 | 口径差异已由代码确定；故障场景为潜在 |
| A12 | 倍率价格与实际美元费用 | 前端固定乘 2，后端按可配置 QuotaPerUnit 换算 | 潜在，非默认单位即可触发 |
| A13 | 渠道详情的“分组能用哪些模型” | 前端又写了一套权限推算，漏空白名单和模型映射 | 潜在，正常配置即可触发 |
| A14 | 按标签把权重改成 0 | channels 接受指针 0，abilities 的普通数值 0 被 ORM 跳过 | 潜在，正常界面操作即可触发 |
| A15 | 按标签改模型/分组/映射后的模型清单 | 用不带 Key 的列表快照重建 abilities；映射单改又不重建 | 潜在，正常界面操作即可触发 |
| A16 | 渠道已启用/已禁用，但模型目录不同步 | 部分旧状态入口分别提交 channels 与 abilities | 潜在，第二步失败即可触发 |
| A17 | `/v1/models` 列表和单模型详情 | 列表读实时可见目录，详情读编译时常量表 | 潜在，正常自定义模型即可触发 |

## A01：分组倍率有两套可保存的名字

**用户看到的是什么。** 设置页里的一个分组及其倍率，例如 `vip = 2`；转发也应使用这个值。

**存了几份、谁读哪份。**

- 同一分组倍率有两个独立持久化槽位，可以存成 `options[GroupRatio]` 和 `options[group_ratio_setting.group_ratio]` 两行；跨组倍率也有 `GroupGroupRatio` / `group_ratio_setting.group_group_ratio` 两行。新旧入口指向同一个运行时 map：`setting/ratio_setting/group_ratio.go:18`、`:26`、`:30`、`:45`、`:51`。
- 每个节点还有自己的 `common.OptionMap` 原始字符串和解析后的倍率 map。初始化同时导出旧名及分层配置名：`model/option.go:186`、`:187`、`:217`；旧名走 `model/option.go:1014`，新名走 `:1063`、`:1087`。
- 设置 API 读 OptionMap：`controller/option.go:84`。分组编辑器继续写旧键：`web/src/features/system-settings/models/ratio-settings-card.tsx:437`。转发读解析后的 map：`relay/helper/price.go:36`；分组选项读该 map 的键：`controller/group.go:45`。
- 全量加载逐行应用 options，查询及循环没有新旧别名的优先级裁决：`model/option.go:42`、`:233`、`:260`。

**怎么对不上。** 先保存新键 `{"vip":1}`，再在现有设置页保存旧键 `{"vip":2}`。本节点立即使用 2，但下一次全量加载又会应用两行；最终值取决于最后应用哪行。OptionMap 还会保留两个不同原文，所以设置读取值和转发所用值也能不同。即使只存旧键，启动时导出的新键原文也不会随着旧键每次保存自动更新。

**是否出过问题。** 潜在；没有本次生产配置中同时存在冲突别名行的证据。它和 A02 是两个独立问题。

**建议以哪份为准。** 以现有编辑器使用的 `GroupRatio` / `GroupGroupRatio` 为唯一持久键；其他名字只转到同一入口，不再独立存值。

## A02：删除分组定义，并不会清掉各处对它的引用

**用户看到的是什么。** 在分组设置删除 `claude`，模型路由页仍列 `claude`。

**存了几份、谁读哪份。** 这里有一份“分组定义”，以及至少六类引用/派生视图，不能只改其中一个列表就假定其他地方已删除。

- 分组定义、倍率来自 options 的 GroupRatio 和每节点倍率 map：`setting/ratio_setting/group_ratio.go:62`、`:66`。`/api/group/` 读这个定义：`controller/group.go:45`。
- 渠道分组来自 `channels.group`，分组模型白名单来自 `channels.settings.group_models`：`model/channel.go:56`、`:906`；abilities 把它展开成每个 group/model/channel 的行：`model/ability.go:23`、`:300`。
- 路由页 API 收集的是所有 abilities.group，包含禁用能力：`model/model_channel_priority.go:189`、`:197`。浏览器再把各模型的 groups 合并为下拉框：`web/src/features/models/components/model-routing-section.tsx:222`；卡片的范围还合并保存的 override scopes：`web/src/features/models/components/model-key-route-card.tsx:80`。
- 用户归属仍存 `users.group`：`model/user.go:116`；令牌选组存 `tokens.group`，自定义 Auto 顺序存 `tokens.auto_groups`：`model/token.go:17`。全局 Auto、UserUsableGroups、GroupLevels、特殊可用组也是独立 option 引用；使用时组合规则见 `service/group.go:15`、`:23`、`:74`、`:93`。
- 定价页从 abilities 得到 enable_groups：`model/pricing.go:250`；可见性另读用户可用组：`controller/pricing.go:38`。用户组选择接口会与定义取交集：`controller/group.go:63`。显式令牌组在请求鉴权时检查定义是否还存在：`middleware/auth.go:640`。
- 路由缓存从渠道当前 group、公开 Key 模型和白名单重新生成：`model/channel_cache.go:323`；浏览器还有独立查询结果。

**怎么对不上。** 从 GroupRatio 删掉 `claude`，但渠道 group 字符串和 abilities 仍含它：分组设置不显示，路由页还显示。显式选了该组的令牌会被“分组已废弃”检查挡住。空令牌组继承用户组是另一条路径，不能把这些残留引用当成已统一删除。`GetGroupRatio` 对不存在的组返回 1：`setting/ratio_setting/group_ratio.go:79`。

**是否出过问题。** 已报告。`.trellis/tasks/12-08-agent-work-takeover/prd.md:150` 的 R43 记录：配置只有 default、vip、svip、ultra、ultramax，但 abilities 还含 claude、deepseek、gpt、kiro。这是用户的线上现象记录，不是本次重新查询生产库。#83 的合并展示及供应商筛选都不等于修复此问题。

**建议以哪份为准。** 所有“当前可选分组”以 GroupRatio 的定义为准；渠道、用户、令牌的旧引用保留并明确标为失效，不自动删除已保存路由。

## A03：同一个权重，开缓存和关缓存分流不一样

**用户看到的是什么。** 两个相同优先级渠道的权重及实际分流比例。

**存了几份、谁读哪份。**

- 权重存 `channels.weight`，再抄到 `abilities.weight`：`model/channel.go:47`、`model/ability.go:29`、`:322`；缓存持有渠道对象：`model/channel_cache.go:282`。
- 普通首选路由在关内存缓存时走 `GetChannel`，按每条 ability 的 `weight + 10` 抽签：`model/channel_cache.go:442`、`model/ability.go:193`。
- 开缓存时按渠道 weight 抽签；全为 0 才等权，低平均权重做等比例放大：`model/channel_cache.go:525`。
- “避开已失败渠道”及用户绑定渠道又复用缓存那套公式，连关缓存时也如此：`model/channel_constraint.go:29`、`:110`；`model/channel_cache.go:86`、`:120`。首选和重试都可经 `service/channel_select.go:424` 到达这些入口。

**怎么对不上。** 同优先级 A=0、B=100。缓存路径 A 的抽中区间是 0；数据库首选路径给 A 10、B 110，A 仍会被选到。数据库路径还使用 `weight <= 0` 判命中，不能把它的精确概率直接写成 10/120。无需容量饱和、队列或同时发请求就存在差异。Redis 开启时启动会强制内存缓存：`main.go:84`，所以修改部署缓存方式也会改变分流语义。

**是否出过问题。** 潜在；本次没有做流量抽样。源码已足够确定两种算法不等价。

**建议以哪份为准。** 以渠道持久权重为源，首选、重试、绑定渠道共用一个权重算法；缓存只提供数据，不另定规则。

## A04：上游模型同步先改渠道，再另写 abilities

**用户看到的是什么。** “已添加模型 m-new”，渠道详情也有它，但模型广场或客户端模型列表没有它。

**存了几份、谁读哪份。**

- 上游返回列表先成为检测候选，存 `channels.settings` 的 last_detected / last_removed / ignored 等字段：`controller/channel_upstream_update.go:1118`。这是候选集，不是已发布权限。
- 确认/自动同步后，已配置目录在 `channels.models`；公开目录在 `abilities.model`；各节点路由另有 `group2model2channels` / `channelsIDM`。定义及读者分别见 `model/channel.go:55`、`model/ability.go:23`、`model/channel_cache.go:23`。
- 同步第一步通过 `UpdateChannelOtherInfoLocked` 提交 channels.models：`controller/channel_upstream_update.go:1136`；自动同步之后才重新加载并 `UpdateAbilities(nil)`：`:1213`、`:1217`、`:1222`。手工应用同样分开：`:1692`、`:1701`。
- 渠道详情读 channels；`/v1/models` 读 abilities：`controller/model.go:267`、`service/group.go:128`；公开价格也读 abilities：`model/pricing.go:219`；缓存全量刷新按 channels 的模型重建：`model/channel_cache.go:330`。

**怎么对不上。** 添加 m-new 的 channels 提交成功，随后加载失败、abilities 写失败或进程退出。以后重做检测，m-new 已属于当前 channels.models，不再算新增，不能保证自动补上缺的 ability。成功全量缓存刷新也不修 SQL abilities，因此缓存节点可路由、列表仍不列出；关缓存节点的普通路由还依赖 abilities。

**是否出过问题。** 潜在故障。普通渠道编辑已有同事务发布保护：`model/channel_publication.go:499`、`:565`；`controller/channel_publication_test.go:63` 有对应回归。不能因此推断上游同步也有相同保护。

**建议以哪份为准。** 已确认的渠道模型及 Key/组权限为源，同一事务提交其 abilities 派生结果，再发布对应版本。

## A05：节点显示“已同步”，但有的子数据仍是旧的

**用户看到的是什么。** 节点同步页全绿、模型路由编辑页显示新顺序，实际请求仍走旧顺序；设置页显示新值但程序按旧值运行。

**存了几份、谁读哪份。** 通用链路有四层：业务 SQL → 每节点内存 → `system_tasks` 的目标 revision → `system_instances.info.sync` 的已应用声明。`model/system_sync_task.go:14`、`:48`、`:69` 和 `service/node_sync.go:32`、`:157`、`:260` 定义了这条链。回调返回 nil 就推进声明：`service/node_sync.go:194`。

以下三处把失败藏在 nil 里：

1. **路由。** SQL 是 `model_channel_priorities`、`model_key_routes`，内存是 `modelChannelPriorityIndex`、`modelKeyRouteIndex`。读者为 `model/model_channel_priority.go:120`、`model/model_key_route.go:182`。`model/channel_cache.go:354`、`:358` 读取失败只写日志；`:401` 保留旧索引，首次失败则用空索引；最后仍成功返回。管理页直接读 SQL：`model/model_channel_priority.go:502`、`model/model_key_route.go:581`。
2. **一般配置。** SQL 原文和 OptionMap 是一份值，真正执行的 struct/map 又是一份。`model/option.go:723` 先更新 OptionMap，`:1087` 调解析器却不处理错误；解析器的无效布尔/数值/JSON分支直接 continue，最后返回 nil：`setting/config/config.go:204`、`:250`、`:272`。全量加载也只记单项错误后继续：`model/option.go:276`。前端还会把布尔原文另算一次：`web/src/features/system-settings/hooks/use-system-options.ts:45`。
3. **模型与公开价格。** models topic 调 `RefreshPricing()` 后无条件返回 nil：`main.go:143`。`model/pricing.go:219` 的 abilities 读取失败只 return，metadata / vendors 读取错误在 `:226`、`:235` 直接忽略。缓存能保留旧值，或者用缺失 metadata 的结果重新生成；节点确认仍推进。

**怎么对不上。** B 节点同步时只有 model_key_routes 查询失败，其他渠道行加载成功，B 会保留旧顺序却确认新 revision。此后 3 秒 topic 轮询不会为同一 revision 再试；独立的全量定时刷新仍会重试，默认 60 秒，不应说成永远不刷新。

配置的具体输入是通过普通设置 API 写 `perf_metrics_setting.enabled = "yes"`。这个键没有严格布尔校验：`controller/option.go:194`、`model/option.go:307`。SQL、OptionMap 都显示 yes，API 可返回成功；Go 布尔解析跳过后保留原来的 true，前端则将其显示为 false。无效原文不改正，周期重载也不能使三者一致。

模型例子是隐藏 m 的 metadata 已保存，B 刷价时 metadata 查询失败，却按没有 metadata 生成价格目录；新 revision 的“已同步”不是已加载隐藏规则的证明。

**是否出过问题。** 潜在。现有 `service/node_sync_test.go:126` 覆盖 channels、Key 投影、abilities 加载失败，未覆盖上面两个路由索引表；不是说所有 reload 失败都被吞了。

**建议以哪份为准。** 同步成功只代表一整份已验证快照真正发布；任一必要子读取/解析失败都保留旧快照并返回失败，声明不能先推进。

## A06：钱包和令牌额度的依据在 SQL、Redis、内存待写增量之间切换

**用户看到的是什么。** 钱包余额、API 令牌剩余额度、已用额度，以及“余额足够还是不足”。

**存了几份、谁读哪份。** 每种额度分别有以下三份状态，另有浏览器的接口快照：

- 钱包存 `users.quota`，累计消费存 `users.used_quota/request_count`：`model/user.go:116`、`:1381`、`:1569`。令牌限额独立存 `tokens.remain_quota/used_quota`：`model/token.go:17`。
- Redis 钱包在 `user:<id>` 的 Quota；令牌在 `token:<HMAC(key)>` 的 RemainQuota / UsedQuota：`model/user_cache.go:63`、`model/token_cache.go:28`。热余额由 Lua 原子更新：`model/quota_reserve.go:19`、`:43`。
- 批量模式把尚未落库的正负增量放在各进程 `batchUpdateStores`：`model/utils.go:25`、`:44`；命中 Redis 的预扣只入队：`model/quota_reserve.go:107`、`:122`。
- 转发先从缓存读钱包：`service/billing_session.go:472`；实际预扣命中缓存时以缓存为准，Redis 报错/未能水合时改用 SQL 条件更新：`model/quota_reserve.go:164`、`:202`。令牌查询 `/api/usage/token` 读 Redis 优先，令牌管理列表及兼容 billing 接口读 SQL：`controller/token.go:296`、`model/token.go:113`、`controller/billing.go:11`。个人资料页也读 SQL：`model/user.go:652`、`controller/user.go:528`。
- 缓存水合刻意保留现有整数余额，不能指望一般资料刷新纠正余额：`model/user_auth_cache.go:88`、`model/token_cache.go:149`。

**怎么对不上。** 正常批量窗口内，SQL=100、Redis=40、待落库=-60 是可解释的延迟。问题在故障边界：此时 Redis 不可达，再来一笔 50 走 SQL，SQL 100 会允许扣到 50；原来的 -60 后来落库变成 -10，而恢复后的旧 Redis 还拿着 40。这个例子是先后请求，不依赖容量准入竞争。

另一个例子是批量写出前进程退出，或批次写库报错。`model/utils.go:85` 已把旧队列换走，`:92` 后逐项执行失败只记日志，没有把失败增量放回；用户组合更新同样只记录错误：`model/user.go:1607`。SQL 永远缺这一笔；缓存过期/丢失后又从旧 SQL 水合。就算关闭批量写，SQL 降级成功也没有在该分支修正仍存活的旧 Redis 计数，见 `model/quota_reserve.go:182`、`:224`。

**是否出过问题。** 潜在。`model/quota_reserve_test.go:113` 保护“Redis 正常时不能因余额不足转去旧 SQL”；`:184` 的故障测试是非批量场景，没有证明上面的旧增量恢复。已激活的渠道预算账本明确禁止批量更新，见 `model/channel_budget_activation.go:60`、`:104`，因此批量例子适用于未激活账本的部署，不能套到已强制禁用批量的部署上。

**建议以哪份为准。** 钱包、令牌各自以可持久、可核对的流水与账户余额为准；Redis 为可重建视图，未持久的增量不能成为故障前后另一套余额依据。

## A07：邀请额度转钱包漏同步缓存

**用户看到的是什么。** 转入成功，个人页钱包增加了，调用接口仍说没钱。

**存了几份、谁读哪份。** 原邀请额度是 `users.aff_quota`，目标钱包是 `users.quota`；钱包又有 Redis 的 user:<id>.Quota。它不是邀请额度和钱包“应等于同一个余额”，而是转入后目标钱包的 SQL/缓存两份未同步。转入事务在 `model/user.go:716`，接口在 `controller/user.go:477`；页面读 SQL，转发读缓存，分别见 `controller/user.go:528`、`service/billing_session.go:472`。

**怎么对不上。** 先把钱包 0 缓存进去，有一笔达到最低转入要求的邀请额度；转入成功后事务 `Save(user)` 并提交，但没有调用现成的 `syncCreditUserQuotaCache`（`model/user_cache.go:175`）。SQL 钱包大于 0，旧 Redis 仍为 0，转发拒绝。用户刷新个人资料也不必然修复，因为非额度资料刷新保留 Quota。默认缓存有效期与 SyncFrequency 关联：`model/user_cache.go:67`、`common/redis.go:19`。

**是否出过问题。** 潜在；本次未做真实转账。方法及控制器的完整成功返回链没有补缓存操作。

**建议以哪份为准。** 以已提交的转入事务为准，把它作为钱包的同一个授信事件同步到额度视图。

## A08：API 令牌的“启用”和“现在可用”分别算

**用户看到的是什么。** 列表状态是启用，旁边到期日期已红，或者余额为 0，请求却是无效令牌。

**存了几份、谁读哪份。** 存储字段有 `tokens.status`、expired_time、remain_quota，Redis 另存这几项；真正可用状态是组合判断。`model/token.go:227` 在使用时检查存储状态、过期和限额。Redis 开启时，动态发现到期/耗尽不会把 Expired / Exhausted 写回 SQL：`:238`、`:248`。管理列表直接读 SQL `status`：`model/token.go:113`；状态徽章只查该值：`web/src/features/keys/components/api-keys-columns.tsx:116`。额度单元格另外组合 status、余额和当前时间：`web/src/features/keys/components/api-key-quota-cell.tsx:63`。

**怎么对不上。** 保存 status=1、到期时间为昨天的令牌。Redis 部署的每次使用都拒绝它，但列表 status 仍显示“启用”，直到明确改变存储状态。没有任何多节点延迟也会这样。到期边界还有 `< now` 与界面 `<= now` 的一秒差别，但主要矛盾是两种状态未明确区分。

**是否出过问题。** 潜在显示问题；服务端到期检查存在，这不是绕过到期验证的结论。

**建议以哪份为准。** 以服务端统一计算的有效状态为准；分别给出“管理员开关”和“当前不可用原因”，所有页面用同一份结果。

## A09：共享 Redis 收到了性能样本，查询却只看当前节点的热桶

**用户看到的是什么。** 同一模型的成功率、响应延迟、吞吐量，刷新或换节点后变了；重启后近期样本没了。

**存了几份、谁读哪份。** 三份：本节点 `hotBuckets`，共享 Redis `perf:<model>:<group>:<bucketTs>`，共享 SQL `perf_metrics`。

- 每笔完成的转发样本先进热桶，Redis 启用时再异步写共享计数：`pkg/perf_metrics/metrics.go:130`、`:147`、`:621`、`:664`。
- 公共详情 `Query` 和总览 `QuerySummaryAll` 都查询 SQL 再加本进程热桶：`:174`、`:204`、`:226`、`:275`。读共享 Redis 的 `mergeRedisActiveBuckets` 在 `:646` 只有定义，没有调用点。
- 只有完成的桶才落 SQL，当前桶跳过：`pkg/perf_metrics/flush.go:25`。默认小时桶、5 分钟 flush：`setting/perf_metrics_setting/config.go:12`。SQL 才是跨节点历史汇总：`model/perf_metric.go:11`、`:29`。
- 模型广场和看板读相同性能接口：`controller/perf_metrics.go:15`、`:43`；页面例子为 `web/src/features/dashboard/components/overview/performance-health-panel.tsx:40` 和 `web/src/features/pricing/components/model-perf-badge.tsx:57`。

**怎么对不上。** 当前小时 A 节点 10 次全成功，B 节点 10 次全失败，SQL 尚无该小时。查询落到 A 看 100%，落到 B 看 0%，Redis 实际有 20 次、50%，但没有读它。A 重启丢了热桶，也没有从 Redis 恢复/接管落库，当前小时的 10 次会从这些查询中消失。关闭批量扣费也不影响这个独立统计问题。

**是否出过问题。** 潜在，多节点读者范围由代码确定；本次没有跑两节点请求。默认小时桶使差异可以持续到该小时结束并成功 flush。

**建议以哪份为准。** 以一份共享的性能样本或共享聚合为准，接口统一读它；落库交接必须避免再加本地副本造成重复。

## A10：亲和日志还写着旧绑定，路由端却只有会过期的缓存，且只记渠道

**用户看到的是什么。** 日志显示亲和命中过渠道 A，续聊却去 B；同一渠道内换了 Key；亲和缓存命中统计也能和逐笔日志不同。

**存了几份、谁读哪份。**

- 绑定只有一套选中的存储后端：Redis 启用时为 `new-api:channel_affinity:v1:<规则/模型/组/会话>`；Redis 未启用时为每节点的内存 LRU/TTL。不是 Redis 和内存同时双写。值仅为渠道 ID 的 int：`service/channel_affinity.go:33`、`:38`、`:88`。`pkg/cachex/hybrid_cache.go:80`、`:115` 明确按开关选后端；Redis 运行时报错不会自动读本地旧副本。
- 路由用这份缓存找首选渠道：`service/channel_affinity.go:565`；成功后写绑定：`:830`、`:894`。Key 继续由渠道的选择规则决定：`model/channel.go:291`。没有一个持久化的会话→渠道+稳定 Key ID 绑定表。
- 日志保留当次选择的 channel_affinity 快照：`service/channel_affinity.go:784`、`:812`，不用于下次恢复绑定。
- 命中统计是另一个 Redis/本机内存后端，命名空间 `new-api:channel_affinity_usage_cache_stats:v1`：`:1124`。读写见 `:948`、`:988`。它累加后重设 TTL；窗口是该缓存条目的存活过程，不是从日志按固定时间范围重新求和。存储代码为进程锁内 Get/Set；这里报告其来源和时间范围，跨节点同时递增的竞争问题不在本 R45 展开。

**怎么对不上。** 无 Redis 时 A 节点记录会话→渠道12，下一次到 B，或 A 重启，缓存没有绑定，旧日志也不能恢复，于是重新选渠道。Redis 开启时网关进程重启本身不会清 Redis 绑定；但 TTL 到期、Redis 数据丢失仍会丢，不能把所有重启一概说成必丢。即使绑定渠道保住了，渠道有两个 Key 时它也未指定原 Key。统计条目过期后归零，旧逐笔日志仍在，二者不能用同一“总数”解释。

**是否出过问题。** R46 的相关线上证据在 `.trellis/tasks/12-08-agent-work-takeover/prd.md:174`：22:20、22:22 的续聊报 “Encrypted function output content could not be decrypted or decoded.”。这证明用户遇到跨上游续聊问题；不证明本次已复现，也不证明上面每一种缓存丢失条件都在那两次发生。源码确定缺少持久的渠道+Key 绑定。

**建议以哪份为准。** 需要续聊保证的会话，以持久化的会话→渠道+稳定 Key ID 记录为准，缓存只是加速；统计以明确时间范围的事件汇总为准，和绑定记录分开命名。

## A11：用量有几个读家族，详情抽屉又把新统计和旧累计列拼在一起

**用户看到的是什么。** 日志条数、总消费、看板/排行榜和渠道“消耗额度”不一致；点刷新只更新了其中几项。

**存了几份、谁读哪份。** 落盘至少六类：日志 `LOG_DB.logs`、主库事实 `usage_events`、其三个派生表 `usage_hours/usage_channels/usage_channel_models`、旧看板 `quota_data`。另有旧累计列 users.used_quota / channels.used_quota、旧内存 CacheQuotaData/待重试镜像和浏览器查询快照。

- 日志列表、条数和导出只读 LOG_DB 留存行：`model/log.go:741`、`:834`。
- 日志页统计头读主库 ready 事实，投影还没完成也计入：`model/log.go:916`、`model/usage_event_read.go:153`。渠道用量读投影加未应用尾部，单条查询避免同一事件计两遍：`model/usage_event_read.go:289`；API 为 `controller/channel_usage.go:19`、`:49`。
- 看板/排行榜在没有安装 lineage 时继续读 quota_data，安装后才组合冻结基线、净投影及尾部：`model/usedata.go:323`、`:392`、`model/usage_event_read.go:363`；排行榜共用该入口：`model/usedata_rankings.go:27`、`:60`。旧镜像受 LogConsumeEnabled / DataExportEnabled 开关影响：`model/log.go:425`、`:497`。`usage_legacy_acknowledgements/usage_legacy_hours` 是防止基线重复归属的证明，不是额外一套可随意相加的总额：`model/usedata.go:231`。
- 累计列另行写入，批量/写库错误见 A06：`model/user.go:1569`、`model/channel.go:2243`。文本报表先确认 gross 使用事实，再更新累计列，再结算：`service/text_quota.go:476`、`:486`、`:490`。这里的使用事实明确是 gross 用量，不是成功收款凭据。
- 渠道详情请求已经返回新的 usage.quota，但抽屉把 props.channel.used_quota 传给“Consumed quota”：`web/src/features/channels/components/drawers/channel-details-drawer.tsx:122`、`channel-usage-summary.tsx:106`；刷新按钮只 refetch usage：`channel-details-drawer.tsx:137`。总 tokens/请求数用新接口，金额用打开时的渠道对象。已有测试还刻意保护“耐久事实未知时显示旧累计额度”的兼容行为：`web/src/features/channels/components/drawers/__tests__/channel-details-drawer.test.tsx:688`。

**怎么对不上。**

1. 关消费日志/数据导出，事实仍记录一次 20 的 gross 用量；日志列表和未切换的旧看板可以没有这笔。物理清日志后，业务统计仍有总量本身是正确行为，不能把它当重复源 bug。
2. 抽屉打开时 used_quota=100。之后新请求增加到120，刷新拿到新 usage/quota=120 和新 tokens，但“消耗额度”仍显示 props 的100；刷新列表或重开才能拿新累计列。若累计列写失败而事实成功，差异不只是短暂刷新。
3. 渠道诊断也会产生用量事实/测试日志：`controller/channel-test.go:899`，不能拿某一张业务消费表去证明真实钱包一定扣过同样金额。

**是否出过问题。** 多种读取口径及抽屉混用已由源码确定；本次没有线上对账数据。lineage 的基线隔离、事件幂等、coverage 和投影机制已有保护，不能将这些多张表统称为多份互相独立的真相。`.trellis/spec/backend/usage-statistics-foundation.md:8` 及其“Legacy transition and reader ownership”明确了这些边界。

**建议以哪份为准。** 业务用量以 ready 事实及其可重建投影为准，明确历史覆盖；财务已收款另以账务事件为准；详情刷新一次取得并展示同一范围/时点的结果。

## A12：相同旧倍率，前端价格固定乘 2，后端按站点单位换美元

**用户看到的是什么。** 广场和定价管理显示每百万输入 $2，实际同样用量按 $1 换算；旧价格转表达式后预览又成 $1。

**存了几份、谁读哪份。**

- 旧倍率/按次价分别存 options 的 ModelRatio、CompletionRatio、缓存/图片/音频倍率及 ModelPrice；表达式及模式存 billing_setting.billing_expr / billing_mode，插件可有独立 override：`model/model_pricing_config.go:69`、`setting/billing_setting/tiered_billing.go:30`。它们是模式选择/覆盖关系，不能同时算作应相等的两个收费价格；模式优先级见 `tiered_billing.go:52`、`:110`。
- 管理定价快照直接读 SQL：`model/model_pricing_config.go:99`、`:242`；新请求读本节点倍率/表达式：`relay/helper/price.go:67`，事务保存后发布：`model/model_pricing_config.go:704`。公开价格再经每节点一分钟 pricingMap：`model/pricing.go:84`；浏览器五分钟 query 快照：`web/src/features/pricing/hooks/use-pricing-data.ts:26`。显式模型价格保存会失效这些查询：`web/src/features/model-pricing/api.ts:152`。
- 每美元额度 QuotaPerUnit 有独立 options/运行时值，默认500000：`common/constants.go:22`、`model/option.go:1044`；状态 API 也把它发给前端：`controller/misc.go:77`。
- 后端旧倍率转美元公式为 ratio×1000000/QuotaPerUnit：`model/model_pricing_conversion.go:37`。前端公共 token 价格却为 model_ratio×2×groupRatio：`web/src/features/pricing/lib/price.ts:68`；上游倍率同步预览也固定乘2：`web/src/features/system-settings/models/upstream-ratio-sync-helpers.ts:125`。
- 表达式请求会冻结自己的表达式、QuotaPerUnit 和价格条件，供完成时结算：`relay/helper/price.go:423`。这份请求快照应保留，不应因管理员后来改价而被替换。

**怎么对不上。** USD 展示、groupRatio=1、ModelRatio=1，把 QuotaPerUnit 从500000改为1000000。100万普通输入 token 收100万内部额度，折为$1；前端固定乘2仍展示$2/百万，后端转换表达式得到输入系数1。默认500000时两公式相同，所以默认配置测试掩盖这条分歧。

**是否出过问题。** 潜在；本次没有修改线上 QuotaPerUnit。价格页面、SQL 与运行时之间正常传播延迟另见 A05/刷新表，不应把进行中请求的旧快照判为 bug。

**建议以哪份为准。** 以服务端生效定价解析及当次 QuotaPerUnit 为准，返回实际美元单价；页面只格式化，不再自行假设固定倍率常数。

## A13：渠道详情在前端重复推算模型权限，规则已经落后

**用户看到的是什么。** 详情的分组模型显示“可用 m”，实际上该组路由不到；或者真实可用的别名模型被详情漏掉。

**存了几份、谁读哪份。** 两类权威配置（channels.models/settings、channel_key_entries 的 scope_mode/models/mapping/bound_user_id），再派生三种服务端视图（channel_info、abilities、每节点路由缓存），前端还独立计算第四种有效模型视图。channel_info 是 Key 行的投影：`model/channel_key_entry.go:85`、`:379`、`:491`。服务端用 `KeyServesModel`、`RoutingUpstreamModelNameForKey`、`PublicModels` 推导权限：`model/channel.go:445`、`:550`、`:584`、`:829`；abilities/路由缓存按这个结果派生。

前端另写 `resolvePublicModels` / `resolveGroupModelVisibility`：`web/src/features/channels/lib/channel-group-models.ts:90`、`:134`。它只看 multi_key_models、multi_key_users、size，没读 scope_modes、渠道或 Key mapping，单 Key 时还直接返回所有 channelModels。详情组件直接用该推算：`web/src/features/channels/components/drawers/channel-group-models.tsx:34`。

**怎么对不上。**

- 一个多 Key 渠道只剩一个公开 Key，`scope_mode=allowlist`、列表为空。后端认为不允许任何模型（`model/channel.go:461`），前端把空数组当“全部允许”（`channel-group-models.ts:117`），详情却列出渠道全部模型。
- 渠道目录只有 alias，mapping 为 alias→upstream-a，公开 Key 的 allowlist 只有 upstream-a。后端允许 alias，前端只做 scope.includes(alias)，详情漏掉 alias。

**是否出过问题。** 潜在，正常受支持配置即可触发；已有前端 `channel-group-models.test.ts` 覆盖普通白名单、私有 Key 和空组交集，没覆盖上述空 allowlist/mapped target 语义。新增合并相同列表的 #83 继续使用该旧解析器，没有解决它。

**建议以哪份为准。** 以服务端同一权限解析器输出的“各组有效模型”结果为准，详情不再维护第二套鉴权推算。

## A14：按标签把权重清零，channels 已经是 0，abilities 还是旧数

**用户看到的是什么。** 标签行批量改为权重0并提示成功；关缓存时实际分流仍按旧权重。

**存了几份、谁读哪份。** 持久字段两份：channels.weight 是 `*uint`，abilities.weight 是 uint，另有每节点 channelsIDM。字段在 `model/channel.go:47`、`model/ability.go:29`。页面标签权重控件允许0：`web/src/features/channels/components/channels-columns.tsx:303`；请求由 `web/src/features/channels/lib/channel-actions.ts:287` 发送。

API 走 `model/channel.go:2186` 的 EditChannelByTag，用指针字段更新 channels；随后 `model/ability.go:459` 的 UpdateAbilityByTag 构造普通 struct，再 `Updates(ability)`。GORM 的 struct 更新跳过普通零值，两个持久化字段行为不同。

**怎么对不上。** 渠道旧权重100，通过标签控件设置0。channels 的非空指针0会写入，abilities 的 Weight=0被跳过，仍为100。缓存全量加载从 channels 取0；关缓存的普通首选 GetChannel 从 abilities 取100（`model/ability.go:193`）。反复全量缓存刷新也不会修 SQL 的 abilities.weight。这与 A03 即使两表相等仍用两种算法是另一件事。

**是否出过问题。** 潜在，正常 UI/API 输入即可触发；本次未运行数据库。现有按标签测试 `model/channel_status_test.go:25` 检查 BatchSetChannelTag 保留原权重，未覆盖这个将权重改成0的入口。

**建议以哪份为准。** 以 channels.weight 为唯一配置源，abilities 只做同事务派生，所有值包括0都必须一致。

## A15：按标签改目录会拿不带 Key 的对象重建路由；只改映射又漏重建

**用户看到的是什么。** 按标签修改模型/分组显示成功，渠道详情有模型，广场和模型路由页却少了；缓存节点还能转发。

**存了几份、谁读哪份。** channels.models/group/model_mapping 是配置源，channel_key_entries 是 Key 权限源，abilities 是公开目录，内存路由是另一派生视图。写入口为 `controller/channel.go:1270`。`model/channel.go:2186`、`:2224` 在改 models/group 后调用 `GetChannelsByTag(updatedTag,false,false)`，然后对这些返回对象 `UpdateAbilities(nil)`。

问题是 `selectAll=false` 明确 Omit("key")：`model/channel.go:1237`、`:1243`；Key 投影也会再把 key 清空：`model/channel_key_entry.go:75`。多 Key 的 PublicModels 用 GetKeys 找公开 Key，而 GetKeys 在 Key=="" 时直接返回空：`model/channel.go:257`、`:829`。abilities 重建先删旧行再按公开模型添加：`model/ability.go:336`。

**怎么对不上。** 正常多 Key 渠道 tag=t，配置有m，公开Key能服务m。按标签把目录改成m,m2，或换组：channels 更新成功，但带回的列表对象无 Key，PublicModels为空，于是成功删除其全部 abilities。随后控制器 `InitChannelCache()` 重新读完整 Key，缓存又按 channels 重建出路由（`controller/channel.go:1305`、`model/channel_cache.go:330`）。所以全量刷新缓存也解决不了 SQL 目录缺失。

还有同一入口的另一分支：只改 model_mapping 不设 shouldReCreateAbilities，见 `model/channel.go:2195`。例如 Key allowlist=[upstream-a]、目录=[alias]，原 alias→upstream-b 不可用，改 alias→upstream-a 后应产生公开能力，但代码只更新 ability 的 tag/priority/weight，缺的能力行不会出现。反方向可保留已经不该公开的旧能力行。

**是否出过问题。** 潜在，普通已支持操作可到达，无需数据库失败。单 Key/多 Key 的差别已核对：这里的“不带 Key 导致空能力”针对多 Key 的公开模型枚举，不笼统说所有单 Key 渠道也会丢目录。

**建议以哪份为准。** 以事务内完整配置和权威 Key 行算出的公开模型为准；管理列表的脱敏 DTO 不能回过头作为重建路由的输入。

## A16：渠道状态已有统一的新入口，但标签和部分旧入口仍分两次改

**用户看到的是什么。** 渠道表已经启用/禁用，客户端模型列表或模型可用标签仍是之前的状态。

**存了几份、谁读哪份。** 持久三类：`channels.status`、Key 自身的 `channel_key_entries.status`、派生 `abilities.enabled`；内存为 channelsIDM / group2model2channels，页面为接口快照。字段见 `model/channel.go:44`、`model/channel_key_entry.go:100`、`model/ability.go:27`。

正常整渠道管理开关使用 `UpdateChannelStatusAtomic`，channels、abilities、同步义务同事务：`model/channel_publication.go:409`。带稳定 allocation 的自动状态也在同事务更新 abilities：`model/channel_key_entry.go:900`、`:1057`、`:1102`。这些已保护。

残留分支是：

- 标签启用先写 channels，再单独写 abilities：`model/channel.go:2153`；标签禁用也是分别执行：`:2163`、`:2182`。
- 旧 updateChannelStatus 分支延后单独 UpdateAbilityStatus：`model/channel.go:1982`。已迁移且带 usingKey 的调用优先转稳定行入口，见 `:1904`，不能把旧缺陷套到全部自动禁用上。
- 插件登录/定时维护的旧 helper 也在提交渠道后另写 enabled：`model/channel_plugin_credential.go:131`、`:167`、`:180`、`:264`、`:314`、`:452`。
- 模型列表读 abilities.enabled：`model/ability.go:48`；缓存全量重建看 channels.status，不用 abilities.enabled 决定这些渠道是否加入：`model/channel_cache.go:323`。

**怎么对不上。** 原先禁用的标签组批量启用，第一条 channels 更新提交成功，第二条 abilities 更新报错。页面刷新读到渠道启用；客户端目录还没有其模型。topic/full reload 即使成功也只按 channels 重建内存，不会修正 abilities.enabled；关闭缓存的路由与缓存路由也会不同。

**是否出过问题。** 潜在故障；本次未制造 SQL 失败。手动开关、自动禁用保护不被这个结论全盘否定。

**建议以哪份为准。** 整渠道状态以 channels.status、单 Key 状态以稳定 Key 行为准；所有入口把 abilities 的投影与对应状态同事务提交。

## A17：模型列表是实时目录，单模型详情却查编译时清单

**用户看到的是什么。** `/v1/models` 明明列出 custom-chat，查 `/v1/models/custom-chat` 却说不存在；反过来没接入的内置模型详情却能返回。

**存了几份、谁读哪份。**

- 实际目录来自 channels.models/Key scopes/组权限所派生的 abilities，再按令牌模型限制、可用预算和已配置价格过滤：`controller/model.go:233`、`:267`、`:275`、`:298`。
- 另一份静态目录由 `openAIModels/openAIModelsMap/channelId2Models` 三种索引表示，初始化时来自各适配器的硬编码模型及当时的插件声明：`controller/model.go:32`、`:36`、`:126`。管理页的模型候选使用这些数据有独立用途：`:349`、`:356`。
- 同一客户端 API 的 RetrieveModel 在 `controller/model.go:379` 只查 openAIModelsMap，不沿用 ListModels 的有效目录；两个端点都注册在 `/v1/models` 下：`router/relay-router.go:21`、`:36`。
- `models` 表的 metadata、定价缓存是另外的说明/展示数据，并不让 RetrieveModel 自动认识自定义模型：`model/model_meta.go:35`、`model/pricing.go:217`。

**怎么对不上。** 配好公开渠道 custom-chat 和价格、令牌允许它，列表会包含 custom-chat，RetrieveModel 的静态 map 没有它就报不存在。对静态内置模型则相反，即使没有该令牌可用的渠道，详情仍能按常量返回。这里报告的是同一目录两个 API 的合同不一致，不把管理页“候选模型”本来就比可用模型多误判为 bug。

**是否出过问题。** 潜在，正常配置即可触发；本次没有发 API 请求。

**建议以哪份为准。** 客户端列表和详情以同一份调用者有效模型目录为准，静态清单只补展示资料/管理候选。

## 多节点：谁刷新谁，正常会等多久，哪里刷新也修不好

以下默认值来自源码，不是线上环境实测：topic 轮询3秒（`service/node_sync.go:20`），全量同步默认60秒（`common/init.go:117`），批量额度默认5秒（`common/init.go:118`）。有 topic 不等于每项改动都已同事务提交 topic；`model/system_sync_task.go:48` 的事后 bump 失败只记日志。

| 数据 | 持久依据 / 使用副本 | 同节点与跨节点更新方式 | 重启/故障后的结果 |
| --- | --- | --- | --- |
| 一般 options、分组倍率 | options；每节点 OptionMap及配置struct/map | 本节点保存后发布，其他节点options topic约3秒；另有全量定时加载。`main.go:130`、`:154` | SQL可恢复；A01别名冲突、A05无效解析不能靠重复读取治好 |
| 渠道配置、组/模型、Key属性 | channels + channel_key_entries；abilities + 每节点路由/绑定索引 | 新配置入口本地定点发布；channels topic约3秒，全量定时刷新兜底。`model/channel_publication.go:499`、`main.go:131` | 新入口可重建；A04/A15/A16 的错误SQL投影不会由缓存重载自动修复 |
| 隐藏标志 | channels.hidden，管理页列表快照 | 管理查询直接SQL；显式隐藏过滤，不参与转发。`model/channel.go:1105`、`controller/channel.go:1856` | 重启保留；主线#87已统一正常列表排除隐藏项，此处不另报问题 |
| 模型优先级/Key自定义顺序 | model_channel_priorities / model_key_routes；每节点两个索引 | 保存本地更新索引，再bump channels topic。`model/model_channel_priority.go:585`、`model/model_key_route.go:602` | 正常可恢复；A05读索引失败仍确认，保留旧顺序/空顺序 |
| 自动启停/Key状态 | channels.status / entries.status；abilities.enabled / 路由快照 | 稳定行入口发布本地并bump channels；部分legacy自动写只等全量，特殊scheduled情况会bump。`model/channel_key_entry.go:960`、`model/channel.go:1930` | 新入口一致；A16的第二步SQL失败需修派生行，刷新只修内存不够 |
| 模型不可用观察 | channels.channel_info.model_unavailable；每节点同字段 | 校验当前Key/映射后写SQL，本地只刷新观察；经channels topic/full reload传播。`model/channel.go:675`、`:768`、`model/channel_cache.go:590` | 观察可恢复；有单独恢复入口。它不是删除模型或禁用整个Key |
| 用户组/状态等资料 | users + auth_version；共享user hash/version floor | 使用现有版本围栏，提交后发布用户资料。`model/user_auth_cache.go:187`、`:233` | 过旧版本拒绝/回源；额度被排除在资料更新之外，不能借资料刷新补A07 |
| 钱包/令牌余额 | SQL账户；共享Redis；未激活账本时可有每进程批量队列 | 命中Lua立即扣，SQL直写或入本地队列；无通用“余额topic”修复。`model/quota_reserve.go:164`、`model/utils.go:44` | A06缓存故障切源与队列丢失；SQL回源不包含未落库增量 |
| API令牌配置/状态 | tokens；共享token hash + fence/generation | 变更使缓存失效，读者回源；缓存有效期与SyncFrequency关联。`model/token_cache.go:85`、`model/token.go:363` | 正常水合；动态过期/耗尽和存储status仍按A08分开 |
| 模型metadata/供应商 | models/vendors；每节点公开价格/端点缓存 | models topic调用RefreshPricing；有一分钟按需缓存。`main.go:143`、`model/pricing.go:84` | A05错误被忽略仍确认；恢复读取后才纠正 |
| 模型价格/表达式 | options；每节点倍率、表达式map及pricingMap | 保存后本地发布，options topic/full reload；正常保存还失效公开价格及前端查询。`model/model_pricing_config.go:704` | 配置可恢复；进行中请求保留冻结价格；A12换算差异不由刷新解决 |
| 性能成功率/延迟 | SQL历史；本节点热桶；共享Redis另有计数 | 每笔本地+Redis；完成桶按flush间隔进SQL，无topic合并热数据 | A09查询没用共享热计数，进程重启不能恢复自己的未flush桶 |
| 渠道亲和绑定 | Redis或本节点内存二选一；日志为当次快照 | 每次成功写缓存，按TTL失效，没有SQL绑定同步 | 无Redis跨节点不同；缓存丢失不从日志恢复；没有稳定Key绑定，见A10 |
| 亲和缓存命中统计 | Redis或本节点内存二选一 | Get/Set累计并延长TTL；无事件回放 | 到期/丢失归零；不是持久逐笔日志的同一时间范围，见A10 |
| 用量事实/汇总 | 主库usage_events及投影；过渡期quota_data；LOG_DB日志独立 | 事实ready→投影，同事务应用标记；读者加未应用尾部；legacy镜像有归属确认。`model/usage_event_read.go:289`、`model/usedata.go:231` | 已持久事实可恢复投影；未捕获历史用coverage表达。日志留存不等于统计范围，见A11 |
| 浏览器快照 | TanStack Query /组件props | 路由展开项约30秒轮询；pricing/system-options各有5分钟staleTime，组/列表需各自失效。`web/src/features/models/hooks/use-model-key-route-order.ts:49`、`web/src/features/pricing/hooks/use-pricing-data.ts:26` | 后端topic不直接推浏览器；A11抽屉“刷新”只刷新其中一份 |

## 已查过，但应分清含义，不当作新增 bug

| 看上去像同一东西 | 实际含义与读者 | 应以什么为准 |
| --- | --- | --- |
| 渠道隐藏 vs 渠道禁用 | hidden只影响管理可见性；status影响是否服务。`controller/channel.go:1854`、`model/channel.go:1105`、`model/channel_cache.go:323` | 分别保留两字段；隐藏渠道继续转发是既有合同 |
| 渠道优先级 vs 模型优先级 vs Key自定义顺序 | 是逐层覆盖，顺序不是三份应相等的数。模型具体组覆盖全组，再回渠道；已保存Key顺序先于普通优先级。`model/model_channel_priority.go:120`、`model/model_key_route.go:182`、`service/channel_select.go:336` | 以最终生效解析为准，保持用户要求的“自定义路由高于渠道优先级” |
| Key文本/名字/备注 vs channel_info投影 | 已迁移Key行由channel_key_entries拥有，AfterFind/批量投影重建channels.key及旧索引字段。Name与Remark是两个独立字段。`model/channel_key_entry.go:85`、`:379`、`:491`、`:517`；写入用稳定ID和revision，`controller/channel_key_allocations.go:111` | 稳定Key行；不信任旧JSON反向覆盖Name/Remark。没有找到一条正常管理保存让Name/Remark分成两套独立真相的新证据 |
| 历史日志Key名 vs 现在Key名 | 请求选择时抓allocation.Name/Remark，日志保存该次快照：`service/log_info_generate.go:97`；当前管理页重新读稳定行：`controller/channel.go:2599` | 当前名字以Key行为准；历史请求以当次快照为准，不用改名回写历史 |
| 模型metadata状态 vs 转发可用性 | models.status是模型广场可见性，channels/Key/abilities决定能否转发。`controller/model_meta.go:153`、`model/model_meta.go:104`、`model/pricing.go:375` | 展示隐藏与服务可用分别表示；不把“广场隐藏但API仍可用”自动判错 |
| 配置模型、Key能力、上游检测候选、已定价模型 | 分别是管理员目录、单Key权限、待确认发现结果、收费配置；只有交集/覆盖规则才决定请求能否使用。`model/channel.go:445`、`:829`、`controller/channel_upstream_update.go:1118`、`relay/helper/price.go:274` | 配置目录和稳定Key行的统一有效解析；检测候选不能自己变成授权 |
| 用户钱包 vs API令牌限额 vs 渠道本地预算 vs 上游余额 | 用户资金来源、令牌支出上限、本地渠道/Key支出限制、供应商账户余额，四种账户。`service/billing_session.go:280`、`model/channel_budget_activation.go:104`、`model/channel_balance.go:16`；UI也分Local Budget与Upstream Balance：`web/src/features/channels/components/dialogs/channel-quota-dialog.tsx:78` | 各自账户/账本；不要求四个剩余数相等 |
| 渠道response_time vs 错误监控 vs 性能成功率 vs 官方服务状态 | response_time/test_time是最后一次整渠道测试耗时，不保存一套完整成功历史：`model/channel.go:1680`、`controller/channel-test.go:1698`；错误监控是主库独立失败尝试，限7天/50000条、固定分类：`service/request_error_monitor.go:28`、`model/request_error_monitor.go:23`、`:251`；性能是结束请求样本：`pkg/perf_metrics/metrics.go:43`；官方状态读供应商公开feed、每节点缓存5分钟并展示来源/新鲜度：`service/official_status.go:20`、`:64`、`:105` | 各界面明确对象与时间；最后测试很快不证明最近请求全成功，官方绿色不证明本站渠道可用。A09才是同一性能量跨节点漏读的问题 |
| Uptime Kuma vs 上述渠道状态 | 看板另读用户配置的外部监控URL、slug及心跳：`controller/uptime_kuma.go:56`、`:136`；页面明确“Grouped monitor status from Uptime Kuma”：`web/src/features/dashboard/components/overview/uptime-panel.tsx:72` | 外部监控只能解释它自己的探测；不是渠道启停权威 |
| usage_events vs 三张投影表 | 一份不可变数值事实和它的可重建汇总，Apply与标记同事务，pending tail防双计。`model/usage_event.go:197`、`:256`、`:293`、`:308`、`model/usage_event_read.go:278` | 事实为源，投影只服务读取；不能把六张相关表简单相加 |
| 进行中请求价格 vs 当前设置价格 | 请求开始时冻结表达式/组倍率/单位，完成时使用同一合同：`relay/helper/price.go:423` | 当次请求快照；后续改价只影响新请求 |

## 根协调者拿这份报告可以直接判断什么

优先评估正常操作就会对不上的 A07、A13、A14、A15，以及有用户证据的 A02；A03、A12 有明确非默认/缓存配置输入。A04、A05、A06、A16 是失败恢复边界，应在用户选定修复后加对应故障回归。A10 与用户已提出的 R46 一起评估。A11 先明确业务用量、历史覆盖和财务金额的口径，再统一抽屉的读取时点。A17 是模型API的目录合同。

没有把任何开放PR当作已上线修复；没有为这些建议改代码、改数据库、删分组引用或安装lineage。是否修、先修哪项，由root将本清单报告给用户后决定。

STATUS: DONE
