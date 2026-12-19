# R97 管理员等级与权限预设 — 设计（wAC:p2M，2026-12-15，V2）

需求以 `prd.md` 的五级权限表为准。本文件是后端实现与前端对接的契约。V2 改动：等级数值改为「权限越高数值越大」（root 100 / L1 90 / L2 70 / L3 50 / L4 30），并逐行对照 prd 表修正资源表。

## 1. 等级 = `users.role` 数值（不新增表、不新增列）

| 等级 | 名称 | `role` 数值 | 内置 authz 角色 key | 说明 |
|---|---|---|---|---|
| L0 | Root 超级管理员 | `100`（`common.RoleRootUser`） | `root` | 唯一站长，authz superuser，全部权限 |
| L1 | 高级管理员 | `90`（新增 `common.RoleAdminUser = 90`） | `senior_admin`（新增） | 升级时旧 `role=10` 幂等迁移为 90；接口收到 10 按 90 处理 |
| L2 | 渠道运维 | `70`（`common.RoleChannelOperator`） | `channel_operator`（新增） | |
| L3 | 客服 | `50`（`common.RoleSupport`） | `support`（新增） | |
| L4 | 审计员 | `30`（`common.RoleAuditor`） | `auditor`（新增） | |
| 普通用户 | — | `1`（`common.RoleCommonUser`） | 无 | 非管理员 |

- **数值越大权限越高**：root(100) > L1(90) > L2(70) > L3(50) > L4(30) > 普通用户(1)。`role >= RoleAdminUser(90)` 只对 L0/L1 成立，因此仓库里按 `RoleAdminUser` 做阈值的比较必须逐个复核（见 §1.4）；`role >= 30`（`RoleAuditor`）才是「管理员或以上」的判定，新增 `common.IsAdminRole(role) bool { return role >= RoleAuditor }` 统一使用。
- `common.IsValidateRole` 接受 0/1/30/50/70/90/100。
- 「等级高低」= `role` 数值：`myRole > targetRole` 即「我的等级比目标高（权限更大）」。根规则：「只能管理比自己低的等级」= root 可管理除自身外所有人；非 root 管理员只能管理 `targetRole < myRole` 的目标（包括 L1 管理 L2–L4 与普通用户；L2 管理 L3/L4/普通用户？→ **prd 规则「客服不能动任何管理员账号」且只有 root 能改等级/任免**，所以「管理员账号」的目标（role ≥ 30）只能由 root 修改等级或删除；L1 对 L2–L4 的日常操作（disable/enable/改分组）按数值规则允许，对同级或更高拒绝；L3/L4 对任何管理员账号（targetRole ≥ 30）的写操作拒绝，只能管理普通用户）。`canManageTargetRole(myRole, targetRole)`：
  ```go
  func canManageTargetRole(myRole, targetRole int) bool {
      if myRole == common.RoleRootUser { return true }
      return myRole > targetRole
  }
  ```
  （数值越大权限越高后，所有 `myRole <= targetRole` / `user.Role >= myRole` 的拒绝点天然正确，无需逐个改写语义，只需复核。）
- 现有 authz 角色 key `admin` 保留为历史内置角色（`Enabled=false`、非 superuser、不再授予任何用户），其旧策略行由 seed 重置逻辑清掉。`resolveSubjectRoles` 按 `users.role` 映射到唯一角色 key：100→`root`，90→`senior_admin`，70→`channel_operator`，50→`support`，30→`auditor`。

### 1.1 用户 ↔ 角色关联（复用现有 authz，不新增 assignment 表）

沿用 `service/authz/assignment.go` 的推导方式（`resolveSubjectRoles(userID, systemRole)`），按 `users.role` 映射到唯一内置角色 key，不写 casbin `g` 行。每个等级角色的基线授权 = `casbin_rule` 中 `p, role:<key>, <resource>, <action>, allow`；种子/重置逻辑（`seedBuiltInRoles` / `resetBuiltInRolePolicies` / `seedDefaultPolicies`）按 `ActionDefinition.DefaultRoles` 生成。per-user 覆盖（`user:<id>` 行）保持现状（优先于角色基线，仅 root 编辑 `admin_permissions` 时写入）；降为普通用户时清空。`authz.Capabilities(userID, role)` 不变。

### 1.2 升级迁移（幂等）

- `model.InitDB()`（`AutoMigrate` 之后）调用 `MigrateAdminRoles()`：
  1. `UPDATE users SET role = 90 WHERE role = 10`（所有状态含软删除行：`Unscoped`）；
  2. `UPDATE authz_roles SET enabled = false WHERE key = 'admin'`（如存在）。
  两次运行结果不变；全新库无 10 行时为 no-op。`root(100)` 不变。
- 接口兼容：`CreateUser` / `PUT /api/user/` / `manage` / `POST /api/user/roles` 收到 `role=10` 一律规范化为 90（`common.NormalizeRole(role)`），响应返回规范化后的值。
- 测试造数 `Role: common.RoleAdminUser` 直接得到 90（常量改变），旧升级库用例显式写 `role=10` 再迁移。

### 1.3 五级权限预设逐行核对（prd 表 → 资源/动作/默认角色）

`L0` 永远是全部 ✓（superuser 短路，不写策略行）。下表列出 L1/L2/L3/L4 默认值，与 prd 表逐格核对：

