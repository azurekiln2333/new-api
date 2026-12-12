# IP and proxy management with optional mihomo

Parent: `12-10-account-management` and the local research file §3.1 (proxy), §3.2, §3.4. Depends on child 1 for the account → proxy link.

## Goal

Admins manage proxies/IPs like in sub2api, import airport (Clash) subscriptions, and optionally run mihomo so ss/vmess nodes become usable proxies. Without mihomo everything else works.

## Requirements

- R1. Proxy table and page with sub2api parity (`backend/internal/service/proxy.go:16-60`, `handler/admin/proxy_handler.go`): name, protocol (http/https/socks5/socks5h), host, port, credentials (encrypted), status, expiry, expiry warning days, failure mode (none/proxy/direct), backup proxy; list shows bound account count, latency, exit IP, country; test, quality check, stats, batch create/delete, import/export (sub2api `DataProxy`).
- R2. Clash yaml subscription import (file or URL): parse `proxies` and groups; ss and vmess nodes are stored and listed; secrets encrypted; unsupported node types reported, not dropped silently.
- R3. Optional mihomo sidecar: new-api generates mihomo config and pushes it through mihomo's external-controller; each selected node gets a local socks5 listener; accounts/channels use `socks5://<mihomo>:<port>`. Without mihomo configured, nodes import and display marked "mihomo not enabled" and cannot be selected; the server starts and all other features work. Compose example gets mihomo as an optional service.
- R4. Accounts (child 1) can select a proxy; channels keep their existing single proxy string unchanged (`relaykit/dto/channel_settings.go:35`).
- R5. Exit-IP probe endpoints follow sub2api (`proxy_probe_service.go:66-67`) with timeouts; probing never blocks requests.

## Acceptance

- [ ] Synthetic Clash yaml with ss/vmess/ws/tls nodes imports; counts and types match; no real subscription data in the repo.
- [ ] Server starts and all proxy pages work with mihomo absent (test); with mihomo present (CI service or mocked controller) a node becomes a usable socks5 proxy.
- [ ] Proxy test/exit IP/expiry/backup behaviour covered by backend tests; three-database CI matrix; Playwright for the page at desktop and 375px.
- [ ] Existing channel proxy behaviour unchanged (regression test).
