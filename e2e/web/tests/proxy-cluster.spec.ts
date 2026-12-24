import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page, Request } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const rootPassword = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

interface ProxyClusterView {
  local_enabled: boolean
  nodes: {
    name: string
    domain: string
    online: boolean
    status: string
    applied: number
    phase?: string
    reason?: { code: string; exit?: number; node?: string; port?: number }
  }[]
}

interface EgressEndpointView {
  id: string
  kind: string
  source_key: string
  name: string
  eligible: boolean
  relay_url: string
}

async function securityProof(
  page: Page,
  action: string,
  ids: number[]
): Promise<string> {
  const response = await apiRequest<{ proof_token: string }>(
    page,
    '/api/verify',
    {
      method: 'POST',
      data: {
        method: 'password',
        password: rootPassword,
        scope: 'proxy.manage',
        context: { action, ids },
      },
    }
  )
  if (!response.data?.proof_token) {
    throw new Error(`Proxy management verification did not issue a proof for ${action}`)
  }
  return response.data.proof_token
}

function watchVerifyRequest(page: Page): Promise<Request> {
  return page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/api/verify' &&
      request.method() === 'POST'
  )
}

async function verifyProxyAction(
  page: Page,
  proofPromise: Promise<Request>,
  action: string,
  expectInteractive: boolean
): Promise<void> {
  const dialog = page.getByRole('dialog', {
    name: 'Security verification',
    exact: true,
  })
  if (expectInteractive) {
    await expect(dialog).toBeVisible()
    await dialog
      .getByLabel('Password', { exact: true })
      .and(page.locator('input'))
      .fill(rootPassword)
    await expect(
      dialog.getByRole('button', { name: 'Verify', exact: true })
    ).toBeEnabled()
    await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
    await expect(dialog).toHaveCount(0)
  } else {
    await expect(dialog).toHaveCount(0)
  }
  const body = (await proofPromise).postDataJSON() as {
    scope: string
    context: { action: string }
  }
  expect(body.scope).toBe('proxy.manage')
  expect(body.context.action).toBe(action)
}

async function waitForClusterNode(
  page: Page
): Promise<ProxyClusterView> {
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
  return cluster.data!
}

