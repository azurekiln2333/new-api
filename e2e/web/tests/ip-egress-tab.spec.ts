import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'
import { proxyTab } from './helpers/proxies'

const ENDPOINTS_PATH = '/api/proxy/egress/endpoints'
const GROUPS_PATH = '/api/proxy/egress/groups'
const TARGETS_PATH = '/api/system-info/update/targets'

interface EgressFixtureItem {
  id: string
  kind: 'cluster_node'
  source_key: string
  name: string
  group_ids: string[]
  enabled: boolean
  online: boolean
  eligible: boolean
  unavailable_reason: string
  relay_url: string
  exit_ip: string | null
  region: string | null
  latency_ms: number | null
  checked_at: number | null
  bound_channel_count: number
  probe_state?: 'online' | 'failed' | 'syncing' | 'unknown'
  failure_reason?: string
  failure_detail?: string
  last_checked_at?: number | null
  last_success_at?: number | null
  is_local?: boolean
  instance_online?: boolean
  heartbeat_at?: number | null
  is_master?: boolean
}

const NOW = 1_700_000_000

function fixture(
  id: string,
  sourceKey: string,
  overrides: Partial<EgressFixtureItem> = {}
): EgressFixtureItem {
  return {
    id,
    kind: 'cluster_node',
    source_key: sourceKey,
    name: sourceKey,
    group_ids: [],
    enabled: true,
    online: true,
    eligible: true,
    unavailable_reason: '',
    relay_url: `https://${sourceKey}.example.invalid`,
    exit_ip: null,
    region: null,
    latency_ms: 42,
    checked_at: NOW - 2,
    bound_channel_count: 0,
    probe_state: 'online',
    last_checked_at: NOW - 2,
    last_success_at: NOW - 2,
    is_local: false,
    instance_online: true,
    heartbeat_at: NOW - 1,
    is_master: false,
    ...overrides,
  }
}

// Master sorts last alphabetically. A live node with a broken domain still
// counts as Online, the stale node carries a healthy probe to prove the
// heartbeat wins over the domain check, and heartbeat-only never ran a probe.
// `filler` nodes give the directory enough rows to need its own scroll: 36
// fillers plus the four named nodes above make the list taller than the
// viewport, so the scroll contract can be asserted.
const fillerNodes: EgressFixtureItem[] = Array.from(
  { length: 36 },
  (_, index) => {
    const name = `filler-${String(index + 1).padStart(2, '0')}`
    return fixture(`filler-${index + 1}`, name, { group_ids: [] })
  }
)

const fixtures: EgressFixtureItem[] = [
  fixture('11', 'worker-b', { relay_url: '', latency_ms: null }),
  fixture('12', 'z-master', { is_master: true }),
  fixture('13', 'stale-node', {
    instance_online: false,
    online: false,
    eligible: false,
    probe_state: 'failed',
    failure_reason: 'timeout',
    last_checked_at: NOW - 400,
    checked_at: NOW - 400,
    heartbeat_at: NOW - 400,
  }),
  fixture('14', 'domain-broken', {
    probe_state: 'failed',
    failure_reason: 'http_status',
    failure_detail: '502',
    eligible: false,
    latency_ms: null,
    last_success_at: NOW - 600,
  }),
  fixture('15', 'heartbeat-only', {
    probe_state: 'syncing',
    checked_at: null,
    last_checked_at: null,
    last_success_at: null,
    latency_ms: null,
    heartbeat_at: NOW - 3,
  }),
  ...fillerNodes,
]

const NAMED_NODES = ['z-master', 'domain-broken', 'worker-b', 'heartbeat-only']
const FILLER_NAMES = fillerNodes.map((item) => item.source_key)

async function routeEgressFixtures(page: Page, endpoints: EgressFixtureItem[]) {
  await page.route(`**${ENDPOINTS_PATH}**`, (route) =>
    route.fulfill({
      json: {
        success: true,
        message: '',
        data: {
          items: endpoints,
          total: endpoints.length,
          page: 1,
          page_size: 100,
        },
      },
    })
  )
  await page.route(`**${GROUPS_PATH}**`, (route) =>
    route.fulfill({
      json: {
        success: true,
        message: '',
        data: { items: [], total: 0, page: 1, page_size: 100 },
      },
    })
  )
  await page.route(`**${TARGETS_PATH}`, (route) =>
    route.fulfill({
      json: { success: true, message: '', data: { nodes: [], self: '' } },
    })
  )
}

