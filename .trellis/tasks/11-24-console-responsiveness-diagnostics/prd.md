# Console responsiveness and diagnostics
## Goal and authorization
Make channel reads and management writes responsive, unify batch-code operations, and expose useful diagnostic/usage information in existing console surfaces.
The user explicitly authorized task planning, immediate implementation by FOUR existing Pi workers, review, commit, push, tag and CI/CD on 2026-11-24. No additional planning approval is required. On 2026-11-26 the user clarified that production updates use Watchtower: publish the verified fork image/`latest` through the existing release workflow. No server login or manual restart is needed for this delivery. Publication alone does not prove the running container has updated.
**NO LOCAL TESTS, BUILDS, VET, LINT, TYPECHECKS, GOFMT CHECKS, DATABASE PROBES, BENCHMARKS OR EXECUTABLE VALIDATION. All validation runs only in GitHub Actions.**
## Requirements
| ID | Observable requirement | Owner |
|---|---|---|
| R1 | Refresh/open channel management and fingerprint channel dropdown without full-table/per-row query amplification; correct SQL pagination/filter totals, authoritative allocation state and cancellation | pi-keys |
| R2 | Management create/save must not appear frozen. Persisted success closes dialog and updates visible state promptly; background propagation/refetch does not block it. Pending/error/unknown outcomes are visible; retry cannot silently duplicate code batches. Preserve durable audit and immediate local routing correctness | pi-billing + pi-keys |
| R3 | Invitation and registration/redemption code management share selection/export/action patterns: entire newly created batch downloadable/copyable, historical batch recoverable, current-page and cross-page filtered selection/export supported. Invitation rows use redemption's compact density and shared row-action menu; long names and wrapping inline actions must not inflate row height. Preserve distinct business semantics and confirmation/disabled states | pi-billing |
| R4 | User clarification 2026-11-27: keep the channel-type icon immediately before the channel name; remove only the type text. Preserve every other current card position, metric, action and ID display. Table/list layout must expose the same existing channel-address jump icon and destination as cards. Numerator is channel.used_quota even when local quota is disabled; known ledger-off/disabled/unconfigured total is 0; only ledger-enabled and budget-enabled configured total is limit_quota. Unknown loading/failure must not masquerade as 0. Preserve privacy, aggregate rows, details and table type display | pi-ui |
| R5 | Fingerprint shows three prompt/output cards below controls, actual prompts and actual replies, live queued/running/complete/error states; preserve score/cancel/limits, admin-only access, do not launch extra paid probes | pi-ui |
| R6 | Common log columns: time, user, model, stream, Token usage, duration, cost, channel, processing node; remaining fields afterward | pi-ui |
| R7 | Public homepage signed-in avatar navigates directly to console; console avatar opens menu. Hide overview onboarding guide for admins, including entry/reminder; preserve initial installer | pi-logs |
| R8 | Each overview API is a distinct card; clicking its entire area opens a centered shared dialog with safe instance details. Show Online/Offline separately from monitoring-disabled/unknown states. CPU/memory/storage reuse the instance-list ring and percentage display with consistent unknown text. Settings bind an API through an authorized instance-list dropdown, not manual node-name entry; preserve missing/offline current bindings and explicit unbind. Order remains configurable and one instance supports multiple API domains | pi-logs |
| R9 | LLM model ranking click opens model-square-style side drawer instead of price navigation, with model usage and per-model user usage ranking. ADMIN and ROOT see full names; ordinary users see their own full name and rune-safe partial names for others, without others' identifiers. Anonymous names remain ***. Masking is SERVER-SIDE; the separate admin user chart isolates caches and live access by identity/role | pi-logs |
| R10 | Group levels increase numerically (0 < 1 < 2 < 3 < 4); preview matches runtime permissions. Preserve global/manual grants, apply explicit hidden rules after level inheritance, and keep the manual editor synchronized with loaded settings without deleting existing rules | group_visibility_repair |
| R11 | Common logs preserve an already parsed model when a request is rejected before channel selection; absent channel/model use an honest placeholder, never a fabricated channel `#0`. Preserve unread-body rejection and existing history | cloud_gate_source_review + group_visibility_repair |
| R12 | Trace and remove avoidable blocking across settings, invitation/redemption creation, channel status and priority changes, including shared audit/cache work and frontend post-save refetch waits. Persisted success must release the UI without awaiting cross-node propagation or unrelated refreshes; required durable writes and immediate local correctness remain synchronous | root + source-review workers |
| R12a | Production fact (2026-11-25): PostgreSQL and Redis run on us01; the console main domain is Cloudflare-proxied to an HK node, so every sequential DB/Redis round trip of a console request crosses regions (~320–1400ms per statement in prod logs). Count sequential round trips per console request (shared middleware, channel update, channel list, settings, code batches, status/priority) and reduce them; report counts from source, not invented latency numbers | all four Pi (investigation in each child `research/`) |
| R13 | User edit drawer: the remaining-quota field is directly editable and the existing "Adjust Quota" button becomes "Confirm", applying the change without opening the separate quota dialog. Preserve the existing server API, audit, permission checks and safe behavior against concurrent consumption | pi-ui |
| R14 | User list shows a separate column with the total wallet quota each user spent redeeming subscriptions with balance (`PurchaseSubscriptionWithBalance`, plans with `allow_balance_pay`), NOT merged into `used_quota` and NOT subscription-period usage (`amount_used`). User clarified 2026-11-25: "显示订阅兑换消耗的额度（如果订阅允许额度兑换）". Source: balance-method `subscription_orders` and their recorded charged quota (`ProviderPayload` `charged_quota=N`, model/subscription.go:771-860), aggregated read-only for the listed page; subtract any refund/cancel path that returns that quota. No billing write-path or schema change unless the source proves a read-only aggregate cannot be exact; read `.agents/rules/billing.md` in full | pi-keys |
| R15 | Reused edit drawers never show or submit a previous record. Opening user B after user A immediately replaces A's values (known row fields + loading state), blocks save until B's fresh fetch for B's id completes, discards late responses for any other id, and resets form plus loaded-permission baseline on open/close. Reset is client-only and never writes, so A's stored data is untouched. Root cause: `web/src/features/users/components/users-mutate-drawer.tsx:148-165` resets only after `getUser` resolves, while submit uses `currentRow.id`. Audit sibling drawers (channels, tokens, redemption/invitation codes, etc.) for the same pattern | pi-ui |
| R16 | A settings section save sends ONE request for all changed ordinary keys, not one awaited PUT per key. Backend validates every key with the same per-key rules, writes ordinary keys in one transaction with one sync bump and one audit event (no secret values in audit), and keeps passkey-domain, pricing and request-policy keys on their existing specialized paths. Evidence: `11-24-dashboard-node-ranking-details/research/other-mutation-round-trips.md` (K keys = K HTTP requests, 9K DB operations) | pi-logs |
| R17 | Storage retention in System Settings (prod 2026-11-25: PG 5.3G = log_request_details 2.6G/33k rows ~80KB each + logs 2.6G/1.6M rows; no automatic retention exists, request content is reclaimed only after its usage log is deleted). Add root-only settings: (a) usage-log retention days (0 = keep forever, default 0 so existing data is untouched until the admin chooses), (b) request-content retention days independent of the log (content cleared earlier, log row kept), (c) request-content capture on/off and max bytes editable in the UI, env vars remain the startup default/override. Master-only scheduled cleanup in bounded batches through the existing system-task / log cleanup and request-content reclaim paths, safe for SQLite/MySQL/PostgreSQL and the separate log DB incl. ClickHouse, never deletes content referenced by active async tasks. Evaluate compressing stored request content (no schema change preferred; if a type change is needed it requires fresh+upgrade migration on all three DBs) and report the expected ratio. Show current table sizes where cheaply available; document that PostgreSQL returns disk space to the OS only after VACUUM FULL / pg_repack (ops step, not automatic) | pi-logs |
| R18 | Hover tooltips/popovers must have readable contrast in light and dark themes. Reported: dashboard system-storage tooltip (Used 15.2 GB / Available 3.3 GB / Total 19.5 GB labels same color as background) and the retry-chain tooltip in logs ("CNBNew #38 / 链路: 118 → 82 → 38" invisible). Fix the root cause in the shared tooltip/chart-tooltip styling or the offending custom classes (theme tokens such as popover/popover-foreground), then audit and fix every similar tooltip/hover card across web/src | pi-keys |
| R19 | The system-update panel (current vs latest version, release time) can follow the fork's GitHub releases (azurekiln2333/new-api, tags like custom-YYYYMMDD-<sha>). Implement as a configurable update-source repository (setting and/or env) whose DEFAULT remains the existing upstream repository; do not delete or rewrite existing QuantumNous/new-api references (AGENTS.md protected project information). Version comparison must handle the fork's tag scheme (date + sha) and prereleases without false 'update available' | pi-review |
| R20 | Security check: with invitation-code registration required, a user must NOT be able to register through an invitation/affiliate link (aff code) or any other path (OAuth/OIDC/passkey/Telegram/WeChat/email signup, API) without a valid invitation code. Verify every registration path server-side; fix any bypass. Then make the two concepts explicit with separate settings: (a) invitation-code required for registration, (b) invitation/affiliate links allowed (referral attribution and rewards) - a link never substitutes for a required code unless an explicit setting says so. Preserve existing stored option keys and defaults on upgrade (no behavior change for current deployments except closing a proven bypass). Follow AGENTS.md authentication rules: OWASP Authentication cheat sheet + ASVS, regression tests for bypass attempts | pi-fwd-auth |
## Constraints and acceptance
- Reuse existing business components, request APIs, quota formatters and node collectors. Seven frontend locales; do not change billing math or fabricate upstream totals/metrics.
- Original admin-only channels/fingerprint boundaries remain. Resource public projection excludes hostname/private addresses/process secrets/sync errors. Rankings never leak real others' names/identifiers in raw payload/cache.
- Durable writes and audit cannot be replaced by a fire-and-forget goroutine or fake success. Credential revocation/permission state must be immediately correct on saving node.
- Data behavior changes require GitHub-hosted SQLite/MySQL/PostgreSQL matrix; migration changes require fresh + released upgrade twice. Log-store changes additionally exercise ClickHouse.
- Extend meaningful existing tests; all execution cloud-only. No reported latency numbers without measured evidence.
- Unrelated workspace edits remain untouched; workers never stage/commit/push. Root reviews, checks cloud, commits and publishes exact tested SHA using existing fork workflow.
## Exclusions
No production deploy, provider billing/pricing changes, global security weakening or broad cache bypass. API domain binding is display association, not a traffic-routing change.

