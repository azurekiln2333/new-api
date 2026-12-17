# Playground Web Search pre-send hint

## Goal

在 Playground 中 Search 开关开启时，发送前展示所选模型的 Web Search 能力提示，准确告知系统是否已有能力信息，并保持用户对搜索开关的控制。

## Requirements

- 在 Playground 输入区域复用现有共享 `Alert` 组件和 Search 控件，不创建通用提示组件。
- 开关开启时展示与当前模型绑定的提示；关闭时不展示。提示应解释能力状态，并提供关闭 Search 的便捷动作。
- 不得按 provider 名、模型字符串模式或协议转换能力虚构模型支持/不支持结论。
- 不改变搜索请求、用户模型选择、发送/流式/附件行为。
- 提示文案须覆盖七语言，添加 focused component regression 和真实 Playwright 测试。

## Known capability boundary

当前 API 给 Playground 普通组返回 model IDs，channel pin hydration 也仅返回 eligible model IDs。模型目录的 `supported_endpoints` 表示 transport endpoint，而不是 hosted web-search tool 能力。Pricing 前端类型虽有 `capabilities?: ModelCapability[]`/`web_search`，服务端 `model.Pricing` 没有该字段且当前 `/api/pricing` 不发送它。自动组还可能由不同 channel/Key 最终处理。因此本任务只把“未核实、上游可能拒绝”作为真实状态提示；不能可靠地区分具体 unsupported model。确定支持/不支持仍需 dispatch 同源的 model/Key capability contract，记为未决产品/后端依赖，不在纯前端提示中猜测。

## Acceptance Criteria

- [x] Search 开启且 model ID 非空时显示 accessible status 提示，插值 model ID，并说明支持状态未核实、上游可能拒绝。
- [x] Search 关闭时隐藏提示；按钮可只关闭 Search，保留草稿且不发送。
- [x] Search toggle and its notice action are disabled while attachment conversion, submission, or generation is in progress; the in-flight request retains enabled Search settings.
- [x] model prop 改变时提示显示新 ID；model ID 为空时隐藏 model-specific 文案。
- [x] 未核实状态不禁用 Send、不自动改请求或选择；原生转换和引用逻辑未修改。
- [x] 三个新增文案已写入七个 locale，未修改 `web/scripts/add-missing-keys.mjs`；`bun run i18n:sync` 报告七语言 `missingCount: 0`、`extrasCount: 0`。
- [x] focused RTL 与 desktop/mobile Playwright 用例已加入；测试覆盖异步附件转换、提交期间禁用和无提交；本机依 pi-rules 只运行 `git diff --check`，测试运行结果待集成 Actions。
- [x] 本任务明确记录真实 unsupported-model 判断的 capability contract blocker，不宣称按模型识别出 unsupported upstream。
