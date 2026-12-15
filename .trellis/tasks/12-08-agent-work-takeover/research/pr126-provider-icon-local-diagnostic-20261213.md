# Research: PR126 provider icon local-only failure

- Query: Diagnose the original OpenAI SVG assertion failing only in the local PR126 integration run, preserving the original assertion.
- Scope: internal; target tree `E:/MyNewProjects/Temp/new-api-model-capacity-integration-20261213`; exact local and previously downloaded hosted logs.
- Date: 2026-12-13

## Findings

### Confirmed conclusion

The hosted run already passes this original assertion. The local run fails the SVG child assertion rather than provider discovery or accessibility. There is no evidence supporting a product icon change or a weaker assertion. The next useful evidence is the original dynamic-import rejection, which the shared loader currently converts into a placeholder.

- `E:/MyNewProjects/Temp/new-api-reset-20261212/pr126-r44-3569d-v22.log:163,171,250` records 5,158ms followed by `expected null not to be null` at test line 1590.
- `E:/MyNewProjects/Temp/new-api-reset-20261212/pr126-49026054740-frontend-failed.log:3556` records the same named original test PASS in 172ms, despite 55 other failures in the old hosted suite. The shared Lobe suite is 9/9 PASS at line 4744.
- Target `web/src/features/models/__tests__/model-key-route.test.tsx:1574` mounts real Models; lines 1579–1582 already call `vi.dynamicImportSettled()` inside `act`. Lines 1588–1590 preserve provider title, aria-hidden and a real SVG descendant. Raising a timeout does not recover a rejected import.
- Target `web/src/features/models/components/model-key-route-card.tsx:214` uses the existing aria-hidden provider wrapper and `getLobeIcon(provider?.icon ?? props.model, 28)` at line 219. `web/src/lib/model-provider.ts:63` supplies OpenAI.Color; the installed metadata has `hasColor:false`, so `web/src/lib/lobe-icon.tsx:148` correctly selects Mono.

### Files and actual loading path

- Target `web/src/lib/lobe-icon.tsx:165–179`: React.lazy dynamically imports `@lobehub/icons/es/${baseKey}/components/${variant}.js`; a catch silently returns the initial-letter placeholder. `LAZY_ICONS` at line 67 caches this Lazy component for the process, including its caught fallback. This is a precise diagnostic point: the original exception is absent from both local failure output and the DOM dump.
- Target `web/vitest.config.ts:26–39`: only `@` is aliased; Lobe packages and antd-style are inlined. No preserveSymlinks, server.fs.allow or icon-specific resolution override exists.
- `E:/MyNewProjects/Temp/local-ci-tools/verify.ps1:158–179` creates the temporary web/node_modules junction to `E:/MyNewProjects/Temp/local-ci-tools/web-deps/node_modules`; lines 190–204 validate and remove it on exit. It was absent during this read-only inspection, consistent with cleanup.
- Actual package `E:/MyNewProjects/Temp/local-ci-tools/web-deps/node_modules/@lobehub/icons/package.json` is 5.22.0, matching target `web/bun.lock:362`. Installed Vite 8.1.5 and Vitest 5.0.4 match lock entries at 2566/2568. React is locked at 19.2.8. No dependency installation was performed.
- Actual `.../@lobehub/icons/es/OpenAI/components/Mono.js:21` returns an SVG and imports its title from extensionless `../style` at line 14. `.../OpenAI/style.js:1` is `TITLE = 'OpenAI'`. Both files exist. Installed toc contains OpenAI. No nested React installation appears under @lobehub/icons/node_modules; its sole direct child is lucide-react.
- Current target lobe-icon.tsx SHA256 `C13845F03E75DE53E184151D4290457645F0F4E8B6E13A6A401AA524AEC462DB` equals the main working-tree copy. vitest.config.ts SHA256 `FFC1B1AA3226833D9804586A1B260950170699D3FE023493DD90F703E5D97594` also equals main.

### Read-only exclusions

- Test resets real timers at `model-key-route.test.tsx:897`; its first fake-timer case starts at line 1703, after the icon test. This is not an inherited fake-timer stall.
- Rspack webpackInclude is not applied by Vitest; the existing `web/src/lib/__tests__/lobe-icon.test.tsx:37` explicitly documents this. Changing the production Rspack filter cannot repair this Vitest result.
- A read-only Node tinyglobby query using the installed Vite glob options, package es root, pattern `*/components/*.js`, ignore `**/node_modules/**`, and caseSensitiveMatch:true returned 1,631 files including the exact OpenAI/Mono path. The same query without ignore also returned 1,631 files. This excludes an empty glob caused merely by the real path containing node_modules. It was filesystem enumeration only; no product import, test or build ran.

### Smallest next diagnostic and conditional fix

1. The main integration owner should record the original rejection at the existing lazy-import catch on the next authorized focused run, including error.name/message/cause and the requested module path. Keep title/aria-hidden/SVG assertions unchanged. Do not assert a placeholder as success. A temporary diagnostic belongs in an approved isolated validation copy; this researcher did not modify the loader, test, configuration or wrapper.
2. If the rejection is Vite's serving allow-list error, extend only test configuration `server.fs.allow` with the resolved real installed icon directory, derived from `realpathSync(require.resolve('@lobehub/icons/package.json'))` and dirname; retain the project root and normal defaults. This permits the exact package rather than the entire Temp directory. Do not use fs.strict:false.
3. If rejection is an unresolved computed bare import / extensionless style import, change only Vitest's resolver/inlining setup after recording that exact path. The current inline rule already includes the package; adding an identical inline rule does nothing. An exact icon directory alias is a diagnostic candidate, not an established fix. Do not change shared product loading until this distinction is resolved.
4. If import resolves but no SVG mounts, record the provider wrapper innerHTML after dynamicImportSettled and inspect real module default shape; no existing log proves that case.

### Primary implementation references and related specs

- Installed Vite `.../vite/dist/node/chunks/node.js:28628–28765` implements variable dynamic import, converting a missing glob entry into `Unknown variable dynamic import`; lines 29000–29020 implement the glob scan.
- Same file `:1886–1915` resolves package.json using safeRealpathSync unless preserveSymlinks is set; `:32508` does the same for files. This confirms that the junction target becomes a real out-of-worktree dependency path.
- Same file `:19954–19971` implements the fs allow-list failure; `:20080` gates module loading.
- Installed Vitest `.../vitest/dist/chunks/index.B8VfM7Mf.js:1979` derives allowed roots from config/workspace and the Vitest runtime; `:9244` appends them. `:1121–1124` explicitly documents out-of-root imports being marked safe by import analysis. This supports checking allow-list versus computed-import behavior; it does not prove which exception occurred in the swallowed catch.
- `.trellis/spec/frontend/index.md` delegates frontend rules to web/AGENTS.md. `.trellis/spec/frontend/model-selection.md` requires decorative vendor icons to remain aria-hidden and mounted-query assertions to await observable state. Target `web/AGENTS.md:183` requires real code paths and forbids mocking the tested behavior.
- External references: installed primary source versions above; no external dependency recommendation is required.

## Caveats / Not Found

The exact rejection is not recoverable from the provided local log because lobe-icon.tsx catches it without logging. The integration owner resolves this by capturing that exception during the next authorized run; this report does not claim the conditional fs.allow change is validated. No build, test, dependency installation, Git action or product/test/wrapper/config change was performed. Only this research file was written.
