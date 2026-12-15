# M3 public key-usage frontend — test / production separation manifest

Status: **SOURCE READY (unverified locally; no push, no local test/build/install)**
Tree: `E:/MyNewProjects/Temp/new-api-sub2api-ops-backup-keyusage-20261212`
Baseline HEAD: `2c9c26a6105d995989d5175bee419c08eee8ff4f`
Branch: `feat/sub2api-ops-backup-keyusage-20261212`
Backend contract source (unchanged, frozen elsewhere): `research/m3-backend-source.md`

## 1. Production paths (new)

| Path | Bytes | SHA256 |
| --- | --- | --- |
| `web/src/features/key-usage/types.ts` | 2102 | `3D1EB49CCD8D0463E99AF242B821B5982AA802895B51B0AC392026CEBE498F21` |
| `web/src/features/key-usage/lib/parse.ts` | 5703 | `1FFEC5163F81D0F85957344BD34B34A5F648CC78BDC6EFBF299AC10DF1CCEE74` |
| `web/src/features/key-usage/api.ts` | 2677 | `BAF5D083E3B8D2D688072EA68F9B4B888E0330CCD3266C593BB2822F54EA6DE0` |
| `web/src/features/key-usage/index.tsx` | 1869 | `6EBFBBC59906E1620BAD721B7E4CF5B67851EC48FAD15067580430E90C28F476` |
| `web/src/features/key-usage/components/key-usage-lookup-form.tsx` | 8446 | `921B94D846C781EFEF1DE4F31138C6F0E3B2E370155E62F8B4EA9FE8967057C5` |
| `web/src/features/key-usage/components/key-usage-summary.tsx` | 3368 | `E0F0DEA4831DFD896C40CF1268CE7253E86D7C6B9928A14BAE9BBEDF28B00D4C` |
| `web/src/features/key-usage/components/key-usage-recent-logs.tsx` | 3566 | `108C070FFA8D8FA76B2DDDE4A5BFE6118C64DEC1E0CF88508B6AD3DA067448B7` |
| `web/src/routes/key-usage/index.tsx` | 928 | `7EBA09953972071CEA815683678D3FDCF11A84D63F782CD8D298FD0E6E98651B` |

## 2. Test paths (new)

| Path | Bytes | SHA256 |
| --- | --- | --- |
| `web/src/features/key-usage/__tests__/lookup.test.tsx` | 9021 | `07FCD866DDC80AD9769BAF37704B705876807B6BA8F983E1314CDD1D1EAFBC4B` |
| `web/src/features/system-settings/request-limits/__tests__/public-key-usage-toggle.test.tsx` | 4506 | `8B1BA1A230C78E96723F015DC847F20748C370BAA781A99DF8319250CDA8F8DA` |
| `e2e/web/tests/key-usage.spec.ts` | 10596 | `B9495896494EAEA89AA0BBA7E706EBA6A31ADFBD10BA7EC507F4C22C64947984` |

## 3. Modified existing files

