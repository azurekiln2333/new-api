# Design — IP and proxy management with optional mihomo

Parent: `12-10-account-management/prd.md`. Research: `handoff-account-mgmt.md` §3.1, §3.2, §3.4. Port from `D:/My2KProjects/sub2api` (LGPL-3.0): `backend/ent/schema/proxy.go`, `internal/handler/admin/proxy_handler.go`, `internal/service/admin_proxy.go`, `internal/service/admin_service.go:630-690` (quality targets), `internal/service/proxy_fallback.go`, `internal/repository/proxy_probe_service.go`. Ported Go files keep the LGPL notice.

## 1. Boundary

New `proxies` and `proxy_nodes` tables, `/api/proxy` endpoints, a Proxies page, and an optional mihomo integration. Existing channel proxies keep the single string in `relaykit/dto/channel_settings.go:35` and `service/http_client.go`, unchanged. Accounts (child 1) gain a proxy selector. The server never requires mihomo.

## 2. Data model

`model/proxy.go` (`Proxy`, ported from `ent/schema/proxy.go:30-70`):

| Field | Type | Notes |
|---|---|---|
| Id | int PK | |
| Name | varchar(100) not null, unique index | sub2api resolves `backup_proxy_name` by name |
| Protocol | varchar(20) | `http`, `https`, `socks5`, `socks5h` (`proxy_handler.go:31`), plus `mihomo` for node-backed proxies (section 5) |
| Host | varchar(255) | |
| Port | int | |
| Username | varchar(100) | |
| Password | text | AEAD envelope (`common/secret_box.go` from child 1, purpose `proxy-password`) |
| Status | varchar(20) | `active`, `disabled` |
| ExpiresAt | int64, 0 = never | |
| FallbackMode | varchar(20) | `none`, `proxy`, `direct`; code default `none` |
| BackupProxyId | *int | self reference |
| ExpiryWarnDays | int | code default 7 |
| NodeId | *int | set when the proxy is a mihomo listener for a `proxy_nodes` row |
| LastLatencyMs, LastExitIp, LastCountry, LastCheckedAt, LastQuality | probe results; LastQuality is JSON | |
| CreatedTime, UpdatedTime, DeletedAt | | |

`model/proxy_node.go` (`ProxyNode`, Clash subscription nodes):

| Field | Type | Notes |
|---|---|---|
| Id | int PK | |
| SubscriptionId | int, index | |
| Name | varchar(255) | Clash node name |
| Type | varchar(20) | `ss`, `vmess`, `trojan`, `vless`, `hysteria2`, `socks5`, `http`, … as parsed |
| Server, Port | | |
| Config | text | AEAD envelope of the node's full Clash mapping (contains passwords/uuids) |
| Supported | bool | false for types mihomo cannot run or the parser does not know; `UnsupportedReason` text |
| ListenerPort | *int | local socks5 port assigned in mihomo |

`model/proxy_subscription.go` (`ProxySubscription`): name, source (`file`/`url`), URL (sealed: subscription URLs carry tokens), last fetched time, node count, groups JSON (Clash `proxy-groups` names and members, for display).

## 3. Account → proxy link and import hand-off

- `accounts.proxy_id` already exists (child 1). The account drawer gains a proxy select: active proxies plus mihomo listener proxies. Inactive nodes show "mihomo not enabled".
- On its first migration, child 2 links accounts imported before this child existed: `Extra.import_proxy_key` is resolved through `buildProxyKey` against the imported proxies, written to `proxy_id`, and the extra key is cleared. This is idempotent.
- Child 1's import/export gains real `proxies[]` handling: create or reuse by proxy_key, and resolve backup by name, as in `account_data.go:255-300`.

## 4. Proxy operations (`/api/proxy`, RootAuth)

List (with bound account count), Get, Create, Update, Delete (refused while accounts are bound unless `force`, which also clears their `proxy_id`), BatchCreate (text lines `protocol://user:pass@host:port`), BatchDelete, Test, CheckQuality, Stats, GetProxyAccounts, Export, and Import (sub2api `DataProxy`).

