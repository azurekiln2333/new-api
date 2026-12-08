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
- `SiteAge` displays a local days/hours/minutes/seconds timer.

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

Only the default homepage mounts KilnHome. Preserve custom iframe sandbox and
theme/language messages, isolated HTML and Markdown rendering, footer, navigation,
auth controls and docs/pricing/signup access. Only the public version badge is
removed; console version controls remain with their existing owner.

Decorative code loads after first paint. Reduced motion disables animated
canvas and cursor; coarse/touch input has no custom cursor or click effect.
Canvas backing is bounded, drawing is capped, and hidden/offscreen work pauses.
Unmount releases observers, listeners, timers and animation frames.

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
| Reduced motion or coarse pointer | Preserve static visual and navigation |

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
and signed-out CTA destinations, invalid and delayed dates, locale formatting
and live motion preferences. Real Playwright covers header scroll behavior,
root-admin public version absence, ticker, navigation, overflow and exported
desktop/mobile light/dark/touch screenshots. Review generated seven-locale
artifacts and screenshots before delivery; source review is not execution proof.

## 7. Wrong vs correct

Wrong: an anonymous homepage test proves the admin-only version action was
removed, or a green build proves screenshot quality.

Correct: authenticate as an administrator before checking public version absence;
inspect actual hosted screenshots and final-head job results independently.
