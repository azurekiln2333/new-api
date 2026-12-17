# Playground three-task audit and completion

## Goal

核验 2026-12-05 的模型选择、原生联网搜索、会话导出任务在 `8c72298c4` 的真实剩余缺口，补齐能够独立验证的回归并保留已上线实现。

## Requirements

- 模型目录就绪即可选择，加载时允许打开并显示实际加载状态；完整目录可搜索，手机弹层在视口内并有可滚动模型列表。
- 原生搜索复用现有 Responses / Claude / Gemini 转换及引用显示；能力声明不存在时不凭模型名称或渠道类型捏造支持/不支持。
- 按后续 PR #139 (`f6069deed`) 和 `12-12-ui-navigation-and-playground/prd.md` 的 P3，保留 ZIP 导出、ZIP/旧 JSON 导入；验证 ZIP 内数据、选中集及整项目边界。
- 不编辑另一个工作树，不编辑本树 conversation-list.tsx、conversation-panel.tsx 或现有 navigation-playground.spec.ts。
- 新 UI 文案必须覆盖七语；没有文案变更则验证本次相关既有文案七语齐全。
- 本地仅 `git diff --check`；不执行 Vitest/Playwright/安装/构建。后续独立 Codex Review 与合批 Actions 验收由 T8 组长负责。

## Acceptance criteria

- [ ] 每个旧任务都有 source-bound 已完成/剩余项记录，ZIP 合约更正明确引用后续要求。
- [ ] 模型 selector 单测涵盖同一已打开组件从 loading 过渡到完整目录且保持选择意图；E2E 涵盖桌面与手机长目录、搜索、选择及滚动几何。
- [ ] ZIP 单测/E2E 检查消息、模型、参数、时间及项目归属，同时证明选中导出与项目导出互不扩大集合。
- [ ] 搜索来源组件有用户可见的引用展开回归；真实缺口（尤其能力前置预检）不标记为已完成。
- [ ] 交接文件列明精确路径、轻量检查结果及 Actions 待验收项，末行按阶段状态标记。
