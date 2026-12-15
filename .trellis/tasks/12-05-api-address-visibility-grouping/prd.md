# P2 API address visibility and instance grouping

## Goal

P2 API address visibility and instance grouping

## Requirements

- TBD

## Acceptance Criteria

- [ ] TBD

## Notes

- Keep `prd.md` focused on requirements, constraints, and acceptance criteria.
- Lightweight tasks can remain PRD-only.
- For complex tasks, add `design.md` for technical design and `implement.md` for execution planning before `task.py start`.
# P2 API address visibility and instance grouping

## User requirement

Brief 2026-12-04: “系统设置的 API 地址支持隐藏：隐藏的地址不在首页和用户侧地址列表（含 API Key 页复制地址）显示，管理端仍可见并标已隐藏。首页改为按实例分组：一个实例一张卡片，列出绑定到该实例的地址；未绑定实例的地址各自一张卡片。”

## Acceptance criteria

- Admins can hide an address and still see it marked hidden in management.
- Hidden addresses are absent from home and user-facing/API-key copy lists.
- Home groups addresses by bound instance; unbound addresses are separate cards.
- Existing permissions, copy behavior and bindings remain.
- Focused tests cover visibility and grouped/ungrouped cards.
- Hosted database/frontend checks pass on the exact pushed SHA; no local build/test/DB probe.