| # | prd 行 | 资源.动作 | L1 | L2 | L3 | L4 | prd 原格 |
|---|---|---|---|---|---|---|---|
| 1 | 渠道：查看、测试 | `channel.read` | ✓ | ✓ | ✗ | ✓ | ✓ ✓ ✗ 查看✓ |
| 1 | 渠道：查看、测试 | `channel.operate` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 2 | 渠道：启用/停用、编辑、模型列表 | `channel.write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 3a | 渠道：新建 | `channel.sensitive_write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 3b | 渠道：删除 | `channel.delete` | ✓ | ✗ | ✗ | ✗ | ✓ L2✗ L3✗ L4✗ |
| 4 | 渠道和 Key：替换密钥 | `channel.sensitive_write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 5 | 渠道和 Key：查看明文密钥 | `channel.secret_view` | ✓🔐 | ✗ | ✗ | ✗ | ✓🔐 ✓🔐 ✗ ✗（**L2 不可**） |
| 6a | 账号池/CPA/OAuth：查看 | `upstream_account.read` | ✓ | ✓ | ✗ | ✓ | ✓ ✓ ✗ ✓ |
| 6b | 账号池/CPA/OAuth：测试、启停 | `upstream_account.operate` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 6c | 账号池/CPA/OAuth：编辑 | `upstream_account.write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 6d | 账号凭证明文导出/查看 | `upstream_account.secret_view` | ✓🔐 | ✗ | ✗ | ✗ | 同第 5 行口径（L1 可，L2 不可） |
| 7 | 账号池：导入凭证 | `upstream_account.sensitive_write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ 导入 ✓ ✗ ✗ |
| 7b | 账号池：删除凭证 | `upstream_account.delete` | ✓ | ✗ | ✗ | ✗ | L2 ✗ |
| 8 | Key 管理、并发池：查看 | `account_key.read` | ✓ | ✓ | ✗ | ✓ | ✓ ✓ ✗ 查看✓ |
| 8b | Key 管理、并发池：操作/编辑 | `account_key.write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 9 | 模型与路由：查看 | `model.read` | ✓ | ✓ | ✗ | ✓ | ✓ ✓ ✗ 查看✓ |
| 9b | 模型与路由：编辑 | `model.write` | ✓ | ✓ | ✗ | ✗ | ✓ ✓ ✗ ✗ |
| 10 | 模型定价、分组倍率：查看 | `pricing.read` | ✓ | ✗ | ✗ | ✓ | ✓ ✗ ✗ 查看✓ |
| 10b | 模型定价、分组倍率：编辑 | `pricing.write` | ✓ | ✗ | ✗ | ✗ | ✓ ✗ ✗ ✗ |
| 11 | 代理节点 | `proxy.read` / `proxy.write` | ✓/✓ | ✓/✓ | ✗/✗ | ✗/✗ | ✓ ✓ ✓ ✗ ✗ |
| 12 | 用户：查看 | `user_admin.read` | ✓ | ✗ | ✓ | ✓ | ✓ ✗ ✓ ✓ |
| 13 | 用户：封禁/解封、改分组 | `user_admin.operate` | ✓ | ✗ | ✓ | ✗ | ✓ ✗ ✓ ✗ |
| 14 | 用户：调额度、充值 | `user_admin.quota` | ✓ | ✗ | ✗ | ✗ | ✓ ✗ ✗ ✗ |
| 15 | 用户：重置二步验证/密码、删除、恢复 | `user_admin.sensitive_write` | ✓🔐 | ✗ | ✗ | ✗ | ✓🔐 ✗ ✗ ✗ |
| 16 | 令牌：查看 | `api_token.read` | ✓ | ✗ | ✓ | ✓ | ✓ ✗ ✓ ✓ |
| 16b | 令牌：管理（删除/停用/改配额） | `api_token.write` | ✓ | ✗ | ✗ | ✗ | 不在 ⚠️ 表 → 给 L1 |
| 17 | 兑换码、邀请码、订阅：查看 | `redemption.read`、`invitation.read`、`subscription.read` | ✓ | ✗ | ✗ | ✓ | ✓ ✗ ✗ 查看✓ |
| 17b | 兑换码、邀请码、订阅：生成/作废 | `redemption.write`、`invitation.write`、`subscription.write` | ✓ | ✗ | ✗ | ✗ | ✓ ✗ ✗ ✗ |
| 18 | 使用日志、错误监控 | `log.read` | ✓ | ✓ | ✓ | ✓ | 全部 ✓ |
| 19 | 安全审计中心：查看 | `audit.read` | ✓ | ✗ | ✗ | ✓ | ✓ ✗ ✗ ✓ |
| 19b | 安全审计中心：导出 | `audit.export`（会话 + 二步验证 proof `audit.export`） | ✓🔐 | ✗ | ✗ | ✓🔐 | ✓ 查看、导出 ✓；✗；✓ |
| 20 | 安全审计：删除证据、清空 | `audit.clear`（保留期变更同属） | ✗ | ✗ | ✗ | ✗ | 仅 L0 🔐 |
| 21 | 请求处理插件：查看 | `request_plugin.read`（含 `task_plugin_options`、`request_plugin/instances` GET） | ✓ | ✗ | ✗ | ✓ | ✓ ✗ ✗ 查看✓ |
| 21b | 请求处理插件：编辑/保存/试运行 | `request_plugin.write`（R90 无二步验证） | ✓ | ✗ | ✗ | ✗ | ✓ ✗ ✗ ✗ |
| 21c | 任务插件读取/绑定 | `task_plugin.read` / `task_plugin.bind` | ✓/✓ | ✗/✗ | ✗/✗ | ✓/✗ | 归入「请求处理插件」，L1 可绑定 |
| 22 | 公告、首页内容 | `content.read` / `content.write` | ✓/✓ | ✗/✗ | ✓/✓ | ✗/✗ | ✓ ✓ ✓ ✗ ✗ |
| 23 | 实例、Cloudflare DNS：查看 | `instance.read` | ✓ | ✗ | ✗ | ✓ | ✓ ✗ ✗ 查看✓ |
| 23b | 实例、Cloudflare DNS：管理 | `instance.write` | ✓ | ✗ | ✗ | ✗ | ✓ ✗ ✗ ✗（DNS 写保留 root 证明，见 §4；R90 清单不含实例/DNS，无二步验证） |
| 24 | 系统设置、支付、OAuth 登录配置 | `system_setting.read` / `system_setting.write` | ✗/✗ | ✗/✗ | ✗/✗ | ✗/✗ | 仅 L0 |
| 25 | 密钥轮换 | `secret_rotation.write` | ✗ | ✗ | ✗ | ✗ | 仅 L0 🔐 |
| 26 | 管理员任免、改等级 | `admin_role.write` | ✗ | ✗ | ✗ | ✗ | 仅 L0 🔐 |
| — | 用户组读取（分组倍率页面依赖） | `pricing.read`（`GET /api/group/`） | ✓ | ✗ | ✗ | ✓ | 同第 10 行「分组倍率」查看 |
| — | 用户组预览 | `pricing.read`（`POST /api/group/preview`） | ✓ | ✗ | ✗ | ✓ | 同上（只读计算） |
| — | 预填分组（prefill_group） | `system_setting`（root only，保持现状） | ✗ | ✗ | ✗ | ✗ | 不在 prd 表 |
| — | 模型部署（deployments） | `system_setting`（root only，保持现状） | ✗ | ✗ | ✗ | ✗ | 不在 prd 表 |
| — | 任务插件安装（`/api/plugin/task/*`） | 保持 RootAuth | ✗ | ✗ | ✗ | ✗ | 不在 prd 表（「请求处理插件」不含任务插件安装） |