async function openEgressTab(page: Page) {
  await proxyTab(page, 'IP / Egress').click()
  await expect(
    page
      .getByRole('button', { name: 'Create region group', exact: true })
      .first()
  ).toBeVisible()
}

/** The node's row on wide screens, or its card at 390px. */
function nodeItem(page: Page, width: number, sourceKey: string) {
  return width === 390
    ? page.locator('article').filter({ hasText: sourceKey }).first()
    : page.getByRole('row').filter({ hasText: sourceKey }).first()
}

async function nodeOrder(page: Page, width: number): Promise<string[]> {
  const selector = width === 390 ? 'article' : 'tbody tr'
  const known = [...NAMED_NODES, ...FILLER_NAMES]
  return page.locator(selector).evaluateAll(
    (nodes, names) =>
      nodes.map((node) => {
        // A table row joins its cells without a separator, so match the prefix.
        const text = (node.textContent ?? '').trim()
        return names.find((name) => text.startsWith(name)) ?? text
      }),
    known
  )
}

/** The list area that owns vertical scrolling on the egress tab. */
function egressScroller(page: Page) {
  return page
    .locator('div.overflow-y-auto')
    .filter({
      has: page.getByRole('button', { name: 'Show stale (1)' }).first(),
    })
    .first()
}

for (const width of [1440, 390]) {
  test(`IP / Egress: heartbeat first, master first, stale toggle, scrollable list and icon row actions at ${width}px`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    await routeEgressFixtures(page, fixtures)
    await page.goto('/proxies')
    await openEgressTab(page)
    await expect(
      page.getByText('heartbeat-only', { exact: true })
    ).toBeVisible()
    // Like the list, the count of the tab leaves out the stale node.
    await expect(proxyTab(page, 'IP / Egress')).toContainText(
      String(fixtures.length - 1)
    )

    // Master leads, then natural name order; the stale node is hidden by
    // default no matter how healthy its last probe was.
    await expect
      .poll(() => nodeOrder(page, width))
      .toEqual([
        'z-master',
        'domain-broken',
        ...FILLER_NAMES,
        'heartbeat-only',
        'worker-b',
      ])
    await expect(nodeItem(page, width, 'stale-node')).toHaveCount(0)
    const toggle = page.getByRole('button', { name: 'Show stale (1)' })
    await expect(toggle).toBeVisible()
    await expect(toggle).toHaveAttribute('aria-pressed', 'false')

    const master = nodeItem(page, width, 'z-master')
    await expect(master.getByText('Master', { exact: true })).toBeVisible()

    // Heartbeat wins over the probe: a failing HTTP 502 domain probe keeps the
    // row Online and explains forwarding in the second line.
    const broken = nodeItem(page, width, 'domain-broken')
    await expect(
      broken.getByRole('button', { name: 'Probe status for domain-broken' })
    ).toContainText('Online')
    await expect(broken.getByText('Domain unreachable: HTTP 502')).toBeVisible()

    // A live node without a domain still reads Online with the forwarding hint.
    const worker = nodeItem(page, width, 'worker-b')
    await expect(
      worker.getByRole('button', { name: 'Probe status for worker-b' })
    ).toContainText('Online')
    await expect(worker.getByText('No domain. Cannot forward.')).toBeVisible()

    // No probe yet: Last checked shows the heartbeat time, not a dash.
    const heartbeatOnly = nodeItem(page, width, 'heartbeat-only')
    await expect(
      heartbeatOnly.getByRole('button', {
        name: 'Probe status for heartbeat-only',
      })
    ).toContainText('Online')
    await expect(heartbeatOnly.getByText('Checking domain')).toBeVisible()
    await expect(heartbeatOnly.getByTitle(/\d{4}/)).toHaveCount(1)

    // The toggle shows the stale node and its choice survives a reload.
    await toggle.click()
    await expect(nodeItem(page, width, 'stale-node')).toBeVisible()
    await expect(toggle).toHaveAttribute('aria-pressed', 'true')
    await page.reload()
    await openEgressTab(page)
    await expect(
      page.getByText('heartbeat-only', { exact: true })
    ).toBeVisible()
    await expect(nodeItem(page, width, 'stale-node')).toBeVisible()
    await expect(
      page.getByRole('button', { name: 'Show stale (1)' })
    ).toHaveAttribute('aria-pressed', 'true')

    // Pressing it again hides the stale rows and remembers the choice too.
    await page.getByRole('button', { name: 'Show stale (1)' }).click()
    await expect(nodeItem(page, width, 'stale-node')).toHaveCount(0)
    await expect(
      page.getByRole('button', { name: 'Show stale (1)' })
    ).toHaveAttribute('aria-pressed', 'false')

    // The list area owns the vertical scroll: with enough rows it scrolls,
    // the page header and the tab strip stay put, and the last row plus the
    // region groups section become visible at the bottom.
    const scroller = egressScroller(page)
    const metrics = await scroller.evaluate((element) => ({
      scrollHeight: element.scrollHeight,
      clientHeight: element.clientHeight,
    }))
    expect(metrics.scrollHeight).toBeGreaterThan(metrics.clientHeight)

    const header = page.getByRole('heading', {
      name: 'Proxy management',
      exact: true,
    })
    const tabStrip = proxyTab(page, 'IP / Egress')
    const headerBefore = await header.boundingBox()
    const tabBefore = await tabStrip.boundingBox()
    expect(headerBefore).not.toBeNull()
    expect(tabBefore).not.toBeNull()

    const lastNode = nodeItem(page, width, 'worker-b')
    await scroller.evaluate((element) => {
      element.scrollTop = element.scrollHeight
    })
    await expect(lastNode).toBeInViewport()
    // The wide table also has a Region groups column.
    await expect(
      page.locator('p').filter({ hasText: /^Region groups$/ })
    ).toBeInViewport()
    const headerAfter = await header.boundingBox()
    const tabAfter = await tabStrip.boundingBox()
    expect(headerAfter?.y).toBe(headerBefore?.y)
    expect(tabAfter?.y).toBe(tabBefore?.y)
    await scroller.evaluate((element) => {
      element.scrollTop = 0
    })
    await expect(master).toBeInViewport()

    // Row actions: a horizontal icon strip (test, edit domain) plus the
    // overflow menu; never stacked or text buttons. The buttons are found by
    // accessible name so the same assertions work for table rows and for the
    // 390px card.
    const actionButtons = [
      master.getByRole('button', { name: 'Test z-master', exact: true }),
      master.getByRole('button', {
        name: 'Edit domain row z-master',
        exact: true,
      }),
      master.getByRole('button', { name: 'Open menu', exact: true }),
    ]
    for (const button of actionButtons) {
      await expect(button).toBeVisible()
      await expect(button).toHaveText('')
    }
    const boxes = []
    for (const button of actionButtons) {
      boxes.push(await button.boundingBox())
    }
    for (const box of boxes) {
      expect(box).not.toBeNull()
      expect(box!.width).toBeLessThanOrEqual(40)
      expect(box!.height).toBeLessThanOrEqual(40)
    }
    const firstBox = boxes[0]!
    const lastBox = boxes[boxes.length - 1]!
    for (let i = 1; i < boxes.length; i += 1) {
      // Same line: the three icons share one vertical centre.
      expect(Math.abs(boxes[i]!.y - firstBox.y)).toBeLessThan(4)
      expect(boxes[i]!.x).toBeGreaterThan(boxes[i - 1]!.x)
    }
    for (const label of ['Test', 'Edit domain']) {
      // Icon-only: the tooltip/caption text is never rendered inside the
      // node's own carrier.
      await expect(master.getByText(label, { exact: true })).toHaveCount(0)
    }
    expect(lastBox.x).toBeGreaterThan(firstBox.x)

    // No horizontal page scrolling at either width.
    const overflow = await page.evaluate(() => ({
      doc: document.documentElement.scrollWidth,
      view: document.documentElement.clientWidth,
    }))
    expect(overflow.doc).toBeLessThanOrEqual(overflow.view)

    await testInfo.attach(`ip-egress-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })
  })
}
