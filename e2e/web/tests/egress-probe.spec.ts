import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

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
  failed: 'Failed',
  syncing: 'Syncing',
  unknown: 'Not checked',
}

function reasonText(endpoint: EgressProbeEndpoint): string {
  if (endpoint.failure_reason === 'http_status' && endpoint.failure_detail) {
    return `HTTP ${endpoint.failure_detail}`
  }
  if (!endpoint.failure_reason) return ''
  return FAILURE_TEXT[endpoint.failure_reason] ?? 'Probe failed'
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
  // isolated E2E server runs without Redis, so "failed / Redis unavailable"
  // is a real observation; with Redis it is "online".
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
  await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()
  await expect(
    page
      .getByRole('button', { name: 'Create region group', exact: true })
      .first()
  ).toBeVisible()
  // The directory defaults to the "online" filter, which hides a failed node.
  // Show every node so the local probe result is on screen either way.
  const filter = page.getByRole('group', {
    name: 'Filter egress nodes by status',
  })
  await filter.getByRole('button', { name: /^All/ }).click()
}

function localRow(page: Page, localName: string) {
  // Same-named "Test" buttons exist for every node, so every locator starts
  // from this node's row and must stay unique in strict mode.
  return page.getByRole('row').filter({ hasText: localName }).first()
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
    const row = localRow(page, local.source_key)
    await expect(row).toBeVisible()
    const status = row.getByRole('button', { name: statusName })
    await expect(status).toHaveCount(1)
    await expect(status).toContainText(
      STATE_TEXT[local.probe_state ?? 'unknown'] ?? 'Not checked'
    )
    if (reasonText(local)) {
      await expect(status).toContainText(reasonText(local))
    }

    // The recorded result must survive a reload instead of falling back to an
    // empty "not checked" row.
    await page.reload()
    await openEgressTab(page)
    const reloadedRow = localRow(page, local.source_key)
    const reloadedStatus = reloadedRow.getByRole('button', {
      name: statusName,
    })
    await expect(reloadedStatus).toBeVisible()
    await expect(reloadedStatus).toContainText(
      STATE_TEXT[local.probe_state ?? 'unknown'] ?? 'Not checked'
    )
    if (reasonText(local)) {
      await expect(reloadedStatus).toContainText(reasonText(local))
    }

    // A manual test shows this round's concrete failure reason in the row, not
    // only a generic "Test failed" notice.
    const testButton = reloadedRow.getByRole('button', {
      name: `Test ${local.name || local.source_key}`,
      exact: true,
    })
    await testButton.click()
    const alert = reloadedRow.getByRole('alert')
    await expect(alert).toContainText('Test failed:')
    const manual = await readLocalEndpoint(page)
    // This spec runs against the isolated E2E server, which has no Redis, so
    // the local self check must report its concrete failure reason here.
    expect(manual.eligible).toBe(false)
    expect(manual.failure_reason).toBeTruthy()
    await expect(alert).toContainText(reasonText(manual))
    await expect(reloadedStatus).toContainText(reasonText(manual))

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
        item.probe_state = 'failed'
        item.failure_reason = 'http_status'
        item.failure_detail = '502'
        item.eligible = false
      }
      await route.fulfill({ response, json: body })
    })
    const polledStatus = localRow(page, local.source_key).getByRole('button', {
      name: statusName,
    })
    await expect(polledStatus).toContainText('Failed · HTTP 502', {
      timeout: 25_000,
    })
    expect(page.url()).toContain('/proxies')
  })
}