## R21 — Login recovery follow-up (2026-11-25)
The user explicitly reuses the existing login incident task and authorizes an immediate fix, separate commits, hosted CI and release. The reported active-session-limit error must not lock a successfully authenticated administrator out under the default configuration. Default concurrent-session count becomes unlimited (`USER_SESSION_ACTIVE_LIMIT=0`); explicitly positive limits remain supported. Existing sessions are not evicted to admit a new login. Retain issuance throttling, expiry, revocation, authentication/MFA, origin and replay checks.

Investigate the separately reported loss of login after deployment/restart. Fix evidence-supported restoration defects and distinguish source conditions from observed production configuration; never claim persistent login merely because the concurrent-session cap is removed. No production credential probing or secret disclosure. The existing hosted-only validation restriction remains in force.

## R22 — Channel testing and multi-key management follow-up (2026-11-26)
Keep only the model-list scroll container in the test dialog; controls and footer remain reachable. Remove the selected-Key explanatory sentence. Default to streaming on open, while unsupported endpoints still forbid streaming. Selecting a specific Key filters the visible and batch-testable models by that Key's authoritative scope; an empty explicit allowlist allows no models. Switching Keys must not leave hidden selected models queued for testing or silently test with a different Key.

Trace and correct per-Key upstream-model fetching/saving so distinct Key model lists are retained and the channel-wide model list correctly includes their union. Preserve the existing explicit preview/apply boundary and authorization; no extra paid/live probes. Fix the unresponsive multi-key quota and Bind User controls at their actual event/layout/state cause without removing server permission, ledger, identity/revision or conflict guards. Extend suitable existing regressions and run them through hosted CI only.