🔐 标记的项 = R90 已确认清单 + 本次新增：查看明文密钥（渠道/账号凭证）、重置他人二步验证/密码、删除证据/清空审计/导出审计、保留期变更、密钥轮换、管理员任免/改等级、DNS 写。二步验证门槛严格等于 R90 清单（`12-08-agent-work-takeover/prd.md`「R90 二步验证清单」）加上 prd 表中标 🔐 的项；清单外的管理操作（含 `instance.write`、导入凭证、普通插件配置保存）不要求二步验证。`authz.SensitiveActions()` 返回🔐的 `resource.action` 键，供 `/api/user/roles` 和前端标 🔐。

### 1.4 数值顺序调整后需要逐个复核的位置（role 比较 / 相等判断）

数值方案：`RoleAuditor=30  RoleSupport=50  RoleChannelOperator=70  RoleAdminUser=90  RoleRootUser=100`。语义口径：
- 「是否管理员（L1–L4 或 root）」= `role >= RoleAuditor(30)`（新增 `common.IsAdminRole`）。
- 「是否 L0 root」= `role == RoleRootUser` / `>= RoleRootUser`（不变）。
- 「是否 L1 及以上（原 admin 门槛）」= `role >= RoleAdminUser(90)`：只有原意是「管理员特权（比如跨用户操作）」的位置保留；原意是「是管理员即可」的位置改成 `IsAdminRole`。
- 「管理员等级高低」= 数值大小（越大权限越高）。

逐处复核清单（V2 实现时对照改）：

