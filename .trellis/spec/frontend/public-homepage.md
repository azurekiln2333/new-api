# Public homepage and site age

## 1. Scope / trigger

Apply when changing the default homepage, its public status projection, public
navigation or decorative effects. Configured URL/HTML/Markdown homepages remain
separate supported modes. Protected new-api / QuantumNous attribution remains.

## 2. Signatures

- `model.GetSiteStartedAt(ctx context.Context) int64` reads the earliest positive
  administrator/root `users.created_at`, including retained soft-deleted rows.
- `GET /api/status` returns `data.site_started_at` in Unix seconds.
- `mapStatusDataToConfig` maps it to optional `siteStartedAt`; absent, nonnumeric,
  nonpositive and non-safe-integer input maps to zero, clearing stale values.
- `SiteAge` displays complete calendar months followed by remaining
  days/hours/minutes/seconds. `getSiteAgeParts(startedAt, now)` accepts Unix
  seconds and returns those five parts.

## 3. Contracts

The model uses a portable GORM projection of `created_at` only, filters
`role >= RoleAdminUser AND created_at > 0`, and caches a positive result under a
mutex for the current DB handle. Nil DB, empty data and query errors return zero
and remain retryable. There is no schema change or user-data exposure. Compute
this value before taking the public status option-map read lock.

The frontend never substitutes process uptime for site age. A positive timestamp
starts the local clock even if it arrives after initial rendering; the visible
timer remains unavailable until the current clock reaches that date. Invalid
input does not start a timer. Formatting uses `toIntlLocale` and shared number
utilities, and language changes update labels and formatting.
Count complete months using the existing calendar library, anchor the remainder
at the start date plus those months, then split remaining seconds. Month-end and
leap-year cases must retain calendar semantics; do not divide elapsed days by30.

Only the default homepage mounts KilnHome. Preserve custom iframe sandbox and
theme/language messages, isolated HTML and Markdown rendering, navigation and
auth/signup access. The default hero uses the live glaze reference, the two-line
title and a decorative kiln-temperature readout/gauge/state. View models keeps
the public `/pricing` destination. The body contains no repeated AzureKilnAPI
brand, Explore link, From a spark copy or Docs link; header navigation is retained.
The hero also omits the top kiln-name kicker and orange indicator, the visible
KILN TEMP label, and the bottom pointer/touch interaction-hint paragraph. Preserve
temperature values, gauge/state and accessible labels when removing visible copy.
The public header site title and links identified by `/pricing`, `/rankings` and
`/about` use bold weight on desktop and mobile; other links and auth controls keep
their existing typography and behavior.
Wrap the existing default-home Footer in the same kiln-shell background and
preserve its New API / QuantumNous attribution and custom footer content. The
homepage groups site copyright, optional legal links and protected attribution
in `[data-slot='footer-copyright']`, paired with site age on desktop and stacked
centrally on phones. Configured `footerHtml` keeps its independent render path.
Other pages and configured custom-home modes retain their own footer behavior.
Only the public version badge is removed; console version controls retain their
owner.

Decorative code loads after first paint. Hero text is non-selectable, including
WebKit's prefixed property; non-interactive hero content passes pointer hits to
the hero. Only action links/buttons restore pointer events, retaining keyboard
and screen-reader access. Fine mouse input warms the glaze and clicking adds
kiln heat; the readout describes this illustration, not server telemetry. Touch
and pen ignite on a primary tap released within 500ms and a 10px radius. Any
move beyond 10px (even when the pointer returns), cancellation, secondary touch,
long press or action-control interaction does not ignite. Native pointer
listeners are passive and never capture or prevent scrolling. One gesture
owner triggers both the heat burst and click glow; the glow is outside the
fine-pointer-only cursor container.

Reduced motion retains a static visual and1180°C readout without an animation
loop, cursor or click glow. Coarse input otherwise retains low-resolution glaze
animation and tap ignition but no hover cursor. WebGL unavailability and context
loss retain the static visual and1180°C readout without a continuing animation
loop. Canvas backing is capped at260000 desktop/160000 small-screen pixels and
24fps. `preserveDrawingBuffer` stays enabled so compositor-only repaints retain
the frame. Assign each backing dimension only when its target pixel size really
changes, then synchronously redraw the current state before yielding; initial
`data-ready` follows the first synchronous draw. Promote `.kiln-glaze` with
`translateZ(0)` and hidden backfaces. Hidden/offscreen work pauses. Context loss
stops animation and exposes the CSS fallback. Unmount releases observers,
listeners, timers, frames and GPU resources.

## 4. Validation and error matrix

| Input/state | Required outcome |
| --- | --- |
| Ordinary user predates administrators | Ignore the ordinary user |
| Empty DB, missing table, query error | Zero; later requests can recover |
| Historical soft-deleted admin predates current admin | Use historical date |
| Positive date already cached | Stable value without another user-table query |
| Missing/invalid status date | Unavailable label; no fabricated age |
| Date arrives after initial unavailable state | Local clock recovers |
| Timestamp is in the future | No negative/fabricated elapsed time |
| Month end or leap-day anniversary | Complete calendar months and exact remainder |
| Reduced motion | Preserve static visual and navigation |
| Coarse touch/pen without reduced motion | Animated glaze and tap ignition/glow; no hover cursor |
| Touch scroll/drag/cancel/secondary contact/long press/action | No ignition; native scrolling and controls remain available |
| Unchanged canvas pixel size | No dimension assignment or drawing-buffer clear |
| Changed canvas pixel size | Synchronous current-state redraw before the next paint |
| Missing WebGL or context loss | Static background and1180°C; no continuing frame loop |

## 5. Good / base / bad cases

Good: status supplies the retained administrator date and the browser advances
the elapsed display locally. Base: an uninitialized installation shows the
unavailable label. Bad: treating `common.StartTime` as the site's launch date or
polling the API every second to advance the counter.

## 6. Tests required

`TestGetStatusSiteStartedAtDatabaseMatrix` must execute against actual SQLite,
MySQL and PostgreSQL with configured CI DSNs. Cover retry recovery, role/date
filtering, retained history, warm cache and absence of private account data.
GORM batch fixtures use typed rows for returned IDs; persist an explicit legacy
zero after insert because autoCreateTime fills zero-valued timestamps.

Frontend home/status-query regressions cover default/custom modes, signed-in
and signed-out CTA destinations, invalid and delayed dates, month-end/leap dates,
locale formatting and live motion preferences. Canvas regressions use the real
renderer with browser API boundaries mocked, including unavailable/context-lost
paths. Real Playwright covers header scroll behavior, root-admin public version
absence, ticker, pointer/click temperature change and cooling, navigation,
overflow and exported full-page desktop/mobile light/dark/reduced-motion/touch
screenshots including the footer. R59 adds non-selection/hit-test/keyboard
contracts, the unified footer at1440/375px, touch/pen gesture boundaries, actual
mobile Chromium/WebKit tap ignition and retained nonblank WebGL samples during
scroll. Unit resizes must verify both no redundant dimension assignment and
synchronous redraw when dimensions change. Review generated seven-locale
artifacts and screenshots before delivery; source review is not execution proof.

## 7. Wrong vs correct

Wrong: an anonymous homepage test proves the admin-only version action was
removed, or a green build proves screenshot quality.

Correct: authenticate as an administrator before checking public version absence;
inspect actual hosted screenshots and final-head job results independently.