## R17 follow-up — Request-content storage growth (2026-11-26)
The user reports PostgreSQL volume 6.7 GB, normal WAL 81 MB, request-detail table 3.8 GB (about 3.77 GB TOAST) and usage logs 2.7 GB. These are user-supplied observations, not production queries by this task. The user now explicitly requests a finite default of 3 or 7 days and compression while recording request content. Adopt 3 days for the request-content default; preserve explicitly stored administrator retention choices, including 0, and leave the separate usage-log policy unchanged. This supersedes only the original default-zero requirement for an absent request-content setting. Explain the two controls clearly. New payloads should use beneficial bounded compression with transparent legacy reads; do not fabricate compression ratios or migrate/delete historical payloads merely to rewrite their encoding. Cleanup-throughput findings are informational only: no sweeper/model cleanup expansion is authorized in this follow-up. All compatibility and database verification remains hosted-only, including the separate ClickHouse store. No production settings changes, deletions or compaction are authorized.

## R23 — Sidebar personalization visibility and Wallet check-in

Administrators control whether ordinary users see the entire sidebar personalization card in Personal Settings. This is a card visibility setting, not permission/menu policy: default visible, missing legacy value visible, ADMIN/ROOT retain their current behavior, and existing explicit per-user permission denial still applies. Hiding must preserve every saved user menu preference and remove the empty layout column. Saving this separate flag must preserve unrelated unsaved menu drafts.

