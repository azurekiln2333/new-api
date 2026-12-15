# ⚠️ 提交说明 / PR Notice

## 🔗 关联任务 / Related Issue
- R31: hidden-channel management filters

## 🚀 变更类型 / Type of change
- [x] 🐛 Bug 修复 (Bug fix)
- [ ] ✨ 新功能 (New feature)
- [ ] ⚡ 性能优化 / 重构 (Refactor)
- [ ] 📝 文档更新 (Documentation)

## 📝 变更描述 / Description
管理列表的 All、Enabled、Disabled 均排除隐藏渠道；Hidden 显示所有隐藏渠道。统一在计数和分页前应用筛选，并将旧的 Not hidden URL 或本地偏好映射为 All。列表和搜索继续显示 hidden 为 NULL 的历史记录。

## 📸 运行证明 / Proof of Work
- `git diff --check` passed.
- Baseline run 48605201446 recorded the expected hidden-filter regressions: backend count/page failures and six frontend failures.
- Final-head run 48634986033 is running; hosted database, frontend and browser checks are pending.
- Local product validation was not run.

## ✅ 提交前检查项 / Checklist
- [ ] 人工确认：维护者已审阅并对描述负责。
- [x] 非重复提交：已检查开放 PR，没有其他 R31 隐藏筛选 PR。
- [x] 新功能关联 Issue：不适用，属于 bug 修复。
- [x] 事前沟通：按用户已批准的 R31 范围实施。
- [x] 功能范围：只改变管理列表可见性，不改变渠道状态、转发或计费。
- [x] 非透传：与透传行为无关。
- [x] 范围聚焦：只改 R31 的筛选逻辑和筛选选项。
- [ ] 本地验证：由 GitHub Actions 执行最终头验证。
- [x] 安全合规：未加入敏感凭据。