| 文件:行（main 现状） | 现状 | 新逻辑 |
|---|---|---|
| `common/constants.go:215-223` | 4 个 role 值 + `IsValidateRole` | 新增 30/50/70/90 常量、`IsAdminRole`、`NormalizeRole`、`AdminLevelName`；`IsValidateRole` 接受 0/1/30/50/70/90/100 |
| `middleware/auth.go:65` | `user.Role < minRole` 拒绝 | 保持（minRole=RoleAdminUser → `>=90` 只 L0/L1！）**必须改为**：`AdminAuth()` 用 `minRole = RoleAuditor(30)`；`RootAuth()` 用 `RoleRootUser`。`authHelper(c, minRole)` 里的 `minRole >= common.RoleAdminUser` 审计兜底改 `>= RoleAuditor` |
| `middleware/auth.go:140` `AdminAuth` | `authHelper(c, RoleAdminUser)` | `authHelper(c, common.RoleAuditor)` |
| `middleware/distributor.go:108` | `< RoleAdminUser` 拒绝 | `!common.IsAdminRole(role)` |
| `middleware/rate-limit.go`（R95 管理员跳过限流） | 若按 `>= RoleAdminUser` 判断 | 改为 `common.IsAdminRole`（grep `RoleAdminUser` 在 middleware 全部处） |
| `controller/account.go:25,30` 等 root 判断 | `!= RoleRootUser` | 保持（确为 root-only） |
| `controller/log.go:22,140,166,358`、`log_export.go:16,60`、`usedata.go:26` | `< RoleAdminUser` 拒绝 | `!common.IsAdminRole`（日志管理员投影所有管理员） |
| `controller/log.go:122` | `< RoleRootUser` | 保持 |
| `controller/channel-test.go:1644` | `< RoleAdminUser` | `!common.IsAdminRole` |
| `controller/playground.go:25` | `< RoleAdminUser \|\| !Can(ChannelRead)` | `!common.IsAdminRole \|\| !Can(ChannelRead)` |
| `controller/request_error_monitor.go:21,46` | `< RoleAdminUser` | `!common.IsAdminRole`（仍限会话） |
| `controller/ranking_viewer.go:114` | `>= RoleAdminUser` → IsAdmin | `common.IsAdminRole(role)` |
| `controller/request_plugin.go:56` | `>= RoleRootUser` | 保持（public 列表不含内部字段给非 root）；`request_plugin.go:76` root 写保留 |
| `controller/task.go:285,470` | `>= RoleAdminUser` | `common.IsAdminRole` |
| `controller/task.go:493` | `>= RoleRootUser` | 保持 |
| `controller/user.go:448-449` `canManageTargetRole` | `root \|\| myRole > targetRole` | 语义不变（数值已纠正）；再补 `myRole < RoleAuditor` → 仅普通用户目标 |
| `controller/user.go:599-620,651-680` `calculateUserPermissions` / `generateDefaultSidebarConfig` | `== RoleRootUser` / `== RoleAdminUser` | root 判断保留；`== RoleAdminUser` → `common.IsAdminRole`（L1–L4 都按管理员边栏默认值，`setting` 仅 root 可开） |
| `controller/user.go:763` | role 变更拒绝 | 改为规范化后比较：`NormalizeRole(updatedUser.Role)`；role 变更不再经由 PUT（走 `set_role`），保留拒绝 |
| `controller/user.go:1031` `DeleteUser` `myRole <= originUser.Role` | 拒绝 | `!canManageTargetRole(myRole, originUser.Role)`（语义相同；root 仍不可删自己以外的 root：`myRole == targetRole == 100` → root 分支返回 true，需保留 `originUser.Role == RoleRootUser` 拒绝） |
| `controller/user.go:1110` `CreateUser` `user.Role >= myRole` | 拒绝 | 规范化 role 后同式；非 root 只能创建 `targetRole < myRole` 且 `< RoleAuditor` 以下才允许创建管理员？→ 仅 root 可创建管理员（`user.Role >= RoleAuditor && myRole != RoleRootUser` 拒绝） |
| `controller/user.go:1116` | `user.Role >= RoleAdminUser` 要 proof | `user.Role >= common.RoleAuditor`（创建任何管理员需 proof，保持现状含义） |
| `controller/user.go:1162,1170` `updateAdminPermissionsForUserInTx` | `< RoleAdminUser` 普通用户清覆盖 / `== root` 才能改权限 | `!common.IsAdminRole` / root 判断保持 |
| `controller/user.go:1197` restore root-only | `!= RoleRootUser` | 保持 |
| `controller/user.go:1255,1262,1303` root 不可禁用/删除/降级 | `== RoleRootUser` | 保持 |
| `controller/user.go:1293,1297,1307` promote/demote | `myRole != root` / `>= RoleAdminUser` 已管理员 / `== RoleCommonUser` | `>= RoleAdminUser` 保留（已是 L1）；promote 目标写成 `RoleAdminUser(90)`=L1；`== RoleCommonUser` 判断 demote 目标为普通用户，因中间多了 30–70 级，改为 `!common.IsAdminRole(user.Role)` |
| `controller/user.go:1573` | `user.Role >= RoleAdminUser`（通知管理员） | `common.IsAdminRole` |
| `model/user.go:49` | `role >= RoleAdminUser` 统计管理员建站时间 | `role >= RoleAuditor` |
| `model/user.go:328,338,1360-1370 IsAdmin` | `== RoleAdminUser` / `>= RoleAdminUser` | `IsAdmin` → `common.IsAdminRole(user.Role)`；sidebar 默认 `== RoleAdminUser` → `IsAdminRole` |
| `model/user.go:1099` | `role == RoleRootUser`（删除账号保护） | 保持 |
| `model/account_security.go:45,52` restore | root 判定 / `target.Role >= actor.Role` | root 保持；`>=` 在数值纠正后正确 |
| `model/account_oauth.go:504`、`model/cpa_settings.go:405,472,517`、`model/cpa_sources.go:330,424,530`、`model/instance_dns.go:70,78`、`service/cpa_client.go:763` | `Role != RoleRootUser` | 保持 root-only |
| `model/audit_log.go:177` actor role 白名单 | `RoleCommonUser, RoleAdminUser, RoleRootUser` | 改为 `common.IsAdminRole(role) \|\| role == RoleCommonUser \|\| role == RoleGuestUser`（接受 30/50/70/90） |
| `model/audit_log.go:293-294,379-380`、`model/security_audit.go:367`、`model/security_audit_events.go:146` | 非 root 只见 `actor_role IN (1,10)` | `actor_role IN (1,30,50,70,90)`（`common.NonRootAuditActorRoles()`） |
| `model/audit_log.go:332-334` | `>= RoleRootUser` / `>= RoleAdminUser` 投影 | 保持语义（非 root 用 admin 投影，所有管理员都进这一支；`>= RoleAdminUser` 在 90 时 L2–L4 掉到 user 投影 → 改 `IsAdminRole`） |
| `model/security_audit.go:354` `NewSecurityAuditViewerRole` | `>= RoleRootUser` | 保持 |
| `model/security_audit_events.go:86,145`、`security_audit_anomalies.go:300` | `< RoleRootUser` | 保持 |
| `model/security_audit_anomalies.go:106` | `actor_role IN (RoleAdminUser, RoleRootUser)` 新 IP 登录扫描 | 改为 `actor_role >= RoleAuditor`（所有管理员登录） |
| `model/security_audit_anomalies.go:125`、`security_audit_events.go:948` | `>= RoleAdminUser` 高严重度 / role 白名单 | 高严重度判 `IsAdminRole`（或保留 root+L1 高危，写为 `>= RoleAuditor`）；白名单接受 30/50/70/90 |
| `model/usedata_flow.go:32-35,60-65` | 分支 `>= RoleRootUser` / `>= RoleAdminUser` | 顶层 root 保持；其余 `>= RoleAdminUser` 改 `IsAdminRole`；`< RoleAdminUser \|\| >= RoleRootUser` 改 `!IsAdminRole \|\| root` |
| `model/channel_budget_store.go:270` | `Role < RoleAdminUser` 拒绝 | `!IsAdminRole` |
| `model/interception_log.go:143` | `ViewerRole < RoleAdminUser` | `!IsAdminRole` |
| `model/log.go:868` | `role >= RoleRootUser` | 保持 |
| `model/user_quota_adjustment.go:42` | `operatorRole != root && operatorRole <= user.Role` 拒绝 | 数值纠正后正确（L1(90) > 普通(1)）；保留 |
| `model/authz_role.go` / `model/main.go` AutoMigrate | 无 | §1.2 `MigrateAdminRoles` |
| `service/authz/assignment.go:9-11` | `>= RoleRootUser` root / `>= RoleAdminUser` admin | `>= RoleRootUser` root；`>= RoleAdminUser`→ senior_admin；`>= RoleChannelOperator`→ channel_operator；`>= RoleSupport`→ support；`>= RoleAuditor`→ auditor |
| `service/access_token_scope.go:76-112,128,134` | 静态资源 `minRole: RoleAdminUser` / `RoleRootUser`，`role < resource.minRole` | `minRole` 语义是「可授予 token 的最低角色」，改为 `RoleAuditor`（管理员层）；`>= RoleAdminUser` 打开 Casbin 资源 → `IsAdminRole` |
| `service/security_verification.go:309` | `context.Role < RoleAdminUser \|\| !IsValidateRole` | 创建管理员 proof context：`role` 规范化后 `< RoleAuditor` 拒绝 |
| `service/security_verification.go:469,490` | `!= RoleRootUser` / `== RoleRootUser` | 保持 |
| `service/security_verification.go:534,537` | root-only scope 列表 / `admin.user.` 前缀 `< RoleAdminUser` | root-only 保持；`< RoleAdminUser` 改 `!IsAdminRole`；`admin.user.role` 归 root-only 列表 |
| `service/user_notify.go:26,46` | `== RoleRootUser` / `role >= RoleAdminUser` 通知管理员 | root 保持；`>= RoleAuditor`（通知所有管理员） |
| `service/authz/override.go:104` `ExplicitUserPermissions` | `Capabilities(userID, RoleAdminUser)` | 按调用者实际 role 或 senior_admin 基线？→ 改为 `Capabilities(userID, common.RoleAdminUser)` = L1 基线，语义「管理角色基线」仍以 L1 为准（`managedRoleKey = BuiltInRoleSeniorAdmin`） |
| `controller/cpa.go:21,26,144,account.go:25,30,channel_key_allocations.go:26,model_meta.go:210,233` | root 判断 | 保持 |
| `service/user_notify.go`、`controller/wechat.go/oauth.go user.Role = RoleCommonUser` | 普通用户常量 | 不变（1） |
| 测试造数 | `Role: common.RoleAdminUser`（现=10） | 常量为 90，自动成为 L1；旧策略/迁移用例显式写 10 |
| 测试造数 | `Role: common.RoleAdminUser`（现=10） | 常量为 90，自动成为 L1；旧策略/迁移用例显式写 10 |

### 1.5 旧数值 10 的全部落点（p25 2026-12-15 复核要求）

升级后数据库不再有 `role=10`（迁移改写），但为防旧缓存/旧会话/旧客户端的 10 漏网，**读到的每个 role 都视为可能为 10**，统一经 `common.NormalizeRole`（10→90）或 `common.IsAdminRole`（内部先 NormalizeRole）。逐类落点：

