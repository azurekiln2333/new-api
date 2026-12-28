import { expect, test, type Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

const BASE = '/api/security-audit'
const VIEWPORTS = [
  { name: '1440', width: 1440, height: 1000 },
  { name: '390', width: 390, height: 844 },
] as const

const PREHASH_FIXTURE = {
  success: true,
  data: {
    items: [
      {
        hash: 'a'.repeat(64),
        user_id: 7,
        category: 'malware',
        source: 'auto',
        rune_len: 30,
        preview: 'first flagged message',
        created_at: 1788600000,
      },
      {
        hash: 'b'.repeat(64),
        user_id: 1,
        category: 'other',
        source: 'root',
        rune_len: 12,
        preview: 'second flagged message',
        created_at: 1788500000,
      },
    ],
    total: 2,
    page: 1,
    page_size: 20,
  },
}

const RISK_CONTROL_FIXTURE = {
  success: true,
  data: {
    queue: { depth: 7, capacity: 32, workers_active: 1, workers_total: 2 },
    cpu_paused: false,
    cpu_usage: 15,
    cpu_threshold: 60,
    auto_ban: { enabled: false, threshold: 3, window_seconds: 604800 },
    prehash: { min_length: 24 },
    suspicion: { window_seconds: 604800, accounts: [] },
    banned: [],
    record_retention: {
      record_non_hits: false,
      hit_retention_days: 0,
      non_hit_retention_days: 0,
    },
  },
}

async function openTab(page: Page, tab: string) {
  await page.goto('/security-audit')
  await expect(
    page.getByRole('heading', { name: 'Security audit', exact: true })
  ).toBeVisible()
  await page.getByRole('tab', { name: tab, exact: true }).click()
  await expect(
    page.getByRole('tab', { name: tab, exact: true })
  ).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByRole('tabpanel')).toBeVisible()
}

async function mockInstances(page: Page) {
  await page.route('**/api/system-info/instances', async (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    await route.fulfill({
      json: {
        success: true,
        data: [
          {
            node_name: 'master-node',
            status: 'online',
            stale_after_seconds: 90,
            started_at: 1788500000,
            last_seen_at: 1788600000,
            update_capable: true,
            disabled: false,
            info: {
              host: { hostname: 'master-host', public_ip: '203.0.113.10' },
              role: { is_master: true },
            },
          },
          {
            node_name: 'worker-node',
            status: 'online',
            stale_after_seconds: 90,
            started_at: 1788500000,
            last_seen_at: 1788600000,
            update_capable: true,
            disabled: true,
            info: {
              host: { hostname: 'worker-host', public_ip: '203.0.113.11' },
              role: { is_master: false },
            },
          },
        ],
      },
    })
  })
}

test.describe('audit actions and instance controls', () => {
  test('captures the risk control and prehash tabs at 1440 and 390', async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await loginAsRoot(page)
    await page.route(
      (url) => url.pathname === `${BASE}/risk-control`,
      async (route) => {
        if (route.request().method() !== 'GET') return route.continue()
        await route.fulfill({ json: RISK_CONTROL_FIXTURE })
      }
    )
    await page.route(
      (url) => url.pathname === `${BASE}/prehash`,
      async (route) => {
        if (route.request().method() !== 'GET') return route.continue()
        await route.fulfill({ json: PREHASH_FIXTURE })
      }
    )
    for (const viewport of VIEWPORTS) {
      await page.setViewportSize({
        width: viewport.width,
        height: viewport.height,
      })
      await openTab(page, 'Risk control')
      const banPanel = page.getByRole('region', { name: 'Automatic ban' })
      await expect(banPanel).toBeVisible()
      await expect(
        banPanel.getByRole('switch', { name: 'Enable automatic ban' })
      ).toBeVisible()
      await expect(
        banPanel.getByRole('spinbutton', {
          name: 'Confirmed violations before a ban',
        })
      ).toHaveValue('3')
      await expect(
        banPanel.getByRole('spinbutton', {
          name: 'Minimum flagged message length',
        })
      ).toHaveValue('24')
      await expect(
        page.getByRole('region', { name: 'Banned accounts' })
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath(`risk-control-${viewport.name}.png`),
        fullPage: true,
        animations: 'disabled',
      })
      await testInfo.attach(`risk-control-${viewport.name}`, {
        path: testInfo.outputPath(`risk-control-${viewport.name}.png`),
        contentType: 'image/png',
      })
      await openTab(page, 'Flagged messages')
      await expect(
        page.getByText('first flagged message', { exact: true })
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath(`flagged-messages-${viewport.name}.png`),
        fullPage: true,
        animations: 'disabled',
      })
      await testInfo.attach(`flagged-messages-${viewport.name}`, {
        path: testInfo.outputPath(`flagged-messages-${viewport.name}.png`),
        contentType: 'image/png',
      })
    }
  })

  test('captures the instance disable and restore controls at 1440 and 390', async ({
    page,
  }, testInfo) => {
    test.setTimeout(120_000)
    await loginAsRoot(page)
    await mockInstances(page)
    for (const viewport of VIEWPORTS) {
      await page.setViewportSize({
        width: viewport.width,
        height: viewport.height,
      })
      await page.goto('/system-info')
      await expect(
        page.getByText('master-node', { exact: true }).first()
      ).toBeVisible()
      await expect(
        page.getByText('worker-node', { exact: true }).first()
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath(`system-instances-${viewport.name}.png`),
        fullPage: true,
        animations: 'disabled',
      })
    }
  })
})
