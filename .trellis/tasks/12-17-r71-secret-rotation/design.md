# R71 design

- Compare target commits `fa8e3cf7d`, `57d5075d9`, `ec6b416d4`, and `e1633dee9` with current main, not whole branch trees.
- Migrate secret envelope/key-ring logic and tests only in `common/secret_box.go` and `common/secret_box_test.go`.
- Add `secret_box_fingerprint` to current heartbeat info and a pure registry comparison helper in `service/system_instance.go`; extend `service/node_sync_test.go` for stale/missing/mismatch behavior.
- Wire a dedicated endpoint into the existing root-only `systemInfoRoute`; keep current `/instances` payload and DNS overview untouched. Use the existing instance UI/API clients to show warning status without weakening auth.
- Existing system info API currently exposes only instances and sync. Main still has DNS rotation and node-health paths absent from R71; retain them.
- Any front-end behavior uses existing `Alert` or equivalent components after inspecting actual available components/call sites; no new generic component. All UI strings use `t()` and seven locales via sanctioned translation helper workflow. `web/scripts/add-missing-keys.mjs` itself is immutable for this task.
