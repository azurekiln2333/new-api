import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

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
]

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
  await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()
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
  return page.locator(selector).evaluateAll((nodes) =>
    nodes.map((node) => {
      const text = node.textContent ?? ''
      const match = text
        .trim()
        .match(/^(?:z-master|domain-broken|worker-b|heartbeat-only)/)
      return match ? match[0] : text.trim()
    })
  )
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

    // Master leads, then natural name order; the stale node is hidden by
    // default no matter how healthy its last probe was.
    await expect
      .poll(() => nodeOrder(page, width))
      .toEqual(['z-master', 'domain-broken', 'heartbeat-only', 'worker-b'])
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
    await expect(
      broken.getByText('Domain unreachable: HTTP 502')
    ).toBeVisible()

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

    // The tab's own column scrolls down to the region groups section.
    const scroller = page
      .locator('div.overflow-y-auto')
      .filter({
        has: page.getByRole('button', { name: 'Show stale (1)' }).first(),
      })
      .first()
    const metrics = await scroller.evaluate((element) => ({
      scrollHeight: element.scrollHeight,
      clientHeight: element.clientHeight,
    }))
    expect(metrics.scrollHeight).toBeGreaterThan(metrics.clientHeight)
    await scroller.evaluate((element) => {
      element.scrollTop = element.scrollHeight
    })
    await expect(
      page.getByText('Region groups', { exact: true })
    ).toBeInViewport()
    await scroller.evaluate((element) => {
      element.scrollTop = 0
    })

    // Row actions: a horizontal icon strip (test, edit domain) plus the
    // overflow menu; never stacked or text buttons.
    const actions = master.locator('button').first().locator('..')
    await expect(actions).toBeVisible()
    const buttons = actions.locator('button')
    await expect(buttons).toHaveCount(3)
    for (const name of [
      'Test z-master',
      'Edit domain row z-master',
      'Open menu',
    ]) {
      await expect(
        actions.getByRole('button', { name, exact: true })
      ).toBeVisible()
    }
    for (const text of ['Test', 'Edit domain']) {
      await expect(actions.getByText(text, { exact: true })).toHaveCount(0)
    }
    const boxes = await buttons.evaluateAll((elements) =>
      elements.map((element) => {
        const box = element.getBoundingClientRect()
        return {
          top: box.top,
          left: box.left,
          width: box.width,
          height: box.height,
        }
      })
    )
    for (const box of boxes) {
      expect(box.width).toBeLessThanOrEqual(40)
      expect(box.height).toBeLessThanOrEqual(40)
    }
    for (let i = 1; i < boxes.length; i += 1) {
      expect(Math.abs(boxes[i].top - boxes[0].top)).toBeLessThan(4)
      expect(boxes[i].left).toBeGreaterThan(boxes[i - 1].left)
    }

    await testInfo.attach(`ip-egress-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })
  })
}
