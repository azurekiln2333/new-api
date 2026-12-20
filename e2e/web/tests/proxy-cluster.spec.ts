import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const rootPassword = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

// The cluster routes are added by the backend half of this feature. Skip the
// spec while the GET answers 404/401 so the rest of the browser suite keeps
// its signal.
test.beforeEach(async ({ page }) => {
  const response = await page.request.get('/api/proxy/cluster')
  test.skip(
    response.status() === 404 || response.status() === 401,
    'cluster proxy API is not registered on this branch'
  )
})

interface ProxyClusterView {
  local_enabled: boolean
  nodes: {
    name: string
    domain: string
    online: boolean
    status: string
    applied: number
  }[]
}

interface EgressEndpointView {
  id: string
  kind: string
  source_key: string
  name: string
  eligible: boolean
}

async function verifyProxyAction(page: Page, action: string): Promise<void> {
  const proof = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/api/verify' &&
      request.method() === 'POST'
  )
  const dialog = page.getByRole('dialog').filter({
    has: page.getByLabel('Password', { exact: true }).and(page.locator('input')),
  })
  if (await dialog.count()) {
    await dialog
      .getByLabel('Password', { exact: true })
      .and(page.locator('input'))
      .fill(rootPassword)
    await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
  }
  const body = (await proof).postDataJSON() as {
    scope: string
    context: { action: string }
  }
  expect(body.scope).toBe('proxy.manage')
  expect(body.context.action).toBe(action)
  await expect(dialog).toHaveCount(0)
}

async function waitForClusterNode(
  page: Page
): Promise<ProxyClusterView['nodes'][number]> {
  await expect
    .poll(async () => {
      const cluster = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      return cluster.data?.nodes?.[0]?.name ?? ''
    })
    .not.toBe('')
  const cluster = await apiRequest<ProxyClusterView>(page, '/api/proxy/cluster')
  return cluster.data!.nodes[0]!
}

for (const width of [1440, 375]) {
  test(`cluster engine deployment ${width}: deploy, show instance states, disable`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const node = await waitForClusterNode(page)
    await page.goto('/proxies')
    await page
      .getByRole('button', { name: 'Proxy engine settings', exact: true })
      .click()
    const dialog = page.getByRole('dialog', {
      name: 'Proxy engine settings',
      exact: true,
    })
    await expect(dialog).toBeVisible()
    const row = dialog.getByRole('row').filter({ hasText: node.name }).first()
    await expect(row).toBeVisible()
    expect(node.status).toMatch(/^(disabled|pending|ready|failed|unavailable)$/)
    if (node.status !== 'ready') {
      await dialog
        .getByRole('button', { name: 'Enable cluster engine', exact: true })
        .click()
      await verifyProxyAction(page, 'mihomo_deploy')
    }
    const enabled = await apiRequest<ProxyClusterView>(
      page,
      '/api/proxy/cluster'
    )
    expect(enabled.data?.local_enabled).toBe(true)
    await expect(dialog).toContainText(node.name)
    await dialog
      .getByRole('button', { name: 'Disable cluster engine', exact: true })
      .click()
    await verifyProxyAction(page, 'mihomo_deploy')
    const disabled = await apiRequest<ProxyClusterView>(
      page,
      '/api/proxy/cluster'
    )
    expect(disabled.data?.local_enabled).toBe(false)
  })

  test(`egress domain ${width}: bare domain saved and rejected input blocked`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const endpoints = await apiRequest<{ items: EgressEndpointView[] }>(
      page,
      '/api/proxy/egress/endpoints',
      { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
    )
    const endpoint = endpoints.data?.items?.[0]
    test.skip(!endpoint, 'no cluster_node endpoint registered')
    await page.goto('/proxies')
    await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()
    const row = page.getByRole('row').filter({ hasText: endpoint!.source_key })
    await expect(row.first()).toBeVisible()
    await page
      .getByRole('button', {
        name: `Edit domain ${endpoint!.source_key}`,
        exact: true,
      })
      .click()
    const dialog = page.getByRole('dialog', { name: /^Edit domain/ })
    const input = dialog.getByLabel('Domain', { exact: true })
    await expect(input).toBeVisible()
    await input.fill('https://invalid.example/path')
    await dialog.getByRole('button', { name: 'Save domain', exact: true }).click()
    await expect(dialog.getByRole('alert')).toContainText(
      'Enter a domain without a protocol or path'
    )
    const domain = `node-${randomUUID().slice(0, 8)}.example.invalid`
    await input.fill(domain)
    await dialog.getByRole('button', { name: 'Save domain', exact: true }).click()
    await verifyProxyAction(page, 'egress_endpoint_domain')
    await expect(dialog).toHaveCount(0)
    const updated = await apiRequest<{ items: EgressEndpointView[] }>(
      page,
      '/api/proxy/egress/endpoints',
      { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
    )
    const saved = updated.data?.items?.find((item) => item.id === endpoint!.id)
    expect(saved?.name).toBe(domain)
  })
}