Move the existing check-in card from Personal Settings to Wallet, using the same enabled/Turnstile gates. Confirmed success refreshes authoritative user balance through the existing API; no local quota arithmetic or reward/auth/backend change.

## R24 — All statistics independent of logs

Child `.trellis/tasks/11-26-durable-usage-statistics` owns the full inventory, durable numeric persistence, idempotent historical backfill, coverage and all business-reader migration. Include channel/model totals, rankings, dashboards and log-page numeric summary cards. Preserve actual retained-log pagination/export/storage and request-content authorization semantics. Existing independent accounting/performance stores keep their authority.

Usage-log cleanup remains paused until implementation and required hosted checks pass. The separate production session may later retain logs for24hours; this session performs no production cleanup. Numeric facts must not become another request-body archive. The child plan must resolve legacy quota_data overlap, optional-log/export gates, exact token/count semantics, multi-node/restart recovery and separate ClickHouse identity/TTL before implementation.

## R25 — Official provider status

Show one fixed-height card per official provider: OpenAI, Anthropic, Gemini API, xAI, DeepSeek, Moonshot, MiniMax and Mistral. Components can expand/collapse inside the fixed card and scroll internally. Present overall/component status, current and recent incidents, last successful fetch, last check and source update time with honest unknown/error states. Mark successful data older than 30 minutes stale; distinguish a failed fetch from an upstream outage. Investigate DeepSeek's never-successful source retrieval. Verify each provider's official machine source; Vertex AI is not a substitute for Gemini API. Availability percentages require sufficient official historical evidence and a defined calculation, never copied sample numbers.

## R26 — Effective subscription users

Add an administrator subscription tab listing currently effective users and their plan/start/expiry. Use the server's effective-subscription semantics, current permissions and bounded pagination; do not infer activity from payment status alone or change subscription billing.

## R27 — Playground usability and capabilities

Fix the unresponsive New Project action and place it above New Conversation. Support usable web search, file and image input through existing capabilities where possible. Explain the actual triggers for drawing/task logs. Temporary uploads, generated caches and transient data need finite lifetimes, automatic expiry and capacity bounds appropriate to the user's 20 GB server. Preserve saved conversations/projects and disclose unsupported capabilities rather than showing inert controls. Inspect current authorization, provider and billing contracts before changing request construction.