- **Test:** a request through the proxy to `http://ip-api.com/json/?lang=zh-CN` with fallback `http://api64.ipify.org` (`proxy_probe_service.go:66-67`), 15 s timeout. It stores latency, exit IP and country.
- **CheckQuality:** sub2api `proxyQualityTargets` (openai/anthropic/gemini/grok URLs with allowed statuses, `admin_service.go:639-690`), 15 s request and 10 s header timeouts, 8 KiB body cap. It stores per-target ok/latency/status.
- **Expiry:** the list shows `expiring_soon` when `ExpiresAt - now < ExpiryWarnDays`. An hourly job (existing system task runner) applies `ResolveProxyFallbackTarget` (`proxy_fallback.go:12`) to accounts on expired proxies: switch them to the backup proxy, direct, or leave them. It is cycle-safe and records the original proxy in `accounts.extra.proxy_fallback_origin_id` for manual revert.
- Probes run in a bounded worker (max 4 concurrent) and never on request paths. Probes and fallback never touch channels.

## 5. Clash subscription import and optional mihomo

- Import from file upload or URL. The URL is fetched once with a 20 s timeout and a 5 MiB cap, and the fetch uses no proxy. Parse YAML `proxies` and `proxy-groups` with `gopkg.in/yaml.v3`; check it is already in `go.mod`, otherwise add it. Every node is stored. Unknown or unsupported types are stored with `Supported=false` and listed in the import result (`{created, updated, unsupported:[{name,type}]}`), never dropped silently. Re-importing the same subscription updates nodes by name.
- **mihomo optional:** settings keys `proxy.mihomo_controller_url` (e.g. `http://mihomo:9090`), `proxy.mihomo_secret` (sealed, root-only, write-only), `proxy.mihomo_listen_host` (host name accounts use, e.g. `mihomo`) and `proxy.mihomo_port_base` (default 17890). When the URL is empty, mihomo is disabled: nodes import, list and export normally, show "mihomo not enabled", and cannot be selected. The server starts and every other feature works. A test asserts this.
- When enabled, "Enable node" assigns a listener port, regenerates the mihomo config (`proxies:` from the selected nodes, `listeners:` with `type: socks`, `port`, `proxy: <node name>`), and pushes it with `PUT {controller}/configs?force=true` body `{"payload": "<yaml>"}` and `Authorization: Bearer <secret>`. It then creates or updates a `Proxy` row (`protocol=socks5`, `host=mihomo_listen_host`, `port=listener`, `NodeId` set) so accounts select it like any proxy. Disabling a node removes its listener and its proxy row; the delete is refused while accounts are bound.
- If a push fails, the database state stays and the node shows "mihomo sync failed: <class>" with a Retry sync button. Startup never blocks on mihomo.
- Compose: `docker-compose.yml` gains a commented, optional `mihomo` service (image `metacubex/mihomo` pinned to a release tag, external-controller enabled, secret from env). The README section explains enabling it.
- Risk note shown on the page: airport exit IPs are shared, so OAuth accounts on them face a higher risk-control rate.

## 6. Frontend (`web/src/features/proxies/`)

Same structure as child 1, with these tabs:
1. Proxies (table with protocol, host:port, status, expiry/expiring-soon badge, latency, exit IP + country, bound accounts count, row actions test/quality/edit/delete, bulk delete/test, import/export, batch create).
2. Subscriptions (import from file or URL, node list grouped by Clash group, type badge, supported/unsupported, enabled/listener port, mihomo status banner).

The sidebar item "Proxies" sits under Admin after Accounts, root only. It supports phone width, both themes and seven locales.

## 7. Compatibility

Additive only. No channel code path reads the new tables. The upgrade adds three tables plus the one-time `import_proxy_key` link. Rollback: the old binary ignores the new tables. Tests are written with synthetic YAML only and never use `iKuuu_V2.yaml` content.