| Path | Bytes | SHA256 | Change |
| --- | --- | --- | --- |
| `web/src/routeTree.gen.ts` | 70725 | `D09A2C9AAE787F811D152019F7EA8F19E9ACB91D90AF368A436A5E0C32D9B36A` | add `/key-usage/` (import, update, FullPath, To, ById, fullPaths, to, RootRouteChildren, FileRoutesByPath, routeTree) |
| `web/src/features/system-settings/request-limits/token-limit-section.tsx` | 5816 | `6954AA61868F7FE80E3A8E005E974CC9B581ED83D931EFDD842E7A5F961C8897` | add `public_usage_enabled` switch + batched save |
| `web/src/features/system-settings/security/section-registry.tsx` | 3718 | `1E3D17090BB25DABFEE512DCF5B06A2E014479614DC4B7B86DAF2B8E33CF4558` | pass new default value |
| `web/src/features/system-settings/security/index.tsx` | 1983 | `7CC18FD1C33F0CE2F860E5B4A1AD270B00281C4F86002A9BE09F85DC3248F0DB` | default `false` |
| `web/src/features/system-settings/types.ts` | 15909 | `65F955161B191959687D094F2795209CE62C8B8593287970127979C61200CC55` | `SecuritySettings` field |
| `web/scripts/add-missing-keys.mjs` | 299718 | `44F6043CD226363BCEE1E9F24EDEA1C7CD2C08C599D85EF2CAD8AF1768797333` | `keyUsageTranslations` batch (22 keys × 7 locales) |
| `web/src/i18n/locales/en.json` | 681637 | `3A3489BC5428AEFC20A9A0CFAA67D291BC76250C6E3994F0AB5424FA6F0FAC4A` | +22 keys |
| `web/src/i18n/locales/zh.json` | 658564 | `F4CA004E509389C430BD64571C5A7D33D50C030F912457A0EB36A55B54F2A59C` | +22 keys |
| `web/src/i18n/locales/zh-TW.json` | 660623 | `72A79DECF1338FCBD53DF2CD15A7823D0465EB5506D37483B79F8C093DA40521` | +22 keys |
| `web/src/i18n/locales/fr.json` | 769290 | `21EDEDF10FD44BFAC4B3519BF4C494D2F026A2073A0285C0AA1B2B38B38E753B` | +22 keys |
| `web/src/i18n/locales/ja.json` | 823888 | `801083AFD957D9066DE59D672F32C4192FCC50A49BA4BB713EC0F68459B9D7A3` | +22 keys |
| `web/src/i18n/locales/ru.json` | 987176 | `1A7D0CEC675FF26E8230A3B93C6F8AC2CA8E08A4EFD79E8515EBED1950CDF07B` | +22 keys |
| `web/src/i18n/locales/vi.json` | 792777 | `9C5B2D375BC0A4FB52F86E4AFEC66B19B6E9150C9C68D81E5D260BBBD2C8EC1E` | +22 keys |

Locale writes went through `web/scripts/add-missing-keys.mjs` (`22 translations applied × 7 = 154`) and then `node scripts/sync-i18n.mjs`; `_sync-report.json` reports `missingCount: 0` and `extrasCount: 0` for all seven locales.

## 4. Behaviour this tranche establishes

- `POST /api/key-usage/lookup` is called with `{api_key, turnstile_token?}`; the page never puts the key in a URL, path, header, storage, or rendered DOM.
- Request config is `skipAuthRefresh: true`, `skipErrorHandler: true`, `validateStatus: () => true`, so the uniform public 401 cannot enter the dashboard session-refresh path or show a session-expired toast, and cannot redirect to `/sign-in`.
- Response status mapping: 200 → parsed DTO; 401 → one generic "key unavailable" message; 404 → page disabled; 429 → rate limited; anything else → temporary failure.
- `parse.ts` rejects non-integer/negative counters, unknown `status`/`quota_source`/log `type`/coverage state, and missing windows; a malformed payload shows "Operation failed" instead of a fabricated zero.
- Coverage is rendered from the server value (`complete` / `retained_verified` / `partial` / `unknown`), never inferred.
- The route lives outside `_authenticated`, so no guard, no session bootstrap and no dashboard API is reachable from it.
- The admin toggle writes `token_setting.public_usage_enabled` as the exact string `"true"` / `"false"` through the existing `/api/option/batch` path and only when the value changed.

## 5. Open gates (root schedules; NOT claimed as passing)

1. No local `bun check -b`, `bun run test`, `oxlint`, `oxfmt`, Playwright, Go test, or database run was performed in this session.
2. `routeTree.gen.ts` was edited by hand to match the plugin's generated shape; CI's "Build production frontend and generate routes" step must confirm the generated file matches (`frontend-routes-*` artifact diff must be empty).
3. `web/src/features/key-usage/**` and `web/src/routes/key-usage/**` are new, so `format:check`/`oxlint`/typecheck have not yet been observed green.
4. Playwright requires a real backend with `token_setting.public_usage_enabled` writable by root and at least one created Key; the spec restores the option and deletes its Key in `finally`.
5. The rate-limit spec consumes the 5/min key allowance, so it must not run concurrently against the same key; the config already sets `workers: 1`.
6. `web/scripts/add-missing-keys.mjs` is a tracked, shared translation-input file; this tranche appended one batch and did not reorder existing batches.
7. `_reports/_sync-report.json` shows `untranslatedCount` 8 (ja), 9 (ru), 7 (zh) for pre-existing keys unrelated to this tranche.