## R28 — API-key import and model choices

Expose the existing configuration-import action through a direct, visible icon button on API-key rows; reuse the existing credential resolution and dialog flow. Audit every model-selection dropdown, including CCS main model, and display models alphabetically with the existing deterministic natural comparator. Preserve group/category order, special Auto choices, selected values and persisted/manual catalog order; never globally sort generic combobox options.

## R29 — Classified request-error monitoring

Provide a separate administrator log-monitoring page that groups equivalent request errors into useful categories for troubleshooting. Show occurrence counts, first/latest times, affected models/channels and expandable safe evidence. Preserve access boundaries and drill-down to retained authorized log details. Define bounded retention/capacity and grouping that avoids merging different causes; do not duplicate raw request/response bodies or expose credentials. Coordinate durable numeric summaries with R24, rather than introducing another unbounded log archive.

## R30 — Common-log match-mode clarity

The selected Contains/Exact button must be visually unambiguous in light and dark themes and agree with its accessible pressed state, URL and API parameter. Preserve Contains -> fuzzy and Exact -> exact. Cover both transitions and reload; the reported appearance is not authorization to reverse matching semantics.

## R31 — Mobile common-log hierarchy

Keep the PC layout unchanged. On mobile, Usage, RPM, TPM and cache hit rate occupy one compact row with readable values and units. Cache hit rate uses a small icon plus percentage and an accessible tap/focus explanation, never a fabricated abbreviation such as "缓:". Preserve formatter precision, hidden-sensitive values and unavailable states.

Mobile log entries prioritize the model name, streaming status and actual available TPS. Use a prominent wrapping model title and clearly separated primary metrics; put token usage, cost and time in secondary labeled content with details expandable. Do not compress unrelated fields into an abbreviated single sentence. Preserve existing throughput semantics, model inspection/copy, privacy, permissions, visibility preferences and error details. No desktop table or accounting changes.

## R32 — Workspace completion and migration, last

Complete all feature/fix work and hosted verification before migration. Then audit all local/remote branches and source/Trellis progress, exclude secrets/build/native/intermediate artifacts, commit genuine project progress to GitHub, integrate reviewed work into main and obtain a clean source checkout. Audit cloud CI/CD and client/full-installer workflows; all future builds/tests remain GitHub-only.

The source is `D:\My2KProjects\new-api`; the verified target is `E:\MyNewProjects\WebProjects\new-api` (Herdr workspace w6E, Codex p1 and four Pi p2–p5). Pull completed GitHub main to the target, configure GitHub as its only remote if setup is needed, compare both source trees and complete Trellis state, and hand off through Herdr. Persist the no-local-build/test/generated-artifact rule. Inventory and safely remove only verified build artifacts, and report the original-directory cleanup process. Target Pi may assist against explicitly named old-source paths now; target files/Git and migration stay untouched until the prerequisite work is complete.

## R33 — Common-log search and scope consistency

Support administrator channel-name search using authorized channel data, retaining stable channel identity and disambiguation. Investigate the reported continued latency across the Hong Kong console / US database topology from current request routing and SQL round trips, including list/count/stat and duplicate requests. Do not claim a measured latency or deployed correction without evidence.

Provide All / Only me / Everyone except me scope filters to authorized administrators. Their columns, visible field set, order and visibility preferences must remain identical: scope changes rows, not administrator capability. The same scope must apply to list/count/numeric summaries/export, and ordinary users must remain server-limited to their own logs. Separate viewer authorization from the row filter. Coordinate schema/reader changes with R24 and mobile surfaces with R31.

## R34 — Safe client-facing upstream errors

Do not pass upstream promotional text, payment links, contact groups or API-key fragments through to API clients. Return a safe useful error category/message plus request correlation, preserve protocol/status/retry behavior and keep administrator troubleshooting evidence appropriately redacted. Cover the supplied 403 exhausted shared-free-quota example without hardcoding one advertiser or treating every upstream failure as the same cause. Inventory HTTP and streaming/protocol error sinks before implementation; preserve accounting and retry logic.

