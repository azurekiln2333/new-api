import { expect, test, type Locator, type Page } from '@playwright/test'

import { accountFilters, reasonLines } from './helpers/accounts'
import { loginAsRoot } from './helpers/auth'
import {
  capture,
  DESKTOP,
  expectEvenRows,
  PHONE,
  RETRIED_LOAD,
} from './helpers/page-states'

const NOW = Math.floor(Date.now() / 1000)
const MINUTE = 60
const HOUR = 3600
const DAY = 86_400

function iso(seconds: number): string {
  return new Date(seconds * 1000).toISOString()
}

const REVOKED =
  'Refresh token was revoked by the provider. Sign in to this account again to restore its access and its usage windows.'

function claudeUsage(
  fiveHour: number,
  sevenDay: number,
  age: number,
  change: object = {}
) {
  return {
    five_hour: { utilization: fiveHour, resets_at: iso(NOW + 2 * HOUR) },
    seven_day: { utilization: sevenDay, resets_at: iso(NOW + 3 * DAY) },
    fetched_at: NOW - age,
    ...change,
  }
}

function codexUsage(primary: number, secondary: number, age: number) {
  return {
    rate_limit: {
      primary_window: {
        used_percent: primary,
        limit_window_seconds: 5 * HOUR,
        reset_at: NOW + 40 * MINUTE,
      },
      secondary_window: {
        used_percent: secondary,
        limit_window_seconds: 7 * DAY,
        reset_at: NOW + 5 * DAY,
      },
    },
    fetched_at: NOW - age,
  }
}

function percentBucket(id: string, label: string, used: number, reset: number) {
  return {
    id,
    kind: 'rolling_percent',
    label,
    unit: 'percent',
    state: 'known',
    utilization: used,
    reset_at: NOW + reset,
  }
}

function account(id: number, name: string, change: object = {}) {
  return {
    id,
    name,
    notes: '',
    platform: 'anthropic',
    type: 'oauth',
    credentials_masked: { access_token: 'set', refresh_token: 'set' },
    email: name.includes('@') ? name : '',
    plan_type: '',
    extra: {},
    extra_json: '{}',
    proxy_id: null,
    proxy_pending: false,
    concurrency: 3,
    priority: 1,
    weight: 1,
    rate_multiplier: 1,
    status: 'active',
    error_message: '',
    schedulable: true,
    expires_at: 0,
    auto_pause_on_expired: false,
    usage_snapshot: null,
    usage_fetched_at: 0,
    created_time: NOW - 30 * DAY,
    updated_time: NOW - DAY,
    ...change,
  }
}

/** How the server groups a status for the statistics. */
type StatGroup = 'normal' | 'abnormal' | 'disabled'

interface Row {
  group: StatGroup
  hidden: boolean
  wire: object
}

function local(
  item: ReturnType<typeof account>,
  group: StatGroup,
  meta: {
    pinned?: boolean
    hidden?: boolean
    group_name?: string
    tags?: string[]
  } = {}
): Row {
  return {
    group,
    hidden: meta.hidden === true,
    wire: {
      kind: 'local',
      row_id: `local:${item.id}`,
      source_key: 'local',
      source_label: 'Local',
      name: item.name,
      platform: item.platform,
      type: item.type,
      status: item.status,
      pinned: false,
      hidden: false,
      group_name: '',
      tags: [],
      ...meta,
      account: item,
    },
  }
}

const SOURCES = [
  {
    id: 1,
    name: 'Primary CPA',
    base_url: 'https://cpa-primary.example.com',
    key_configured: true,
    enabled: true,
    auth_failed_at: 0,
    revision: 'rev-1',
    created_time: NOW - 60 * DAY,
    updated_time: NOW - DAY,
  },
  {
    id: 2,
    name: 'cpa.example.com',
    base_url: 'https://cpa.example.com',
    key_configured: true,
    enabled: true,
    auth_failed_at: 0,
    revision: 'rev-2',
    created_time: NOW - 20 * DAY,
    updated_time: NOW - DAY,
  },
]

const PROVIDER_PLATFORMS: Record<string, string> = {
  claude: 'anthropic',
  codex: 'openai',
}