| 类别 | 位置 | 现状 | 处理 |
|---|---|---|---|
| 数据库行 | `users.role` | `model.MigrateAdminRoles()`：`Unscoped().Model(&User{}).Where("role = ?", 10).Update("role", 90)`（含软删除行；root 100 不动；已无 10 时为 no-op） | 新增；在 `model.migrateDB()`（master）末尾调用，每次启动幂等 |
| Redis 用户缓存 | `model/user_cache.go` `UserBase.Role` / `cacheGetUserBase` / `GetUserCache` | 缓存哈希里存的是写入时的 role 数值 | 1) `userCacheSchemaVersion` 2→3，旧 schema 缓存直接 miss 并按 DB 重填（迁移后 DB 为 90）；2) 命中路径与 DB 回退路径再 `Role = common.NormalizeRole(Role)`（旧版本节点写回的 10 也按 90）；3) `writeUserCache` 写前 NormalizeRole |
| 登录会话 | `service/auth_session.go` `ValidateLoginSession` → `model.GetUserCache`；`model.UserSession` 不存 role | 每次请求从用户缓存/DB 取 role | `GetUserCache` 归一化即覆盖：迁移前签发的会话在迁移后读到 90（`AuthVersion` 不变不会吊销）；`authHelper` 里再 `user.Role = common.NormalizeRole(user.Role)` 后写 `c.Set("role", …)` |
| JWT/登录响应/刷新/self | `controller/user.go` `buildSelfUserData`（`data.role`）、`writeLoginResponse`、`RefreshAuth`；`service/auth_token.go` JWT 不携带 role（注释：role 从缓存加载） | 响应直接输出 `user.Role` | 输出前 `NormalizeRole`：`role` 返回数值 90、`role_info` 返回 L1 等级；`GetSelf` 用归一化后的 role 计算 `admin_permissions`（10 与 90 等价，`authz.Can` 入口也先 NormalizeRole） |
| 内存/上下文角色 | `middleware/auth.go` `setDashboardAuthContext` `c.Set("role", …)`；`middleware/auth.go:736 model.IsAdmin(token.UserId)`；`model/user.go:1365 IsAdmin`、`model/user.go:1096` 查 role | 直接比较 | `setDashboardAuthContext` 写入归一化 role；`IsAdmin` 用 `common.IsAdminRole(user.Role)`；`model/user.go:1096` 读出来 NormalizeRole 后再比较 |
| `authz` 入口 | `service/authz/resolver.go` `Can`/`Capabilities`、`assignment.go` `resolveSubjectRoles` | `systemRole` 直接进 switch | 入口 `systemRole = common.NormalizeRole(systemRole)`；`assignment.go` 按 100→root、90→senior_admin、70→channel_operator、50→support、30→auditor |
| 按 role 写的 SQL | `model/user.go:49` `Where("role >= ?", RoleAdminUser)` 统计建站时间 → 改 `Where("role >= ?", common.RoleAuditor)`（迁移后库内无 10，且 10 语义=90=L1 也 ≥30）；`model/user.go:574` `Where("role = ?", *role)`（搜索过滤）→ 入参先 NormalizeRole；`model/security_audit_anomalies.go:106` `actor_role IN (90,100)` → `actor_role >= 30`；`model/audit_log.go:294,380`、`security_audit.go:367`、`security_audit_events.go:146` `actor_role IN (1,90)` → `actor_role IN common.NonRootAuditActorRoles()`（1,30,50,70,90）；`model/audit_log.go:177` 白名单接受 30/50/70/90（`IsAdminRole`）；历史 `audit_logs.actor_role=10` 行：迁移顺带 `Unscoped` 更新 `audit_logs SET actor_role=90 WHERE actor_role=10`、`audit_event_outbox`（`audit_event_outbox.actor_role`）、`management_operation_batches`（`management_operation_batches.actor_role`）同理 → 列入 `MigrateAdminRoles` 且幂等；日志库为 ClickHouse 时 `audit_logs` 用 `ALTER TABLE … UPDATE actor_role = 90 WHERE actor_role = 10`（或跳过并说明：ClickHouse 历史行由读路径 `NormalizeRole(ActorRole)` 兼容） | 改 SQL 见 §1.4 表 + 本节 |
| 测试造数/断言 | `controller/admin_user_verification_test.go:122` `{"role":10}`、`security_enrollment_test.go:805` `{"role":10}`、`user_manage_test.go:727` `?role=10` | 硬编码旧数值 | 保留为兼容性用例：创建 role=10 的请求被规范化为 90（L1）并需 proof context `{"role":90}`；搜索 `?role=10` 返回 role=90 的用户；旧 `common.RoleAdminUser` 常量已=90 的造数无需改 |
| 迁移前会话回归测试 | `service` 或 `model`：创建 role=10 用户并 `CreateLoginSession` 拿 access token（此时 `AuthVersion` 固定，缓存/DB 为 10）→ 运行 `MigrateAdminRoles()` 两次 → 用旧 token 调 `ValidateLoginSession`/`GetUserCache`：role=90、`common.IsAdminRole` true、`authz.Can(uid, role, ChannelRead)` 按 L1 基线放行、response `role=90, level=L1`；不吊销会话 | 新增测试 |

**API 返回的 role 与等级名称字段（给 p2N 前端对接）**：
- `GET /api/user/self`、登录（`POST /api/user/login`、`/login/2fa`、`/login/verify`、passkey finish）、`POST /api/user/auth/refresh` 的 `data`：`role`（int：100/90/70/50/30/1）、`role_info`（`{level:"L0"…"L4"|"", key:"root"|"senior_admin"|"channel_operator"|"support"|"auditor"|"", name:"Root"|"Senior Admin"|"Channel Operator"|"Support"|"Auditor"|"Common User", rank:0..5}`，rank 0 最高）、`permissions.admin_permissions`（完整 `resource.action` 布尔矩阵）。
- `GET /api/user/`、`/search`、`/api/user/:id` 等用户对象：`role` 为上述数值（DB 已迁移，无 10）。
- `GET /api/user/roles`：`data.roles[]` 每项 `{role:int, level:string, key:string, name:string, rank:int, builtin:bool, assignable:bool}`（含 root 与普通用户 1）；`data.grants[roleKey][resource][action]=bool`；`data.sensitive_actions[]`（不含 `instance.write`）；`data.resources[]`。
- `POST /api/user/manage` `set_role` 成功 `data:{role, previous_role, level}`；`GET /api/authz/catalog` 的 `roles[]` 也带 `role/level/rank`（仅 root）。
- 前端 `web/src` 里写死的 10/100/`ROLE.ADMIN` 由 p2N 改为使用 `role_info.level`（L0–L4）或上述数值（90=L1）；后端不再有 10。