## R35 — Model-square card layout

Use the user's supplied pricing-card HTML/layout as visual guidance: provider icon and model title, input/output/cache prices immediately below, visible Details and Copy controls, bounded description, provider/billing-mode and supported-protocol/context metadata, then clearly labeled latency/throughput/status with success-rate detail. Reuse existing project components and authoritative model/pricing/performance data; no copied sample prices, 3s/7t values or availability percentages. Preserve price units, full-name inspection and responsive readability.

## R19 follow-up — Fork update-source binding

User reports current `custom-20261126-37a4174` alongside latest `v1.0.0-rc.51` dated 2026-11-13 17:30:24 and asks why the update panel is not following their GitHub. Inspect effective source selection and fork build configuration; make the user's fork release flow follow `azurekiln2333/new-api` while preserving protected upstream identity/attribution. Distinguish current installed version from update-source selection and do not claim production settings changed. Verify the current/latest comparison against actual fork releases in hosted tests and remote release evidence.

## R5 follow-up — Three-sample detector layout and channel controls

The user supplied the rendered body of `https://lm.ikale.io/` and explicitly requests broadly matching placement with this site's theme/components. Show three sample cards before a run, each with sample/status header, prompt with Copy and expand/collapse, response area and actual parsed-number count. Prompts independently use Chinese, English, Japanese, Korean or French. Place change-prompts and detection actions below the cards. Display the actual prompt sent and actual response received, without extra paid requests. Remove the visible Estimated token budget input/presentation; retain internal bounded request/output/cancel protections. Reference details are captured in `research/fingerprint-reference-layout.md`.

Fix the slow/incomplete channel selector and confusing standalone Previous/Next paging controls. Include a selectable Key for multi-Key channels; model scope and effective endpoint/request follow the selected channel and stable Key identity/revision. Supported conversion remains available and stale selections never silently choose another Key. Compare against the user's installed `custom-20261126-37a4174`; do not explain an already-released defect as merely unpublished work.

### R5 correction — Configuration-derived routing (2026-11-27)

Fingerprint controls are channel, model and optional Key. Remove the endpoint
selector and visible estimated-budget setting. Derive endpoint, protocol,
upstream address and mapping from effective channel/Key configuration on the
server. Automatic selection only uses currently eligible Keys for the model;
an explicitly selected stable Key is never silently replaced. Preserve current
scope, availability, identity/revision and budget controls. Retain truthful
per-sample progress and explicit failed-sample retry; do not claim a pending
branch is already deployed to the user.

## R37 — Multi-key management, discovery and identifiable previews (2026-11-26)

The user again reported unchanged masking and the two icons to the right of Bind
User after the `custom-20261126-60928d8` release. Those icons are Set Quota and
Reset used amount. Make their availability understandable and let quota
inspection explain inactive accounting; retain server accounting/revision guards.
Static credential append must not depend on enabling the quota ledger.

Add credentials directly from multi-key management without returning to channel edit. Ordinary distinct-key addition must not depend on enabling the quota ledger; preserve sensitive permissions, supported credential types, revision conflicts and duplicate-allocation rules.

Expose model mapping alongside upstream discovery in multi-key management using the existing editor and the authoritative mapping scope. Channel edit must also fetch models across all of that channel's Keys and deduplicate their union. After explicit confirmation, models added to a Key must also join the channel's total catalog, preserving existing models and other Keys. Fetch alone must not silently save; partial failures remain visible and cannot erase previously configured models.

In multi-key management and channel testing, show a server-masked prefix plus suffix with useful identifying characters, for example `sk-abcd...wxyz`. Never return a complete short credential or structured credential secrets, and never fetch raw credentials solely to format the preview. Selection identity remains stable Key ID/revision, not the preview.

## R37 clarification — Independent Key mapping and selected discovery (2026-11-27)

