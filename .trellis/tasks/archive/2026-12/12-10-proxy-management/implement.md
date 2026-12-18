# Implement — proxy management (one Pi, one worktree, one PR)

Worktree: `E:/MyNewProjects/Temp/new-api-proxy-management-<YYYYMMDD>`, branch `feat/proxy-management-<YYYYMMDD>`. It can start in parallel with child 1. It depends on child 1 only for `common/secret_box.go`, `accounts.proxy_id` and the account drawer. If child 1 has not merged, base the branch on child 1's branch and rebase onto main after child 1 merges. Do not duplicate `secret_box.go`.

Read first: `AGENTS.md`, `web/AGENTS.md`, `pi-rules.md`, the parent and this task's `prd.md`/`design.md`, child 1's `design.md`, and the sub2api files listed in the design (in full). Read new-api's `service/http_client.go`, `relaykit/dto/channel_settings.go`, the system task runner and `docker-compose.yml`.

Do not wait for root between steps. Report RELEASED per step and keep going.

## Steps

1. **Models + migration.** `model/proxy.go`, `model/proxy_node.go`, `model/proxy_subscription.go` with AutoMigrate registration, plus the one-time `import_proxy_key` link. Tests in one new `model/proxy_test.go`: CRUD, sealed password/config, the link migration run twice. Add the tests to the CI three-database selector.
2. **Probe, quality, fallback.** `service/proxy_probe.go`, `service/proxy_fallback.go` (LGPL notice). Use `httptest` for probe targets with the URLs injectable. Test the fallback chain: direct, backup, cycle, disabled backup.
3. **Clash import.** `service/proxy_clash.go`. Synthetic YAML covers 3 ss nodes, 2 vmess (one ws, one tls), 1 trojan, 1 unknown type, and 2 groups. Assert counts, types, unsupported list, sealed config, and re-import updating by name.
4. **mihomo client.** `service/proxy_mihomo.go`. A mocked controller asserts the generated config and the `PUT /configs` call. Test that disabled mihomo means no calls and nodes marked unavailable, that a push failure keeps the DB and returns a sync error, and that server startup with mihomo unset succeeds.
5. **Controller + routes.** `controller/proxy.go` under RootAuth. Tests in one new `controller/proxy_test.go`: 403 for non-root, password never returned, delete refused while bound, import/export in sub2api format.
6. **Child 1 import update.** Real `proxies[]` handling in `service/account_data.go`. Extend child 1's import test with proxy create/reuse and backup-by-name.
7. **Frontend.** `web/src/features/proxies/**`, the account drawer proxy select, sidebar, locales through the generator, and Vitest for both tabs.
8. **Playwright.** `e2e/web/tests/proxies.spec.ts`: create proxy, test (route-mocked), import synthetic YAML, mihomo-disabled banner, select a proxy on an account. Runs at 1440/375, light/dark.
9. **Compose.** Optional mihomo service commented in `docker-compose.yml`. A regression test (or CI step) checks that the default compose file still starts without it.

## Validation (Actions only)

All required checks green, including the three-database matrix and released-version upgrade. Existing channel proxy tests stay green unchanged.

## Review gate

Fresh-session Pi review of the PR (bugs only, file:line), fix, green, merge.

## Goal and acceptance

Goal: root manages proxies like in sub2api, imports Clash subscriptions, and with mihomo configured turns ss/vmess nodes into socks5 proxies that accounts can use. Without mihomo everything else works.
Acceptance: synthetic Clash import counts match and the unsupported nodes are listed. Startup and the page work with mihomo unset (test). The mocked controller receives the expected config. Proxy test/quality/expiry/fallback tests pass. The Playwright spec passes in both widths and themes. Existing channel proxy behaviour is unchanged.
