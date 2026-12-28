import { expect, test, type Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

const INSTANCES_PATH = '/api/system-info/instances'
const TARGETS_PATH = '/api/system-info/update/targets'
const SYNC_PATH = '/api/system-info/sync'

const VIEWPORTS = [
  { name: '1440', width: 1440, height: 1000 },
  { name: '390', width: 390, height: 844 },
] as const

type Rotation = {
  node_name: string
  managed_ip: string
  health: string
  dns: string
  last_check: number
  manual_out: boolean
  version: number
  enabled: boolean
  probe_mode: 'origin_ca' | 'public' | 'direct'
  port: number
  revision: string
}

function rotation(nodeName: string, overrides: Partial<Rotation>): Rotation {
  return {
    node_name: nodeName,
    managed_ip: '203.0.113.19',
    health: 'healthy',
    dns: 'active',
    last_check: 1788600000,
    manual_out: false,
    version: 1,
    enabled: true,
    probe_mode: 'origin_ca',
    port: 443,
    revision: 'rev',
    ...overrides,
  }
}

function instance(
  nodeName: string,
  rotationState?: Rotation
): Record<string, unknown> {
  return {
    node_name: nodeName,
    status: 'online',
    stale_after_seconds: 90,
    started_at: 1788500000,
    last_seen_at: 1788600000,
    rotation: rotationState,
    info: {
      node: { name: nodeName },
      host: { hostname: `${nodeName}-host`, public_ip: '203.0.113.10' },
    },
  }
}

// Four instances: normal, manually removed, unhealthy, and rotation off.
const INSTANCES = [
  instance('dns-normal', rotation('dns-normal', {})),
  instance(
    'dns-manual-out',
    rotation('dns-manual-out', {
      manual_out: true,
      health: 'healthy',
      dns: 'removed',
    })
  ),
  instance(
    'dns-unhealthy',
    rotation('dns-unhealthy', { health: 'unhealthy', dns: 'last_healthy' })
  ),
  instance('dns-off', rotation('dns-off', { enabled: false, dns: 'disabled' })),
]

async function routeSystemInfo(page: Page): Promise<void> {
  await page.route(`**${INSTANCES_PATH}`, async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    await route.fulfill({
      json: { success: true, message: '', data: INSTANCES },
    })
  })
  await page.route(`**${TARGETS_PATH}`, (route) =>
    route.fulfill({
      json: {
        success: true,
        message: '',
        data: { nodes: [], self: 'dns-normal' },
      },
    })
  )
  await page.route(`**${SYNC_PATH}`, (route) =>
    route.fulfill({
      json: { success: true, message: '', data: { topics: [], nodes: [] } },
    })
  )
  await page.route('**/api/system-info/secret-box/status', (route) =>
    route.fulfill({
      json: {
        success: true,
        message: '',
        data: { configured: true, mismatched_nodes: [], unreported_nodes: [] },
      },
    })
  )
}

/** The instance table row carrying one node name on wide screens. */
function instanceRow(page: Page, nodeName: string) {
  return page.getByRole('row').filter({ hasText: nodeName })
}

test('DNS rotation cell stays two lines with row-icon actions at 1440 and 390', async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  await routeSystemInfo(page)

  for (const viewport of VIEWPORTS) {
    await page.setViewportSize({
      width: viewport.width,
      height: viewport.height,
    })
    await page.goto('/system-info')
    await expect(
      page.getByRole('heading', { name: 'Instances', exact: true })
    ).toBeVisible()
    await expect(page.getByText('dns-normal').first()).toBeVisible()

    if (viewport.name === '1440') {
      // Normal: a single badge, no inline text button, icon action present.
      const normal = instanceRow(page, 'dns-normal')
      await expect(normal.getByText('healthy', { exact: true })).toBeVisible()
      await expect(normal.getByText('active', { exact: true })).toHaveCount(0)
      await expect(
        normal.getByRole('button', { name: 'Remove from DNS rotation' })
      ).toBeVisible()
      // No prose text button inside the DNS cell.
      const dnsColumn =
        (await page
          .getByRole('columnheader')
          .allTextContents()
          .then((headers) => headers.indexOf('DNS rotation'))) ?? -1
      const normalCell = normal.getByRole('cell').nth(dnsColumn)
      await expect(
        normalCell.getByRole('button', { name: 'Remove from DNS rotation' })
      ).toHaveCount(0)

      // Manually removed: both badges shown, restore icon in the row.
      const manual = instanceRow(page, 'dns-manual-out')
      await expect(manual.getByText('healthy', { exact: true })).toBeVisible()
      await expect(manual.getByText('removed', { exact: true })).toBeVisible()
      await expect(
        manual.getByRole('button', { name: 'Restore DNS rotation' })
      ).toBeVisible()

      // Unhealthy: both badges shown.
      const sick = instanceRow(page, 'dns-unhealthy')
      await expect(sick.getByText('unhealthy', { exact: true })).toBeVisible()
      await expect(
        sick.getByText('last_healthy', { exact: true })
      ).toBeVisible()

      // Rotation off: only a dash, no badge, no action.
      const off = instanceRow(page, 'dns-off')
      const offCell = off.getByRole('cell').nth(dnsColumn)
      await expect(offCell).toHaveText('-')
      await expect(
        off.getByRole('button', { name: 'Remove from DNS rotation' })
      ).toHaveCount(0)

      // Every row keeps a uniform height of at most 64px.
      const rows = [
        instanceRow(page, 'dns-normal'),
        instanceRow(page, 'dns-manual-out'),
        instanceRow(page, 'dns-unhealthy'),
        instanceRow(page, 'dns-off'),
      ]
      for (const row of rows) {
        const height = await row.evaluate(
          (el) => el.getBoundingClientRect().height
        )
        expect(height).toBeLessThanOrEqual(64)
      }
    } else {
      // 390: the card keeps status and action without horizontal scrolling.
      const card = page.locator('article').filter({ hasText: 'dns-normal' })
      await expect(card.getByText('healthy', { exact: true })).toBeVisible()
      await expect(
        card.getByRole('button', { name: 'Remove from DNS rotation' })
      ).toBeVisible()
      const offCard = page.locator('article').filter({ hasText: 'dns-off' })
      await expect(
        offCard.getByRole('button', { name: 'Remove from DNS rotation' })
      ).toHaveCount(0)
      const overflow = await page.evaluate(() => ({
        doc: document.documentElement.scrollWidth,
        view: document.documentElement.clientWidth,
      }))
      expect(overflow.doc).toBeLessThanOrEqual(overflow.view)
    }

    await page.screenshot({
      path: testInfo.outputPath(`instance-dns-cell-${viewport.name}.png`),
      fullPage: true,
    })
  }
})