> 实现时以 grep `RoleAdminUser|RoleRootUser|RoleCommonUser|RoleAuditor` 全量复核并保留本表为新旧映射依据；表中 `main 行号` 是改动前的行号。

## 2. 动作命名与登记

每个资源固定使用动作名：`read`、`operate`、`write`、`sensitive_write`、`delete`、`secret_view`、`export`、`clear`、`quota`（仅 `user_admin`）。`DefaultRoles` 使用内置角色 key：`senior_admin`、`channel_operator`、`support`、`auditor`。
- superuser（`root`）不写策略行，`Can()` 短路放行。
- 资源定义放 `service/authz/resources_<name>.go`（与现有 `resources_channel.go` 等同风格）；`invitation` 资源从 `controller/invitation.go` 的 `init()` 移到 `service/authz/resources_invitation.go`（原处删除），避免 controller 里注册 authz 清单。
- `audit` 资源动作：`read`（L1/L4）、`export`（L1/L4，需会话 + proof `audit.export`）、`clear`（仅 root，含 retention 变更、清空、删证据）。
- 保留现有 4 个资源的 key：`channel`、`log`、`audit`、`task_plugin`；`channel` 增加 `delete`。

## 3. 动作与权限资源全清单（`authz.Catalog()` 顺序）

`channel`、`upstream_account`、`account_key`、`model`、`pricing`、`proxy`、`user_admin`、`api_token`、`redemption`、`invitation`、`subscription`、`log`、`audit`、`request_plugin`、`task_plugin`、`content`、`instance`、`system_setting`、`secret_rotation`、`admin_role`。共 20 个资源。每个资源的 `LabelKey` / `DescriptionKey` 英文源文案由实现给出，前端补 7 个 locale 翻译。

## 4. 管理接口 → 权限（`handlePermissionRoute`，全部经 `RequirePermission`）

所有管理组保留 `middleware.AdminAuth()`（`IsAdminRole`：role ≥ 30 且账号启用），组内每条路由再加 `RequirePermission(perm)`，并把 `AdminAuth()` 的组级门槛从 `RoleAdminUser` 改为 `RoleAuditor`。未列出的 root-only 组保持 `RootAuth`（superuser 短路，行为不变）或改为 `system_setting.*`（仅 root 基线拥有）。

### 4.1 `/api/user`（admin 组）
| 方法 路径 | 权限 | 备注 |
|---|---|---|
| GET `/api/user/`、`/search`、`/:id`、`/:id/oauth/bindings`、`/2fa/stats`、`/:id/rate_limit`、`/topup` | `user_admin.read` | L1/L3/L4 |
| PUT `/:id/rate_limit`、DELETE `/:id/rate_limit`、POST `/rate_limit/clear_group` | `user_admin.operate` | L1/L3 |
| POST `/manage`（disable/enable）、POST `/`（CreateUser，role=普通用户） | `user_admin.operate` | L1/L3；handler `canManageTargetRole`（非 root 管理员管理员目标需 targetRole < myRole 且 ≥30 → L3 不可动管理员） |
| PUT `/`（UpdateUser：显示名/分组/备注） | `user_admin.operate` | 改密/权限矩阵：handler 内要求 `user_admin.sensitive_write`（L1）且现有 proof；role 字段仍固定为原值 |
| POST `/manage`（add_quota）、POST `/topup/complete` | `user_admin.quota` | L1 |
| POST `/manage`（delete/restore/promote/demote）、DELETE `/:id`、DELETE `/:id/reset_passkey`、DELETE `/:id/2fa`、DELETE `/:id/oauth/bindings/:provider_id`、DELETE `/:id/bindings/:binding_type` | `user_admin.sensitive_write` | L1；恢复/删除管理员仍由 handler 的 root 检查约束；重置二步验证/密码类保留现有 proof（R90 🔐） |
| POST `/manage`（action=`set_role`） | `admin_role.write`（仅 root）+ 新 proof scope `admin.user.role` | 见 §5 |
| **新增** GET `/api/user/roles` | `user_admin.read` | 见 §6；L2 没有 read → 403，前端对 L2 隐藏 |

### 4.2 `/api/option/*` 与 `/api/group/*`
| 方法 路径 | 权限 |
|---|---|
| GET `/api/option/model_pricing`、`/model_pricing/issues`、POST `/model_pricing/convert`、`/model_pricing/preview` | `pricing.read`（L1/L4） |
| PATCH `/api/option/model_pricing`、POST `/api/option/rest_model_ratio` | `pricing.write`（L1） |
| GET `/api/group/`、POST `/api/group/preview` | `pricing.read`（L1/L4） |
| `/api/option/` 其余（GET/PUT/PATCH、log_storage、request_policy、passkey/domains、payment_compliance、channel_affinity_cache、waffo-pancake、batch） | `system_setting.read` / `system_setting.write`（仅 root） |
| `/api/prefill_group/*` | `system_setting.read`/`write`（仅 root） |