for (const width of [1440, 375]) {
  test(`cluster engine deployment ${width}: deploy, show instance states, disable`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const initialCluster = await waitForClusterNode(page)
    const node = initialCluster.nodes[0]!
    if (initialCluster.local_enabled) {
      const proof = await securityProof(page, 'mihomo_deploy', [])
      await apiRequest(page, '/api/proxy/cluster/mihomo', {
        method: 'PUT',
        headers: { 'X-Security-Proof': proof },
        data: { enabled: false },
      })
    }

    try {
      await page.goto('/proxies')
      await page
        .getByRole('button', { name: 'Proxy engine settings', exact: true })
        .click()
      const dialog = page.getByRole('dialog', {
        name: 'Proxy engine settings',
        exact: true,
      })
      await expect(dialog).toBeVisible()
      // Cluster engine is the default tab; the external controller form lives
      // behind the second tab.
      await expect(
        dialog.getByRole('tab', { name: 'Cluster engine', exact: true })
      ).toHaveAttribute('aria-selected', 'true')
      await expect(
        dialog.getByLabel('Controller URL', { exact: true })
      ).toHaveCount(0)
      const row = dialog.getByRole('row').filter({ hasText: node.name }).first()
      await expect(row).toBeVisible()
      expect(node.status).toMatch(
        /^(disabled|pending|ready|failed|unavailable|unresponsive)$/
      )

      // Closing and reopening the dialog must still show the deployment
      // progress: the dialog re-reads /api/proxy/cluster on open.
      await page
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await expect(dialog).toHaveCount(0)
      await page
        .getByRole('button', { name: 'Proxy engine settings', exact: true })
        .click()
      await expect(dialog).toBeVisible()
      await expect(
        dialog.getByRole('row').filter({ hasText: node.name }).first()
      ).toBeVisible()

      const enableProof = watchVerifyRequest(page)
      const enableResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/proxy/cluster/mihomo' &&
          response.request().method() === 'PUT'
      )
      await dialog
        .getByRole('button', { name: 'Enable cluster engine', exact: true })
        .click()
      await verifyProxyAction(
        page,
        enableProof,
        'mihomo_deploy',
        !initialCluster.local_enabled
      )
      expect((await enableResponse).ok()).toBe(true)
      // The PUT returns immediately; the button switches to the in-progress
      // label while the backend reconciles.
      await expect(
        dialog.getByRole('button', { name: /^(Disable|Enabling)/, exact: true })
      ).toBeVisible()

      const enabled = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      expect(enabled.data?.local_enabled).toBe(true)
      await expect(dialog).toContainText(node.name)
      // Every online instance settles on a terminal state within the poll
      // window; a failed one must name its reason rather than sit on Failed.
      await expect
        .poll(
          async () => {
            const cluster = await apiRequest<ProxyClusterView>(
              page,
              '/api/proxy/cluster'
            )
            return cluster.data?.nodes?.[0]?.status ?? ''
          },
          { timeout: 45_000 }
        )
        .toMatch(/^(ready|failed|unavailable|unresponsive)$/)
      if (node.status === 'failed') {
        await expect(row).not.toContainText('Failed')
      }

      // The subscriptions tab carries the same engine summary row with a
      // per-instance progress list.
      await dialog
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await page.getByRole('tab', { name: 'Subscriptions', exact: true }).click()
      await expect(
        page.getByRole('region', { name: 'Engine status', exact: true })
      ).toBeVisible()
      await expect(
        page.getByRole('button', { name: 'Engine settings', exact: true })
      ).toBeVisible()

      const disableProof = watchVerifyRequest(page)
      const disableResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/proxy/cluster/mihomo' &&
          response.request().method() === 'PUT'
      )
      await dialog
        .getByRole('button', { name: 'Disable cluster engine', exact: true })
        .click()
      await verifyProxyAction(page, disableProof, 'mihomo_deploy', false)
      expect((await disableResponse).ok()).toBe(true)
      await expect(
        dialog.getByRole('button', { name: 'Enable cluster engine', exact: true })
      ).toBeVisible()

      const disabled = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      expect(disabled.data?.local_enabled).toBe(false)
    } finally {
      const current = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      if (current.data?.local_enabled) {
        const proof = await securityProof(page, 'mihomo_deploy', [])
        await apiRequest(page, '/api/proxy/cluster/mihomo', {
          method: 'PUT',
          headers: { 'X-Security-Proof': proof },
          data: { enabled: false },
        })
      }
    }
  })

  test(`egress domain ${width}: inline edit saves without a step-up and rejects a scheme`, async ({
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

    try {
      await page.goto('/proxies')
      await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()
      const row = page
        .getByRole('row')
        .filter({ hasText: endpoint!.source_key })
        .first()
      await expect(row).toBeVisible()

      // Inline editing: the domain cell opens an input in place; no dialog.
      const openCell = async () => {
        await row
          .getByRole('button', {
            name: `Edit domain ${endpoint!.source_key}`,
            exact: true,
          })
          .or(row.getByRole('button', { name: 'Set domain', exact: true }))
          .first()
          .click()
        const input = row.getByLabel('Domain', { exact: true })
        await expect(input).toBeVisible()
        return input
      }
      let input = await openCell()
      await input.fill('https://invalid.example/path')
      await input.press('Enter')
      await expect(row.getByRole('alert')).toContainText(
        'Enter a domain without a protocol or path'
      )
      expect(
        page.getByRole('dialog', { name: 'Security verification' })
      ).toHaveCount(0)

      const domain = `node-${randomUUID().slice(0, 8)}.example.invalid`
      await input.fill(domain)
      // The save is authorized by the root browser session alone: watch for
      // the PUT but assert that no verification request or dialog appears.
      const verificationRequests: string[] = []
      const onRequest = (request: Request): void => {
        if (new URL(request.url()).pathname === '/api/verify') {
          verificationRequests.push(request.url())
        }
      }
      page.on('request', onRequest)
      const saveResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            `/api/proxy/egress/endpoints/${endpoint!.id}/domain` &&
          response.request().method() === 'PUT'
      )
      await input.press('Enter')
      expect((await saveResponse).ok()).toBe(true)
      page.off('request', onRequest)
      expect(verificationRequests).toHaveLength(0)
      await expect(
        page.getByRole('dialog', { name: 'Security verification' })
      ).toHaveCount(0)
      await expect(
        row.getByRole('button', {
          name: `Edit domain ${endpoint!.source_key}`,
          exact: true,
        })
      ).toContainText(domain)

      const updated = await apiRequest<{ items: EgressEndpointView[] }>(
        page,
        '/api/proxy/egress/endpoints',
        { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
      )
      const saved = updated.data?.items?.find(
        (item) => item.id === endpoint!.id
      )
      expect(saved?.relay_url).toBe(`https://${domain}`)
      const cluster = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      const savedNode = cluster.data?.nodes?.find(
        (item) => item.name === endpoint!.source_key
      )
      expect(savedNode?.domain).toBe(domain)

      // Clearing the domain is a valid edit and also needs no step-up.
      input = await openCell()
      await input.fill('')
      const clearResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            `/api/proxy/egress/endpoints/${endpoint!.id}/domain` &&
          response.request().method() === 'PUT'
      )
      await input.press('Enter')
      expect((await clearResponse).ok()).toBe(true)
      const cleared = await apiRequest<{ items: EgressEndpointView[] }>(
        page,
        '/api/proxy/egress/endpoints',
        { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
      )
      expect(
        cleared.data?.items?.find((item) => item.id === endpoint!.id)?.relay_url
      ).toBe('')
    } finally {
      await apiRequest(
        page,
        `/api/proxy/egress/endpoints/${endpoint!.id}/domain`,
        { method: 'PUT', data: { domain: '' } }
      )
    }
  })
}

