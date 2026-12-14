# 渠道站点签到设计（pN 已于 2026-12-14 通过）

基线为 new-api `64b7654a6` 和 azurekiln-gateway-checkin `dd21a60b6`。下列 `server/` 路径指后者。只迁移与渠道签到有关的逻辑。保留 new-api 的账号、权限、审计、任务管理和余额入口。独立面板、浏览器扩展、外部通知、Telegram 在制功能均不随迁。

## 站点配置和账号边界

1. `model/channel.go:38,51,1421,1448` 的 Channel 增加 `site_type`，数据库空值与空字符串都按无站点处理。API 采用 `none | sub2api | newapi`。`controller/channel.go:734,991,1386,1463` 校验枚举、区分缺字段与显式关闭。`model/channel.go:1310,1543,1647` 覆盖批量新增、新增和配置更新。旧客户端省略时原值不变。`controller/channel.go:2282` 复制时清空绑定与执行事实。`model/channel.go:1355,1700,2258,2292` 对应的删除路径一并使绑定失效。保留账号本身。
2. 一个渠道选一个签到账号。站点地址默认取 `GetBaseURL()`，允许显式指定站点根地址，保留部署子路径。绑定固定规范化的 HTTPS 地址，不随机使用轮询池。保存及每次执行都按 `service/http_client.go:71,167` 校验并使用受保护客户端，拒绝用户信息、查询串、片段和重定向。地址、站点类型或账号身份改变时停止原计划，重新确认绑定并清除原状态，旧执行结果不得覆盖新配置。
3. `model/account.go:34,142,172,192,271,304,574` 复用 Account 和现有 `upstream` 类型，按站点平台区分。凭证只进入账号已有加密列，沿用 `common/secret_box.go:47,60` 的现有账号加密用途标识，独立于 R71，不写入渠道、状态表、任务载荷或返回值。`service/account_pool_select.go:14` 与 `service/account_pool_refresh.go:460` 现只支持指定推理平台，签到账号不可参与路由，不能直接套用推理账号的刷新函数。使用站点支持的授权流程，账号续期后调用现有凭证比较交换，冲突重新读取，禁用、删除、失效或站点不一致时中止。
4. `router/api-router.go:266`、`controller/account.go:22,90,127,189` 保留账号管理的 root 会话与敏感操作验证。只有具备该权限者可选取和绑定匹配站点的账号，按授权账号记录限制目标站点。`web/src/features/accounts/components/accounts-mutate-drawer.tsx:84,106` 的 upstream 表单当前只有 API key，渠道内复用账号选择和创建能力，使用专用的站点授权字段，不把 API key 当成签到身份。拒绝借渠道编辑权限改变已绑定账号的目的地址。单独审查账号导入、导出、批量更新和轮换的字段边界。

## 站点授权方式

使用账号表单专用字段并绑定授权站点，不复用 API key。每种方式使用独立的合成凭证测试。Turnstile 等交互验证一律标记“需人工处理”，停止自动操作。

- Sub2API 支持邮箱和密码，账号可选配 Base32 2FA 密钥。仅对明确授权的站点按其正规二次验证流程完成登录。未配置必需的第二因素时进入人工处理。
- Sub2API 也支持 Access Token 和 Refresh Token。到期前续期，轮换后立即用现有账号加密及比较交换保存新值。持久化失败时停止本次操作。
- New API 支持用户名和密码，支持 `/api/user/login/encryption-key` 加密登录。已要求加密的站点取钥或加密失败时终止登录。
- New API 也支持系统访问令牌和用户 ID。令牌失效后提示更新，不自动刷新。

## 执行流程

- `server/engine.js:61,261,338,350,383,406,500,544,609` 对应 Go 服务的检查、签到、确认、续期。只有站点状态明确允许时才提交。已签、不可签、须人工处理、失败和结果待确认分开保存。续期或授权失效时按站点官方流程处理，检查操作不得触发会发放奖励的登录。需要交互验证或未授权时返回人工处理状态。
- `server/gateways/sub2api.js:30,122,146,176,200,219,381,431` 按 legacy、v1、user、redeem 解析各自的日期、资格、奖励、余额与重置时间。只用读取结果判断支持的协议，明确缺失才切换。提交只用确认过的协议。`server/gateways/newapi.js:328,348,396,425,634,692` 处理标准签到、站点额度单位及登录即签到的差异。后者在检查时只读状态，只有明确授权的签到才触发动作。缺失、HTML、禁用或数据不完整不得视为成功。
- 先读状态，已签立即返回。可签时先持久化提交意图，再执行一次，最后查状态确认。超时、连接中断或进程退出后保留待确认标记，同周期只查状态，不重新提交。单纯检查不覆盖上次成功签到时间。站点明确的周期和重置时间优先，否则按设置的 IANA 时区计算自然日。绑定或账号身份变化后不得复用确认缓存。