### 4.3 其他组
| 接口 | 权限 |
|---|---|
| `/api/account/*`（组改 `AdminAuth` + 逐条）：GET `/`、`/:id`、`/export`(元数据)=`upstream_account.read`；POST `/:id/test`、`/:id/usage`、`/batch/clear-error`、`/batch/refresh-usage`=`upstream_account.operate`；PUT `/:id`、POST `/`=`upstream_account.write`；POST `/import`、`/import/credentials`、`/batch/update-credentials`=`upstream_account.sensitive_write`；DELETE `/:id`、`/batch/delete`=`upstream_account.delete`（仅 L1）；GET `/export/credentials`=`upstream_account.secret_view`（仅 L1 🔐，handler 现有 proof `account.manage` + `upstream_account.secret_view`）；`/api/account/oauth/start|poll|complete`=`upstream_account.operate`。PAT 规则：有 `upstream_account.*` 权限的路由用 `DeclareAccessTokenPermissionRoute`（scope `upstream_account:<action>`）；账号 OAuth 保持 session-only |
| `/api/cpa/*`（组改 `AdminAuth` + 逐条）：GET settings/credentials/sources、sources/credentials=`upstream_account.read`；POST test、sources/test、credentials `:auth_index/usage`=`upstream_account.operate`；PUT settings=`upstream_account.write`；POST/PUT sources=`upstream_account.write`；DELETE sources=`upstream_account.delete`；POST credentials/import=`upstream_account.sensitive_write`。CPA 管理密钥证明（`cpa.*` scope）保持 handler 现有 root 校验（写管理密钥的 `PUT /settings` 实际操作中仍是 root-only 生效：handler 内 root 校验保留）；PAT 保持 session-only（既有 `accessTokenSessionRule` 行迁移为 `DeclareAccessTokenSessionRoute` 或权限规则声明） |
| `/api/redemption/*`：GET=`redemption.read`（L1/L4），POST/PUT/DELETE=`redemption.write`（L1） |
| `/api/invitation/*`：已有 `invitation.read`/`write`，基线 L1；路由已有 |
| `/api/subscription/admin/*`：GET=`subscription.read`（L1/L4），写=`subscription.write`（L1） |
| `/api/log/*`（错误监控等）、`/api/data/*`、`/api/task`、`/api/mj/`：`log.read`（L1–L4） |
| `/api/security-audit/*` GET、`POST /export` | `audit.read`；export 另 `audit.export` 权限 + 会话 + 现有 proof `audit.export` |
| `POST /api/security-audit/clear`、`PUT /api/security-audit/settings/retention` | `audit.clear`（仅 root）+ 现有 proof |
| `/api/models/*`、`/api/vendors/*` | `model.read`（GET、sync preview、operations preview）/`model.write`（写）；删除仍保留 handler root 检查（`removePricing`） |
| `/api/deployments/*` | `system_setting.read`/`write`（仅 root） |
| GET `/api/request_plugin/instances` | `request_plugin.read`（L1/L4） |
| PUT `/api/request_plugin/instances`、POST `/api/request_plugin/dry_run` | `request_plugin.write`（L1，R90 无二步验证） |
| GET `/api/task_plugin_options` | `task_plugin.bind`（L1；`request_plugin.write` 的保存需要绑定） |
| `/api/plugin/task/*` | 保持 RootAuth |
| GET `/api/system-info/instances`、`/sync` | `instance.read`（L1/L4） |
| DELETE `/api/system-info/instances/:node_name`、`/stale-instances`、POST `/instances/:node_name/rotation` | `instance.write`（L1），保留现有 handler 规则 |
| Cloudflare DNS GET=`instance.read`（L1/L4）；PUT/POST test=`instance.write` + 现有 DNS root proof（实际 root-only，因为 proof 政策对 DNS 要求 root） |
| `/api/performance/*`、`/api/performance/profile/*`、`/api/system-task/*`、`/api/system/tasks/*` | `system_setting.read`/`write`（仅 root） |
| `/api/custom-oauth-provider/*`、`/api/ratio_sync/*` | `system_setting.read`/`write`（仅 root） |
| `/api/channel/*`：现有表 + `DELETE /:id`、`POST /batch`、`DELETE /disabled`、`DELETE /ollama/delete` → `channel.delete`（L1）；`POST /:id/key` → `RequirePermission(channel.secret_view)`（L1 🔐）+ `SecureVerificationRequired`（proof 获取时校验 `channel.secret_view`，L2/L3/L4 拿不到） |
| `/api/status/test` | `log.read`（任何管理员） |
| 公告/首页内容 | 公告管理目前没有独立管理接口；`GET /api/notice`、`/api/home_page_content` 是公开读。管理写入口在 `/api/option/`（`Notice`/`HomePageContent` 键）。为满足 prd 第 22 行：新增 `content.read`（L1/L3）与 `content.write`（L1/L3）资源，并把 `/api/option/` 中 `Notice`、`HomePageContent` 两个键的读写改由 `PUT /api/option/` handler 内检查 `content.write`（路由先要求 `system_setting.write` 或 `content.write` 任一：实现用新路由 `PUT /api/option/` 挂 `RequireAnyPermission(system_setting.write, content.write)`，handler 内按键判定）。`/api/notice/stats`、`/api/announcements/stats` 公开不变。**若实现时发现公告管理已有其他路由，则以该路由挂 `content.read/write`。** |
| `/api/authz/catalog` | 改为 `admin_role.write`（仅 root）；前端等级页用 `/api/user/roles` |
| `/api/task_plugin_options` 见上 | |

> 实现时由测试内契约表（method + path + 权限 + 五级期望）逐条遍历 `engine.Routes()` 对账：每个管理路由必须有声明且期望与 prd 表一致。

## 5. 改等级（`set_role`）与越级管理

- `POST /api/user/manage` 新增 `action: "set_role"`，`value` = 目标 `role`（1/30/50/70/90，收到 10 按 90 处理；100 拒绝）。仅 root：路由权限 `admin_role.write`（仅 root 基线拥有）+ handler 内 `myRole == RoleRootUser`、浏览器会话（拒绝 PAT）、目标存在且不是自己、不是 root。二步验证：新 scope `admin.user.role`，context `{"user_id":<id>,"role":<normalizedRole>}`（`AdminUserRoleContext`，加入 `BindVerificationOperation` 严格校验；`securityVerificationPolicy` 与 `GetVerificationRequirements` 把它列为 root-only，同 `AuditClear`；`accessTokenVerificationScopes["admin.user.role"]=""`）。
- 审计：`recordManageAuditFor(c, id, "user.role_change", {"username","id","from_role","to_role","from_level","to_level","actor_level","verification_method"})`；所有管理写操作的自动审计（`finishAdminAudit`）保留并带 `actor_role` 数值（等级由 `/api/user/roles` 映射）。
- 改等级事务：`UpdateWithTx`（role 变化已计入 `authChanged` → AuthVersion 自增）、若新角色为普通用户则 `ClearUserAuthorizationInTx`、`BumpSyncTopic(SyncTopicAuthz)` + `ReloadPolicy`、`RevokeAllUserSessions`、`InvalidateUserTokensCache`。成功后返回 `{"role":<new>,"previous_role":<old>,"level":"L2"}`（`data` 内）。
- 越级管理：`canManageTargetRole(myRole, targetRole)` 为 `root || myRole > targetRole`（数值越大权限越高，天然正确）。所有调用点（GetUser、UpdateUser、AdminClearUserBinding、DeleteUser、CreateUser、ManageUser、AdminDisable2FA、AdminResetPasskey、custom_oauth 绑定解绑、user_rate_limit）+ `model.AdjustUserQuota`（`operatorRole != root && operatorRole <= user.Role` 拒绝，数值纠正后正确）。`DeleteUser` 的 `myRole <= originUser.Role` 改为 `!canManageTargetRole`；root 账号永远不可被禁用/删除/降级。`promote`/`demote` 保留（root + 现有 proof）：promote → 90（L1），demote → 1。

## 6. API 契约（前端对接）