Each stable Key allocation needs its own editable model mapping, reusing the channel editor interaction. An exact per-Key source rule overrides the same channel source rule; absent overrides inherit channel mappings, and clearing Key overrides restores that inheritance. Public authorization and billing identity remain unchanged, while the resolved upstream target keeps its exact spelling. Selection, admission, ordinary relay, diagnostics and cross-node publication must agree on the effective mapping. Two allocations with the same credential retain independent stable IDs and policies.

Upstream discovery in multi-Key management presents a separate model-selection box for each Key. Fetching does not save. Explicit confirmation adds only selected models to the corresponding Key and additively unions them into the channel catalog. Preserve unselected existing models, other Keys, partial failures and stale-revision conflicts. Channel edit also fetches all Keys and offers their deduplicated catalog.

The user reports that adding an already present credential still fails with an inactive local-budget/allocation error. Ordinary credential/allocation creation must be usable without activating optional local-budget accounting. Trace and remove inappropriate activation coupling while preserving identity/revision, authorization, active-request and actual budget controls; do not activate accounting as a workaround.

## R38 — Explicit connectivity testing beyond a Key's configured model scope (2026-11-26)

This supersedes R22's unconditional restriction of the manual test model list. Add a switch between all channel models and the selected Key's configured models. In all-model mode, an administrator explicitly selecting a stable Key may test a model outside that Key's configured scope. The explicit diagnostic request must still enforce authentication, credential identity/revision, channel/Key availability, capacity, quota and supported endpoint controls; never silently switch to another Key. Automatic Key selection and ordinary API relay continue to enforce the configured model scope.

After an observed successful test of an out-of-scope model, offer an explicit one-click action to add that model to the selected Key's scope and channel catalog. Test success alone never writes configuration. Save must check current identity/revision and report conflicts, with no lost existing models. Fingerprint preview contracts remain separately owned unless a later explicit integration is required.

## R39 — Effective model mapping and optional case-insensitive model IDs (2026-11-26)

The user reports that saving `deepseek-r1` mapped to upstream `DeepSeek-R1` does not take effect on both another node and the main node. Trace form submission, persisted mapping, local publication, cross-node synchronization and the actual upstream model value; do not presume replication is the cause. Preserve case-only mappings exactly and verify them through an observable request regression.

Add configurable case-insensitive model-ID matching. The user confirmed both a site-wide setting and a per-channel setting, with the site-wide setting disabled by default. Channels inherit that setting by default and can explicitly enable or disable it. Preserve the configured canonical/upstream spelling, give exact matches priority, and explicitly handle case-fold collisions rather than selecting an arbitrary model. Authentication/model scopes, routing and billing must agree on the resolved identity; this option must not widen permissions or substitute pricing silently. Establish the configuration boundary from source before implementation.

## R40 — User edits and disable actions through another node (2026-11-26)

The user reports that editing or disabling a user through another node remains
pending with a spinner. Trace browser mutation completion, console forwarding,
authoritative user writes, session revocation, token/user cache invalidation,
audit and synchronization separately. Remove demonstrated avoidable blocking and
bound failed operations while preserving immediate authorization correctness.
Do not report success before required durable/security changes or defer revocation
without a proven authoritative fence. Keep edits/disable semantics, permissions,
audit, concurrent-use safety and honest failure/retry behavior. Source-only
diagnosis is not proof of the live deployment's latency or cross-node recovery.

## R36 — Multiple upstream addresses and per-Key upstream protocols

The user confirmed one OpenAI or Anthropic channel can contain multiple upstream Base URLs with random request selection. The URL pool is independent of the existing multi-Key pool. Add an optional homepage URL; when empty, the first configured Base URL is the homepage destination.

Each Key can restrict its upstream protocol to Messages, Chat Completions or Responses. This is an upstream dispatch restriction: a Messages-only Key can serve client Chat/Responses through supported conversions. Unsupported combinations fail clearly. Keep Key identity/revision, model scope, capacity, retry, accounting and authentication authoritative; pin the chosen URL/Key/protocol to each actual attempt. Channel tests and fingerprint controls must consume the same effective capabilities.