function cpa(
  source: number,
  authIndex: string,
  email: string,
  provider: string,
  group: StatGroup,
  change: object = {},
  meta: { group_name?: string; tags?: string[] } = {}
): Row {
  const sourceName = SOURCES[source - 1].name
  const credential = {
    source_id: source,
    source_name: sourceName,
    auth_index: authIndex,
    name: `${provider}-${authIndex}.json`,
    provider,
    status: 'active',
    disabled: false,
    unavailable: false,
    email,
    account_type: 'oauth',
    plan_type: '',
    account_id: `acct-${authIndex}`,
    last_refresh: iso(NOW - 6 * HOUR),
    quota: { signals: {} },
    success: 1280,
    failed: 14,
    ...change,
  }
  return {
    group,
    hidden: false,
    wire: {
      kind: 'cpa',
      row_id: `cpa:${source}:${authIndex}`,
      source_key: `cpa:${source}`,
      source_id: source,
      source_name: sourceName,
      source_label: `CPA · ${sourceName}`,
      name: email,
      platform: PROVIDER_PLATFORMS[provider] ?? provider,
      type: 'oauth',
      status: credential.disabled ? 'disabled' : credential.status,
      pinned: false,
      hidden: false,
      group_name: '',
      tags: [],
      ...meta,
      credential,
    },
  }
}

function snapshot(usage: { fetched_at: number; [field: string]: unknown }) {
  return { usage_snapshot: { usage, fetched_at: usage.fetched_at } }
}

/** A page of credentials as an administrator with two CPA servers sees it:
 * most are fine, some wait, fail or are switched off. */
const ROWS: Row[] = [
  local(
    account(101, 'a.chen@example.com', {
      plan_type: 'max_20x',
      expires_at: NOW + 40 * DAY,
      usage_snapshot: claudeUsage(62, 31, 4 * MINUTE),
      usage_fetched_at: NOW - 4 * MINUTE,
    }),
    'normal',
    { pinned: true, group_name: 'Team A', tags: ['primary'] }
  ),
  cpa(
    1,
    'a1f04c2d',
    'dev1@example.com',
    'claude',
    'normal',
    {
      plan_type: 'max_5x',
      ...snapshot(
        claudeUsage(18, 54, 9 * MINUTE, {
          seven_day_opus: { utilization: 12, resets_at: iso(NOW + 3 * DAY) },
        })
      ),
    },
    { group_name: 'Team B', tags: ['shared', 'eu', 'night'] }
  ),
  cpa(1, 'b7c2e9f4', 'dev1@example.com', 'claude', 'normal', {
    plan_type: 'pro',
    ...snapshot(claudeUsage(5, 22, 9 * MINUTE)),
  }),
  local(
    account(102, 'ops@example.com', {
      platform: 'openai',
      plan_type: 'plus',
      usage_snapshot: codexUsage(88, 47, 12 * MINUTE),
      usage_fetched_at: NOW - 12 * MINUTE,
    }),
    'normal'
  ),
  local(
    account(103, 'research@example.com', {
      plan_type: 'pro',
      status: 'error',
      error_message: REVOKED,
      usage_snapshot: claudeUsage(100, 76, 2 * HOUR, {
        error_class: 'auth',
        message: 'Access token expired',
      }),
      usage_fetched_at: NOW - 2 * HOUR,
    }),
    'abnormal'
  ),
  local(
    account(104, 'night-shift@example.com', {
      platform: 'openai',
      plan_type: 'pro',
      rate_limit_reset_at: NOW + 45 * MINUTE,
      temp_unschedulable_reason: 'Upstream returned 429 Too Many Requests',
      usage_snapshot: codexUsage(100, 63, 30 * MINUTE),
      usage_fetched_at: NOW - 30 * MINUTE,
    }),
    'abnormal'
  ),
  cpa(2, 'c3d9a7e1', 'dev2@example.com', 'codex', 'normal', {
    plan_type: 'team',
    expires_at: iso(NOW + 9 * DAY),
    ...snapshot(codexUsage(35, 12, 20 * MINUTE)),
  }),
  cpa(2, 'd4e8b6f2', 'kimi-user@example.com', 'kimi', 'normal', {
    ...snapshot({
      quota_buckets: [
        percentBucket('kimi-5h', '5h', 60, 3 * HOUR),
        percentBucket('kimi-weekly', '7d', 25, 4 * DAY),
      ],
      fetched_at: NOW - 20 * MINUTE,
    }),
  }),
  cpa(2, 'e5f7c5a3', 'gemini@example.com', 'antigravity', 'abnormal', {
    status: 'quota_exhausted',
    status_message: 'Quota exhausted for gemini-2.5-pro until tomorrow',
    ...snapshot({
      quota_buckets: [
        percentBucket(
          'antigravity-gemini-2.5-pro',
          'Gemini 2.5 Pro',
          100,
          18 * HOUR
        ),
      ],
      fetched_at: NOW - 25 * MINUTE,
    }),
  }),
  local(account(105, 'new-member@example.com'), 'normal'),
  local(
    account(106, 'backup-key', { type: 'apikey', status: 'disabled' }),
    'disabled'
  ),
  cpa(1, 'f6a6d4b4', 'old-laptop@example.com', 'codex', 'disabled', {
    disabled: true,
    status: 'disabled',
    expires_at: iso(NOW - 3 * DAY),
  }),
  local(account(107, 'archived@example.com', { plan_type: 'pro' }), 'normal', {
    hidden: true,
  }),
]

