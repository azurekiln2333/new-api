import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'
import { proxyTab } from './helpers/proxies'

interface EgressProbeEndpoint {
  id: string
  source_key: string
  name: string
  eligible?: boolean
  probe_state?: string
  failure_reason?: string
  failure_detail?: string
  last_checked_at?: number | null
  is_local?: boolean
  instance_online?: boolean
}

const FAILURE_TEXT: Record<string, string> = {
  timeout: 'Timed out',
  dns: 'DNS failed',
  tls: 'TLS failed',
  connect: 'Connection failed',
  http_status: 'HTTP error',
  rejected: 'Rejected',
  redis: 'Redis unavailable',
  stale: 'Heartbeat stale',
  missing_relay_url: 'No relay address',
  not_configured: 'Not configured',
  unhealthy: 'Probe failed',
}

const STATE_TEXT: Record<string, string> = {
  online: 'Online',
  failed: 'Online',
  syncing: 'Online',
  unknown: 'Online',
}

function reasonText(endpoint: EgressProbeEndpoint): string {
  if (endpoint.failure_reason === 'http_status' && endpoint.failure_detail) {
    return `HTTP ${endpoint.failure_detail}`
  }
  if (!endpoint.failure_reason) return ''
  return FAILURE_TEXT[endpoint.failure_reason] ?? 'Probe failed'
}

/** Second-line domain hint for a live node whose domain probe failed. */
function domainHintText(endpoint: EgressProbeEndpoint): string {
  const reason = reasonText(endpoint)
  if (!reason) return ''
  return `Domain unreachable: ${reason}`
}

async function readEndpoints(page: Page): Promise<EgressProbeEndpoint[]> {
  const response = await apiRequest<{ items: EgressProbeEndpoint[] }>(
    page,
    '/api/proxy/egress/endpoints',
    { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
  )
  return response.data?.items ?? []
}

async function readLocalEndpoint(page: Page): Promise<EgressProbeEndpoint> {
  // The background round records a real result for the local node. The
  // isolated E2E server is a single instance without Redis, where the local
  // self check reports "online".
  await expect
    .poll(
      async () => {
        const items = await readEndpoints(page)
        return items.find((item) => item.is_local)?.last_checked_at ?? 0
      },
      { timeout: 30_000, intervals: [500, 1000] }
    )
    .toBeGreaterThan(0)
  const local = (await readEndpoints(page)).find((item) => item.is_local)
  if (!local) {
    throw new Error('the local node is missing from the egress catalog')
  }
  return local
}

async function openEgressTab(page: Page): Promise<void> {
  await proxyTab(page, 'IP / Egress').click()
  await expect(
    page
      .getByRole('button', { name: 'Create region group', exact: true })
      .first()
  ).toBeVisible()
  // The directory hides stale rows behind a single Show stale (N) switch.
  // With no stale node the switch is disabled, so only press it when it is
  // enabled; a live node is always listed either way.
  const toggle = page.getByRole('button', { name: /^Show stale \(\d+\)$/ })
  if (await toggle.isEnabled()) {
    await toggle.click()
  }
}

function localRow(page: Page, localName: string, width: number) {
  // At 390px the directory renders a card (article) per node; on wide
  // screens it is a table row. Same-named buttons exist for every node, so
  // every locator starts from this node's own carrier and stays unique.
  return width < 640
    ? page.locator('article').filter({ hasText: localName }).first()
    : page.getByRole('row').filter({ hasText: localName }).first()
}

function statusText(endpoint: EgressProbeEndpoint): string {
  return STATE_TEXT[endpoint.probe_state ?? 'online'] ?? 'Online'
}

for (const width of [1440, 390]) {
  test(`egress probe state survives reload, shows its reason, and follows polling at ${width}px`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const local = await readLocalEndpoint(page)
    const statusName = new RegExp(`Probe status for ${local.source_key}`)

    await page.goto('/proxies')
    await openEgressTab(page)
    const row = localRow(page, local.source_key, width)
    await expect(row).toBeVisible()
    const status = row.getByRole('button', { name: statusName })
    await expect(status).toContainText(statusText(local))
    if (domainHintText(local)) {
      await expect(row.getByText(domainHintText(local))).toBeVisible()
    }

    // The recorded result must survive a reload instead of falling back to an
    // empty "not checked" row.
    await page.reload()
    await openEgressTab(page)
    const reloadedRow = localRow(page, local.source_key, width)
    const reloadedStatus = reloadedRow.getByRole('button', {
      name: statusName,
    })
    await expect(reloadedStatus).toBeVisible()
    await expect(reloadedStatus).toContainText(statusText(local))
    if (domainHintText(local)) {
      await expect(reloadedRow.getByText(domainHintText(local))).toBeVisible()
    }

    // A manual test shows this round's concrete failure reason in the row, not
    // only a generic "Test failed" notice.
    const testButton = reloadedRow.getByRole('button', {
      name: `Test ${local.name || local.source_key}`,
      exact: true,
    })
    await testButton.click()
    // The isolated E2E server is a single instance without Redis, so the local
    // self check is reachable and the row stays online after a manual test.
    await expect(
      page.getByText('Endpoint reachable', { exact: true })
    ).toBeVisible()
    const manual = await readLocalEndpoint(page)
    expect(manual.eligible).toBe(true)
    expect(manual.probe_state).toBe('online')
    await expect(reloadedStatus).toContainText('Online')
    await expect(reloadedRow.getByRole('alert')).toHaveCount(0)

    // Flip the backend answer while the page stays open: the 10-second catalog
    // poll must show the new state and its HTTP code without a reload.
    await page.route('**/api/proxy/egress/endpoints**', async (route) => {
      if (route.request().method() !== 'GET') {
        await route.continue()
        return
      }
      const response = await route.fetch()
      const body = await response.json()
      for (const item of body?.data?.items ?? []) {
        if (item?.id !== local.id) continue
        // Only a node with a domain can report a domain failure.
        item.relay_url = 'https://node.example.invalid'
        item.probe_state = 'failed'
        item.failure_reason = 'http_status'
        item.failure_detail = '502'
        item.eligible = false
      }
      await route.fulfill({ response, json: body })
    })
    const polledRow = localRow(page, local.source_key, width)
    // Heartbeat stays fresh, so the row stays Online; the failed domain probe
    // shows its concrete HTTP code on the second line.
    await expect(
      polledRow.getByRole('button', { name: statusName })
    ).toContainText('Online', { timeout: 25_000 })
    const polledHint = polledRow.getByText('Domain unreachable: HTTP 502')
    await expect(polledHint).toBeVisible({ timeout: 25_000 })
    // The reason stays fully readable: no clipping at 1440 or 390.
    const clipped = await polledHint.evaluate(
      (element) => element.scrollWidth > element.clientWidth
    )
    expect(clipped).toBe(false)
    expect(page.url()).toContain('/proxies')
  })
}