### 6.1 `GET /api/user/roles`
权限 `user_admin.read`（L1/L3/L4/root）。响应：
```json
{"success":true,"message":"","data":{
  "roles":[
    {"role":100,"level":"L0","key":"root","name":"Root","rank":0,"builtin":true,"assignable":false},
    {"role":90,"level":"L1","key":"senior_admin","name":"Senior Admin","rank":1,"builtin":true,"assignable":true},
    {"role":70,"level":"L2","key":"channel_operator","name":"Channel Operator","rank":2,"builtin":true,"assignable":true},
    {"role":50,"level":"L3","key":"support","name":"Support","rank":3,"builtin":true,"assignable":true},
    {"role":30,"level":"L4","key":"auditor","name":"Auditor","rank":4,"builtin":true,"assignable":true},
    {"role":1,"level":"","key":"","name":"Common User","rank":5,"builtin":true,"assignable":true}
  ],
  "resources":[{"resource":"channel","label_key":"Channel Management","actions":[{"action":"read","label_key":"...","description_key":"..."}]}],
  "grants":{"root":{"channel":{"read":true}},"senior_admin":{},"channel_operator":{},"support":{},"auditor":{}},
  "sensitive_actions":["channel.secret_view","upstream_account.secret_view","user_admin.sensitive_write","audit.export","audit.clear","secret_rotation.write","admin_role.write"]
}}
```
- `name` 为英文源文案（前端 `t(name)` 翻译）；`grants` 是各内置角色 key 的基线矩阵（root 全 true，不含 per-user 覆盖）；`level` 用于显示 L0–L4；`rank` 0 最高。
- 同一结构体（`authz.RoleDescriptor` 增加 `role`、`level`、`rank` 字段）也出现在 `GET /api/authz/catalog`（仅 root）的 `roles[]` 里，原 `{"resources","roles"}` 契约不变。

### 6.2 设等级：`POST /api/user/manage` `{"id":<uid>,"action":"set_role","value":<1|30|50|70|90>}`
- 权限 `admin_role.write`（仅 root），浏览器会话 + 二步验证 scope `admin.user.role` context `{"user_id":uid,"role":value}`。
- 成功 200：`{"success":true,"message":"","data":{"role":70,"previous_role":1,"level":"L2"}}`。
- 失败：非 root → 403 `{"success":false,"code":"AUTH_INSUFFICIENT_PRIVILEGE","message":"Unauthorized, insufficient privileges"}`；目标 root/自己/更高或同级（非 root）→ 200 `success:false` `No permission to update users of same or higher permission level`；无效 role → 200 `success:false` `Invalid parameters`；缺/错二步验证 → 403 现有 `SECURITY_PROOF_REQUIRED`/`SECURITY_PROOF_CONTEXT_MISMATCH` 等。
- 兼容：`manage` 其它 action 不变；`role=10` 输入按 90 处理。

### 6.3 `GET /api/user/self` 与登录/刷新响应
`data.role` 仍为数值；新增 `data.role_info:{"level":"L2","key":"channel_operator","name":"Channel Operator","rank":2}`（普通用户 `level:""`、`key:""`、`rank:5`）。`data.permissions.admin_permissions` 为完整矩阵（新资源全包含），前端按 `admin_permissions[resource][action] === true` 决定菜单/按钮/路由守卫；🔐 只用于显示标记，服务端强制。

### 6.4 其它
- 路由权限错误统一 403 `{"success":false,"code":"AUTH_INSUFFICIENT_PRIVILEGE","message":"Unauthorized, insufficient privileges"}`（`RequirePermission` 现状）。
- 管理员操作不限流（R95）按 `IsAdminRole` 适用所有等级。

## 7. 测试（先红后绿）

- `service/authz`：全新库 `Init` 两次 → 五个角色（root/senior_admin/channel_operator/support/auditor）存在于 `authz_roles`，`casbin_rule` 全量与 `authz_roles` 全量两次完全相同；升级库（先写旧策略：`role:admin` 的 channel read/operate/write + log.read，用户 role=10）→ `MigrateAdminRoles` + `Init` 两次结果不变、role 10→90、role:admin 行清空；逐资源断言 L1–L4 基线矩阵等于 prd 表（表驱动）。
- `model`：`MigrateAdminRoles` 幂等、软删除行也迁移、root 不变、新库 no-op。
- `controller`：`set_role` 仅 root + 浏览器会话 + 二步验证（缺 proof 403、错 context 403、L1 403）、成功后 role/AuthVersion/会话吊销/审计事件 `user.role_change` 含 from/to level 与 actor level、`role=10` 规范化为 90、目标 root/自己拒绝；越级管理：L1 不能 disable L1/root，L2 不能 reset L2/L1，L3/L4 不能动管理员，L4 不能调额度，L3 可封禁普通用户；`GET /api/user/roles` 与 `self.role_info` 契约。
- `router`：路由权限矩阵测试——契约表列出每个等级 × 每个管理接口（method + path + 期望允许/拒绝），用真实 `SetApiRouter` 注册的路由与五个等级会话发请求，断言 403 `AUTH_INSUFFICIENT_PRIVILEGE` 或非 403（放行到 handler），与 prd 表逐格一致；另断言所有管理路由都在契约表里声明（防漏挂）。
- 先红：测试在改动前失败（新常量/接口/权限不存在，或旧行为放行 L2 删除渠道/看密钥等）。

## 8. 安全审计

- `model/audit_log.go` 的 `actor_role` 白名单扩展为 §1.4 的 `IsAdminRole || common || guest`；非 root 的 `actor_role IN (...)` 过滤改为 `common.NonRootAuditActorRoles()`（1,30,50,70,90）；root 仍看到全部。
- 管理写操作自动审计（`finishAdminAudit`，AdminAuth 门槛改 `RoleAuditor` 后覆盖全部 L1–L4）记录实际 `actor_role`；`user.role_change` 结构化事件带 `from_level`/`to_level`/`actor_level`。
- 审计读取可见性（root 行 `root_info` 只给 root）不变；`audit.read` 基线 L1/L4。

## 9. 升级与幂等

- 无 schema 变更（`users.role` 是 int，`authz_roles`/`casbin_rule` 已存在）。`main` 启动时 `model.InitDB()` → `MigrateAdminRoles()` → `authz.Init(model.DB)`；master 每次启动 upsert 内置角色元数据并按 `DefaultRoles` 重置内置角色策略行（幂等）。
- 升级兼容：`role=10` → 90 = L1 `senior_admin`，拥有原 admin 基础权限 + prd L1 新授予的权限；`root` 不变。
- 全新库：启动即存在 root + 四个新角色及策略；setup 创建的 root（role 100）不变。