const GROUPS: Record<string, StatGroup> = {
  active: 'normal',
  error: 'abnormal',
  disabled: 'disabled',
}

/** What the stubbed server holds. A test changes it and reloads the page. */
interface Server {
  /** Answers the list request with a server error. */
  broken: boolean
  rows: Row[]
  sources: typeof SOURCES
}

/** Only the server behind the page is replaced: these states need provider
 * answers, failures and CPA servers that a test run cannot produce. */
async function serveAccountsPage(page: Page): Promise<Server> {
  const server: Server = { broken: false, rows: ROWS, sources: SOURCES }
  const answer = (data: unknown) => ({
    json: { success: true, message: '', data },
  })
  await page.route(/\/api\/account\/credentials(?:\?.*)?$/, async (route) => {
    if (server.broken) {
      await route.fulfill({
        status: 500,
        json: { success: false, message: 'Account storage is unavailable' },
      })
      return
    }
    const params = new URL(route.request().url()).searchParams
    const status = GROUPS[params.get('status') ?? '']
    const visibility = params.get('visibility') ?? 'visible'
    const shown = server.rows.filter((row) => {
      if (visibility === 'visible' && row.hidden) return false
      if (visibility === 'hidden' && !row.hidden) return false
      return !status || row.group === status
    })
    // The statistics count every status of the other filters.
    const visible = server.rows.filter((row) => !row.hidden)
    const count = (group: StatGroup) =>
      visible.filter((row) => row.group === group).length
    const size = Number(params.get('page_size') ?? 20)
    const index = Number(params.get('p') ?? 1)
    await route.fulfill(
      answer({
        items: shown
          .slice((index - 1) * size, index * size)
          .map((row) => row.wire),
        total: shown.length,
        page: index,
        page_size: size,
        groups: ['Team A', 'Team B'],
        stats: {
          all: visible.length,
          normal: count('normal'),
          abnormal: count('abnormal'),
          disabled: count('disabled'),
          hidden: server.rows.length - visible.length,
        },
        errors: [],
      })
    )
  })
  await page.route(/\/api\/account\/groups(?:\?.*)?$/, (route) =>
    route.fulfill(
      answer({
        items: [
          { name: 'Team A', count: 1 },
          { name: 'Team B', count: 1 },
        ],
      })
    )
  )
  await page.route(/\/api\/account\/cnb\/orgs(?:\?.*)?$/, (route) =>
    route.fulfill(answer({ items: [] }))
  )
  await page.route(/\/api\/cpa\/sources(?:\?.*)?$/, (route) =>
    route.fulfill(answer(server.sources))
  )
  return server
}

function credentialRow(page: Page, name: string, wide: boolean): Locator {
  return page.getByRole(wide ? 'row' : 'group', { name, exact: true })
}

const FIRST = 'Details #101: a.chen@example.com'
const EXPIRED = 'Details #103: research@example.com'

/** Platform logos load lazily; a screenshot waits until none still shows the
 * letter placeholder, which has neither an svg nor an img inside. */
async function expectPlatformIcons(page: Page): Promise<void> {
  await expect(
    page.locator('[data-slot=account-platform-icon]:not(:has(svg, img))')
  ).toHaveCount(0)
}