test('egress tab: hidden failures remembered, auto refresh, narrow viewport stays in card', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 900 })
  await loginAsRoot(page)
  await page.goto('/proxies')
  await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()

  // 1) The default is the online filter, which hides failed nodes.
  const filter = page.locator('[data-slot="toggle-group"]').first()
  await expect(filter).toBeVisible()
  await expect(filter.getByRole('button', { name: /^All/ })).toBeVisible()
  await expect(
    page.getByRole('textbox', { name: 'Search egress nodes' })
  ).toBeVisible()

  // 2) The choice survives a reload through localStorage.
  await filter.getByRole('button', { name: /^All/ }).click()
  await expect(
    page
      .locator('[data-slot="toggle-group"]')
      .first()
      .getByRole('button', { name: /^All/ })
  ).toHaveAttribute('aria-pressed', 'true')
  await page.reload()
  await page.getByRole('tab', { name: 'IP / Egress', exact: true }).click()
  await expect(
    page
      .locator('[data-slot="toggle-group"]')
      .first()
      .getByRole('button', { name: /^All/ })
  ).toHaveAttribute('aria-pressed', 'true')
  await expect(
    page
      .getByLabel('Filter egress nodes by status')
      .getByRole('button', { name: /^Online/ })
  ).toHaveAttribute('aria-pressed', 'false')

  // 3) Visibility polling refetches the catalog in place every 10 seconds.
  const catalogRequests: string[] = []
  page.on('request', (request: Request) => {
    if (new URL(request.url()).pathname === '/api/proxy/egress/endpoints') {
      catalogRequests.push(request.url())
    }
  })
  const before = catalogRequests.length
  await expect
    .poll(() => catalogRequests.length, { timeout: 25_000 })
    .toBeGreaterThan(before)

  // 4) The 390px viewport never scrolls the page sideways: the wide table
  // scrolls inside its own card instead.
  const overflow = await page.evaluate(() => ({
    doc: document.documentElement.scrollWidth,
    view: document.documentElement.clientWidth,
    body: document.body.scrollWidth,
  }))
  expect(overflow.doc).toBeLessThanOrEqual(overflow.view)
  expect(overflow.body).toBeLessThanOrEqual(overflow.view)
})
