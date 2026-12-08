# Homepage delivery — 2026-12-08

## Authorized requirement and current gap

The user explicitly requested completing the inherited frontend homepage on
2026-12-08. Original queue p2 item 3 and `brief-pi-homepage.md` under
`E:/MyNewProjects/Temp/new-api-key-routing-notes-20261206/` define this already
approved slice. Intake found the homepage branch clean at the old main baseline,
with no implementation or source handoff. It has now been fast-forwarded to
`ee0010dce` in `E:/MyNewProjects/Temp/new-api-homepage-20261208`.

Replace the default multi-section hero with a polished compact AzureKilnAPI /
天青窑 page inspired by `D:/azurekiln-company/index.html` and `kiln/` assets.
Retain configured custom URL/HTML/Markdown homepage behavior, existing public
navigation and its scroll-collapse behavior, sign-in/dashboard destinations,
language/theme controls, and protected new-api / QuantumNous attribution.

## Design and boundaries

- One spacious hero and at most one compact supporting section, then the
  existing footer; target roughly one to two screens on ordinary desktop.
- Use porcelain/celadon in light mode and ink-dark/celadon in dark mode, with
  serif display typography and restrained monospace details. Reinterpret the
  source's glaze rather than importing its global scripts or unrelated company
  navigation, coordinates, external links, fabricated metrics or loaders.
- Hero includes the approved kiln tagline, a primary enter-console action, a
  bounded lazy decorative glaze canvas, and elapsed site age from public status.
  Cursor ring/dot and click glow are homepage-only and disabled for touch/coarse
  pointers and reduced motion. Canvas pauses offscreen/hidden; cleanup releases
  observers, handlers and animation frames. Static fallback remains attractive.
- Preserve `PublicHeader` scrolling and actions; remove its requested public
  version badge only. Console version controls remain at their existing owner.
- Reuse `PublicLayout`, `Footer`, existing navigation/link/button/theme/language
  mechanisms and system status cache. New homepage-specific decorative visuals
  are required because the repository has no kiln/glaze visual component.
- Add `site_started_at` (Unix seconds) to `/api/status`, derived via GORM from the
  earliest positive admin/root `users.created_at`. Cache the successful value
  without per-render or per-second database polling. Do not fabricate a date
  from process start; absent/uninitialized/error data must not display a false age.
  The public response contains only the timestamp, never account information.
  No schema changes or authentication behavior changes.
- Add the field to the existing frontend status contract/store mapping; display
  duration using current language/number utilities with predictable unit semantics.
- New locale copy is authored in `web/scripts/add-missing-keys.mjs`; generated
  seven-locale artifacts and sync run only in hosted Actions, then are reviewed
  and applied by root. No direct locale edits.

## Ownership

- Homepage frontend implementer owns `web/src/features/home/**`, its scoped new
  stylesheet, `public-header.tsx` and necessary existing header regression tests,
  frontend status type/store mapping, locale generator and homepage browser spec.
- Timestamp backend implementer owns the narrow model timestamp query/cache,
  `controller/misc.go`, one focused backend regression/matrix test and its explicit
  selector in `.github/workflows/ci.yml`. It must report exact files before edits.
- Root owns all Git operations, artifact application, integration and PR/release.
  Independent checker verifies the combined source and acceptance evidence.
  Other existing Pi worktrees and unfinished PRs retain their current ownership.

## Execution and acceptance

1. Read source design and current homepage/navigation/components; record preserved
   functions and selected design in the implementation handoff.
2. Implement the frontend and public timestamp in the existing isolated branch.
3. Cover default/custom homepage behavior, CTA destination, theme-responsive layout,
   timestamp ticking and unavailable values, reduced motion/coarse cursor behavior,
   header scroll collapse and absence of public version badge. Real desktop/mobile
   Playwright covers the visible design and navigation and exports screenshots.
4. Timestamp regression covers role filtering, earliest positive creation time,
   empty data, stable cache behavior and public response. Run the actual SQLite,
   MySQL and PostgreSQL matrix in Actions; record exact versions and results.
5. Independently review, commit each completed slice, push a PR, apply only relevant
   hosted locale/formatter artifacts, and repair final-head failures. All product
   tests/builds/typechecks/lint/formatters/generators/browser execution run in Actions.
6. Merge only after applicable CI succeeds, then follow release and distinguish it
   from the separately observed production version. Recycle only accepted clean work.

The broader takeover remains in progress. This slice does not authorize unrelated
feature removal, public-header behavior changes, backend defaults or pricing changes.