## 调度、并发与恢复

`main.go:206,207` 启动既有 runner。通过 `controller/system_task_handlers.go:20,126` 和 `service/system_task.go:35,43,224,365` 注册一个 `channel_checkin` 定时处理器。没有配置时不产生空任务，启用后按到期索引限量读取，处理积压时分批推进。`service/system_task.go:303` 按任务类型合并请求，故每个渠道的请求必须先独立持久化再唤醒 runner。即使唤醒失败或执行中的任务已完成扫描，下次扫描也能发现请求。沿用现有主节点限制，其他节点只写入待办。

- `model/main.go:353,398` 旁注册 `ChannelCheckinState`，以 channel_id 为主键，保存账号引用、站点地址、绑定版本、时区、每日时刻、随机延迟上限、计划日期、下次运行时间、重试次数、待办动作及请求 ID、最近检查时间、最近确认时间、规范化结果与余额单位。为到期时间建立索引。同一账号在相同站点重复绑定的渠道共享按账号、站点、周期唯一的提交记录 `ChannelCheckinAttempt`，只存提交阶段、所有者和时间，历史记录接入原有清理。避免状态表只按渠道去重导致跨渠道重复提交。
- `model/system_task.go:375,511,580`、`service/system_task.go:327,410` 负责跨节点领取、续租和结束。`model/locking.go:20` 配合版本条件更新与唯一索引保护短事务，SQLite 用条件写核对影响行数。请求前检查任务所有权、绑定版本和账号状态。网络调用在事务外，失租取消上下文，过期执行者不能落结果。重启后已提交意图的记录仅允许确认。对外部站点不承诺恰好一次到账。
- `server/scheduler.js:53,72,75,90,124,139` 每个计划日在本地时刻加一次均匀随机的整分钟延迟，保存 UTC 时间和计划日期。重启不重抽，跨午夜保留原计划日，补跑只处理当前有效周期。提交前可恢复的失败按 5、15、45 分钟重试，跨周期重算。已签、停用、人工验证或提交结果不明不触发自动重提。手动检查与签到共用领取规则，签到包含检查，同渠道重复点击返回原请求 ID。

## 侧栏、接口与结果

- `router/channel-router.go:91,96,98,99` 同组下新增 `GET /api/channel/:id/checkin`，ChannelRead 只看已存摘要。`POST /api/channel/:id/checkin/status` 和 `POST /api/channel/:id/checkin` 要求 ChannelOperate，检查渠道范围、绑定有效性和操作限流。返回 `request_id`、`pending` 和摘要，查询以渠道为范围。权限失败返回 403，未配置或绑定已变更返回 409。敏感配置另需 ChannelSensitiveWrite 和账号权限。响应不暴露上游原文、账号凭证、登录标识或内部任务载荷。
- `web/src/features/channels/types.ts:104,117`、`web/src/features/channels/lib/channel-form.ts:226,625,871,1233,1282,1314`、`web/src/features/channels/hooks/use-channel-mutate-form.ts:52`、`web/src/features/channels/components/drawers/sections/channel-basic-section.tsx:32` 覆盖 schema、默认、回填、创建与更新。`web/src/features/channels/api.ts:335,345,463` 增加类型化请求。`web/src/features/channels/components/drawers/channel-details-drawer.tsx:103,123` 复用抽屉开关和渠道 ID，展示最近签到时间、结果、下次计划和余额或额度，提供“检查签到”和“签到”。关闭或切换渠道时取消查询，等待中的按钮禁用，未配置时保持原界面。不同操作者、不同渠道间隔离缓存。只在请求未结束且抽屉打开期间轮询摘要。
- `controller/channel_balance.go:50,203`、`model/channel_balance.go:16,60,77`、`model/channel.go:1027` 在短事务中复核来源、版本和采样时间。只在币种、账户范围明确匹配时回写，保留已有窗口与多 Key 明细，过期结果、未知单位和单账号不能代表整个渠道时只在签到摘要显示。USD 金额才能更新 `Channel.Balance`，零有效，缺值不写零。`web/src/features/channels/components/channel-balance-details.tsx:40` 与 `web/src/features/channels/components/channels-columns.tsx:367` 沿用余额组件和原有刷新逻辑。站点额度不参与本地扣费或用户签到。
- `controller/channel_key_allocations.go:45` 与 `model/audit_outbox.go:134` 示范同事务写审计。记录动作、操作者或任务、渠道、请求 ID、时间和结果枚举。用 `model/system_task.go:473,580` 写进度汇总和终态。凭证、请求正文、上游原文不得出现在任务状态和日志。审计事务失败时不发起外部操作，已发出的保留待确认事实。
