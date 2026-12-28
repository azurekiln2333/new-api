import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const VIEWPORTS = [
  { name: '1440', width: 1440, height: 900 },
  { name: '390', width: 390, height: 844 },
] as const

const CLOUDFLARE_SETTINGS = {
  enabled: true,
  zone_id: '0123456789abcdef0123456789abcdef',
  record_name: 'api.example.com',
  trace_url: 'https://1.1.1.1/cdn-cgi/trace',
  probe_mode: 'origin_ca',
  port: 443,
  token_configured: false,
  revision: 'revision-1',
}

// One healthy node, one that discovered nothing, one whose override is
// invalid. The settings page must flag only the two problem nodes.
async function mockCloudflareAndInstances(
  page: import('@playwright/test').Page
) {
  await page.route('**/api/system-info/cloudflare', (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({
      json: { success: true, message: '', data: CLOUDFLARE_SETTINGS },
    })
  })
  await page.route('**/api/system-info/instances', (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({
      json: {
        success: true,
        message: '',
        data: [
          {
            node_name: 'master-node',
            status: 'online',
            info: {
              role: { is_master: true },
              node: { name: 'master-node' },
              host: { public_ip: '203.0.113.10', ip_source: 'env' },
            },
          },
          {
            node_name: 'worker-nothing',
            status: 'online',
            info: {
              role: { is_master: false },
              node: { name: 'worker-nothing' },
              host: { public_ip: '', ip_source: 'unavailable' },
            },
          },
          {
            node_name: 'worker-bad-override',
            status: 'online',
            info: {
              role: { is_master: false },
              node: { name: 'worker-bad-override' },
              host: { public_ip: '', ip_source: 'invalid_override' },
            },
          },
        ],
      },
    })
  })
}

for (const viewport of VIEWPORTS) {
  test(`Cloudflare DNS flags the problem instance public IP sources at ${viewport.name}`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({
      width: viewport.width,
      height: viewport.height,
    })
    await loginAsRoot(page)
    await mockCloudflareAndInstances(page)
    await page.goto('/system-settings/operations/cloudflare')
    await expect(
      page
        .getByRole('heading', { name: 'Cloudflare DNS rotation', exact: true })
        .first()
    ).toBeVisible()

    // The two problem nodes are named with their fix; the healthy one is not.
    await expect(
      page.getByText('worker-nothing', { exact: true })
    ).toBeVisible()
    await expect(
      page.getByText('worker-bad-override', { exact: true })
    ).toBeVisible()
    await expect(
      page.getByText(
        'Not detected: set INSTANCE_PUBLIC_IP or check the public IPv4 discovery URL',
        { exact: true }
      )
    ).toBeVisible()
    await expect(
      page.getByText('INSTANCE_PUBLIC_IP is not a public IPv4 address', {
        exact: true,
      })
    ).toBeVisible()
    await testInfo.attach(`cf-ip-source-${viewport.name}.png`, {
      body: await page.screenshot({ fullPage: true }),
      contentType: 'image/png',
    })
  })
}

// Four online instances with rotation on: two reported an address, two did
// not. The summary names only the silent pair.
async function mockCloudflareAndPartialInstances(
  page: import('@playwright/test').Page
) {
  await page.route('**/api/system-info/cloudflare', (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({
      json: { success: true, message: '', data: CLOUDFLARE_SETTINGS },
    })
  })
  await page.route('**/api/system-info/instances', (route) => {
    if (route.request().method() !== 'GET') return route.continue()
    return route.fulfill({
      json: {
        success: true,
        message: '',
        data: [
          {
            node_name: 'master-node',
            status: 'online',
            info: {
              role: { is_master: true },
              node: { name: 'master-node' },
              host: { public_ip: '203.0.113.10', ip_source: 'env' },
            },
          },
          {
            node_name: 'worker-ok',
            status: 'online',
            info: {
              role: { is_master: false },
              node: { name: 'worker-ok' },
              host: { public_ip: '203.0.113.11', ip_source: 'trace' },
            },
          },
          {
            node_name: 'worker-silent-1',
            status: 'online',
            info: {
              role: { is_master: false },
              node: { name: 'worker-silent-1' },
              host: { public_ip: '', ip_source: '' },
            },
          },
          {
            node_name: 'worker-silent-2',
            status: 'online',
            info: {
              role: { is_master: false },
              node: { name: 'worker-silent-2' },
              host: { public_ip: '', ip_source: '' },
            },
          },
        ],
      },
    })
  })
}

for (const viewport of VIEWPORTS) {
  test(`rotation on with two silent instances names only those two at ${viewport.name}`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({
      width: viewport.width,
      height: viewport.height,
    })
    await loginAsRoot(page)
    await mockCloudflareAndPartialInstances(page)
    await page.goto('/system-settings/operations/cloudflare')
    await expect(
      page
        .getByRole('heading', { name: 'Cloudflare DNS rotation', exact: true })
        .first()
    ).toBeVisible()

    await expect(
      page.getByText(
        'No public IPv4 reported yet: worker-silent-1, worker-silent-2. Check back later.',
        {
          exact: true,
        }
      )
    ).toBeVisible()
    await expect(page.getByText('worker-ok', { exact: true })).toHaveCount(0)
    await expect(page.getByText('master-node', { exact: true })).toHaveCount(0)
    await testInfo.attach(`cf-ip-source-partial-${viewport.name}.png`, {
      body: await page.screenshot({ fullPage: true }),
      contentType: 'image/png',
    })
  })
}

for (const viewport of VIEWPORTS) {
  test(`a self-hosted channel with a none site type explains how to enable check-in at ${viewport.name}`, async ({
    page,
  }, testInfo) => {
    await page.setViewportSize({
      width: viewport.width,
      height: viewport.height,
    })
    await loginAsRoot(page)
    const prefix = `checkin-hint-${randomUUID().slice(0, 8)}`
    let channelId = 0
    try {
      const created = await apiRequest<{ ids: number[] }>(
        page,
        '/api/channel/',
        {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: prefix,
              type: 1,
              key: `checkin-hint-key-${prefix}`,
              base_url: `https://${prefix}.example.invalid`,
              models: 'gpt-4o-mini',
              group: 'default',
              site_type: 'none',
            },
          },
        }
      )
      channelId = created.data?.ids?.[0] ?? 0
      expect(channelId).toBeGreaterThan(0)
      await page.evaluate(() => {
        localStorage.setItem('channels:view-mode', 'table')
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      })
      await page.goto(`/channels/?filter=${prefix}`)
      const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(row).toBeVisible()
      await row.getByRole('button', { name: prefix, exact: true }).click()
      const details = page.getByRole('dialog', { name: prefix, exact: true })
      await expect(details).toBeVisible()
      const checkin = details.getByRole('region', {
        name: 'Channel check-in',
        exact: true,
      })
      await expect(
        checkin.getByText(
          'Check-in is off while Site type is None. Edit the channel and set Site type to Sub2API or New API to enable it.',
          { exact: true }
        )
      ).toBeVisible()
      await expect(
        checkin.getByRole('button', { name: 'Check in', exact: true })
      ).toHaveCount(0)
      await testInfo.attach(`checkin-hint-${viewport.name}.png`, {
        body: await page.screenshot({ fullPage: true }),
        contentType: 'image/png',
      })
    } finally {
      if (channelId > 0) {
        try {
          await apiRequest(page, `/api/channel/${channelId}`, {
            method: 'DELETE',
          })
        } catch {
          // The channel may already be gone; nothing else to clean here.
        }
      }
    }
  })
}
