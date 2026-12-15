# 执行清单

## 派工（2026-12-15）

| Pi | 任务 | 工作区 / 输出 |
|---|---|---|
| wAC:p28（tab4） | 审查 #170（head `ed22e1471`）；之后依次审查 #161、#168、#157、#152、#143 的当前 head | `review-pr<N>-<head>.md` |
| wAC:p29（tab4） | 修 #170：等 CI 和 p28 审查结果，修掉所有失败和 bug，补 R94 四条回归测试；之后修 #126、#108、#102 | `E:\MyNewProjects\Temp\new-api-pr170-20261215` 等 |
| wAC:p2A（tab4） | 分类命名分支、`backup/*`、`archive/*`（共 65 个） | `branch-triage-20261215.md` 前半 |
| wAC:p2B（tab4） | 分类 `wip/*`（67 个） | `branch-triage-20261215.md` 后半（单独文件 `branch-triage-wip-20261215.md`） |
| wAC:p2–p5（tab3） | 继续：R82+R76、R93、异常行为性能、#167 | 见 `dispatch-20261215-audit.md` |

报告和审查文件都放在 `E:\MyNewProjects\Temp\new-api-key-routing-notes-20261206\`。

## 步骤

- [ ] 1. #170：p28 审查 → p29 修复 → root 推送（数 CI）→ 全绿 → 合并 → 跟踪 `docker-fork.yml` 发布。
- [ ] 2. #161、#168：p28 新审查干净 → root 合并 → 跟踪发布。
- [ ] 3. #165、#167：CI 结果 → 修复 → 合并。
- [ ] 4. #157、#152、#143：新审查 → 取消草稿 → CI → 合并。
- [ ] 5. #126、#108、#102：p29 修复、解决冲突 → CI → 审查 → 合并。
- [ ] 6. p2A/p2B 分类完成 → root 复核 → A/D 类删除远程分支（先记 SHA）→ C 类开 PR 进入步骤 1 的流程 → B 类并入对应 PR。
- [ ] 7. t1 交付（R82+R76、R93、异常行为）开 PR → 审查 → 合并。
- [ ] 8. 每个合并后的 PR：删除远程分支，回收工作区到 `ARecyclerBin`。
- [ ] 9. 收尾：`gh pr list --state open` 为空；远程分支只剩 main 和进行中的 PR；更新 `research/handoff.md` 顶部检查点。

## 验证命令

- 节流：`gh run list -R azurekiln2333/new-api --workflow ci.yml --event pull_request --limit 100 --json databaseId,status -q '[.[]|select(.status!="completed")]|length'`，小于 2 才推。
- 分支：`git cherry origin/main origin/<分支>`；`git rev-list --count origin/main..origin/<分支>`。
- 本地测试：`pwsh -File E:\MyNewProjects\Temp\local-ci-tools\verify.ps1 go|web <worktree> [targets]`。

## 回滚

- 合并后发布失败或线上回归：`git revert -m 1 <merge>` 开 PR 回滚，或在设置页关闭对应开关（#170 相关：「CPU 过载时将请求排队」）。
- 误删分支：按 `branch-triage-20261215.md` 里记录的 SHA，用 `git push origin <sha>:refs/heads/<分支>` 恢复。
