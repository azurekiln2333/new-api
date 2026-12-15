# PostgreSQL log retention test oracle

## 🔗 关联任务 / Related Issue
- Closes #

## 🚀 变更类型 / Type of change
- [x] 🐛 Bug 修复 (Bug fix)
- [ ] ✨ 新功能 (New feature)
- [ ] ⚡ 性能优化 / 重构 (Refactor)
- [ ] 📝 文档更新 (Documentation)

## 📝 变更描述 / Description
`TestLogRequestDetailCapacityReclamationDatabaseMatrix` treated ordinary PostgreSQL `VACUUM` as an unconditional physical-file shrink. PostgreSQL only promises reusable space, so the assertion failed on the supported PostgreSQL 16.16 job even though deletion and maintenance succeeded. The test now checks that the table is empty and logical capacity usage is zero while preserving the `reusable` maintenance state.

## 📸 运行证明 / Proof of Work
Hosted run `48680000442` failed only at `model/log_format_test.go:668` with `after=5988352` and `before=5947392`; the same PostgreSQL step reported `maintenance=reusable`. The source-bound diagnosis is recorded in `.trellis/tasks/12-08-agent-work-takeover/research/main-retention-postgres-48680000442.md`. The changed file passes `git diff --check`; hosted CI is required for the three-database verification.

## ✅ 提交前检查项 / Checklist
- [x] **人工确认:** 我已审阅并精炼全文，并对准确性与完整性负责。
- [x] **非重复提交:** 本修复针对 run `48680000442` 的唯一失败断言。
- [ ] **新功能关联 Issue:** 不适用。
- [ ] **事前沟通:** 不适用。
- [x] **功能范围:** 仅修改现有 PostgreSQL 数据库测试断言。
- [x] **非透传:** 不适用。
- [x] **范围聚焦:** 仅修改 `model/log_format_test.go`。
- [x] **本地验证:** `git diff --check` 通过；本地产品测试由 Actions 执行。
- [x] **安全合规:** 不含敏感凭据。