for (const size of [DESKTOP, PHONE]) {
  const wide = size.width === DESKTOP.width

  test(`credentials at ${size.width}px: list and cards`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    await serveAccountsPage(page)
    await page.goto('/accounts')

    const first = credentialRow(page, FIRST, wide)
    await expect(first).toBeVisible()
    await expect(
      page.getByText('Waiting for the first refresh', { exact: true })
    ).toBeVisible()
    await expect(
      page.getByRole('button', { name: '+1 more windows', exact: true }).first()
    ).toBeVisible()
    await expectPlatformIcons(page)
    await capture(page, testInfo, 'accounts', true)

    if (wide) {
      // Cards hold what the rows hold, three to a line, of one height.
      await page.getByRole('button', { name: 'Card view', exact: true }).click()
      await expect(credentialRow(page, FIRST, false)).toBeVisible()
      await expectPlatformIcons(page)
      await capture(page, testInfo, 'accounts-cards')
      const heights = await page
        .locator('[data-account-card]')
        .evaluateAll((cards) =>
          cards
            .slice(0, 3)
            .map((card) => Math.round(card.getBoundingClientRect().height))
        )
      expect(Math.max(...heights) - Math.min(...heights)).toBeLessThanOrEqual(2)
      await page
        .getByRole('button', { name: 'Table view', exact: true })
        .click()
      await expect(page.getByRole('table')).toBeVisible()
      await expectEvenRows(page)
    }
  })

  test(`credentials at ${size.width}px: selection, abnormal, reasons and details`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    await serveAccountsPage(page)
    await page.goto('/accounts')

    const first = credentialRow(page, FIRST, wide)
    await expect(first).toBeVisible()

    // Selecting rows swaps the filters for the actions, in the same place.
    const filters = accountFilters(page)
    const before = await filters.boundingBox()
    await first.getByRole('checkbox').check()
    await credentialRow(page, 'Details #102: ops@example.com', wide)
      .getByRole('checkbox')
      .check()
    await expect(
      page.getByRole('toolbar', {
        name: 'Bulk actions for 2 selected records',
        exact: true,
      })
    ).toBeVisible()
    const selected = await filters.boundingBox()
    await expectPlatformIcons(page)
    await capture(page, testInfo, 'accounts-selected')
    await page
      .getByRole('button', { name: 'Clear selection', exact: true })
      .click()

    await page
      .getByRole('group', { name: 'Account statistics', exact: true })
      .getByRole('button', { name: /^Abnormal/ })
      .click()
    const expired = credentialRow(page, EXPIRED, wide)
    await expect(expired).toBeVisible()
    await expect(first).toHaveCount(0)
    await expectPlatformIcons(page)
    await capture(page, testInfo, 'accounts-abnormal')

    // A reason is one line; it opens to the whole text and what to do.
    await reasonLines(expired).filter({ hasText: 'Refresh token' }).click()
    await expect(
      page.locator('[data-slot=popover-content]').getByText(REVOKED)
    ).toBeVisible()
    await capture(page, testInfo, 'accounts-reason')
    await page.keyboard.press('Escape')

    await expired.getByText('research@example.com', { exact: true }).click()
    const details = page.getByRole('dialog', {
      name: 'Account details',
      exact: true,
    })
    await expect(details.getByText(REVOKED)).toBeVisible()
    await expectPlatformIcons(page)
    await capture(page, testInfo, 'account-details')
    await details
      .locator('[data-slot=dialog-footer]')
      .getByRole('button', { name: 'Close', exact: true })
      .click()
    await expect(details).toHaveCount(0)

    await page
      .getByRole('group', { name: 'Account statistics', exact: true })
      .getByRole('button', { name: /^All/ })
      .click()
    const shared = credentialRow(page, 'dev1@example.com', wide).first()
    await shared.getByText('dev1@example.com', { exact: true }).click()
    // File names and indexes stay in the details, where they can be copied.
    await expect(
      details.getByText('claude-a1f04c2d.json', { exact: true })
    ).toBeVisible()
    await expectPlatformIcons(page)
    await capture(page, testInfo, 'cpa-account-details')
    await details
      .locator('[data-slot=dialog-footer]')
      .getByRole('button', { name: 'Close', exact: true })
      .click()

    // The list keeps its place when the actions take over the filters.
    if (wide) {
      expect(
        Math.abs((selected?.height ?? 0) - (before?.height ?? 0))
      ).toBeLessThanOrEqual(2)
    }
  })

  test(`credentials at ${size.width}px: adding, sources, empty and failed`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(size)
    await loginAsRoot(page)
    const server = await serveAccountsPage(page)
    await page.goto('/accounts')
    await expect(credentialRow(page, FIRST, wide)).toBeVisible()

    await page
      .getByRole('button', { name: 'Add credential', exact: true })
      .first()
      .click()
    await expect(
      page.getByRole('menuitem', { name: 'CPA source', exact: true })
    ).toBeVisible()
    await capture(page, testInfo, 'accounts-add-menu')
    await page.keyboard.press('Escape')

    await accountFilters(page)
      .getByRole('button', { name: 'Manage sources (2)', exact: true })
      .click()
    const sources = page.getByRole('dialog', {
      name: 'CPA sources',
      exact: true,
    })
    await expect(
      sources.getByText('cpa.example.com', { exact: true })
    ).toBeVisible()
    await capture(page, testInfo, 'cpa-sources')
    await sources
      .locator('[data-slot=dialog-footer]')
      .getByRole('button', { name: 'Close', exact: true })
      .click()

    server.rows = []
    server.sources = []
    await page.reload()
    await expect(
      page.getByText('No accounts found', { exact: true })
    ).toBeVisible()
    await capture(page, testInfo, 'accounts-empty')

    server.broken = true
    await page.reload()
    await expect(
      page.getByText('Failed to load accounts', { exact: true })
    ).toBeVisible({ timeout: RETRIED_LOAD })
    await capture(page, testInfo, 'accounts-failed')
  })
}
