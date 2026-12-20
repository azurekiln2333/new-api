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
      const row = dialog.getByRole('row').filter({ hasText: node.name }).first()
      await expect(row).toBeVisible()
      expect(node.status).toMatch(/^(disabled|pending|ready|failed|unavailable)$/)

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
      await expect(
        dialog.getByRole('button', { name: 'Disable cluster engine', exact: true })
      ).toBeVisible()

      const enabled = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      expect(enabled.data?.local_enabled).toBe(true)
      await expect(dialog).toContainText(node.name)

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
    const endpointId = Number(endpoint!.id)

    try {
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
      const saveProof = watchVerifyRequest(page)
      const saveResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            `/api/proxy/egress/endpoints/${endpoint!.id}/domain` &&
          response.request().method() === 'PUT'
      )
      await dialog.getByRole('button', { name: 'Save domain', exact: true }).click()
      await verifyProxyAction(page, saveProof, 'egress_endpoint_domain', true)
      expect((await saveResponse).ok()).toBe(true)
      await expect(dialog).toHaveCount(0)
      const updated = await apiRequest<{ items: EgressEndpointView[] }>(
        page,
        '/api/proxy/egress/endpoints',
        { params: { p: 1, page_size: 100, kind: 'cluster_node' } }
      )
      const saved = updated.data?.items?.find((item) => item.id === endpoint!.id)
      expect(saved?.relay_url).toBe(`https://${domain}`)
      const cluster = await apiRequest<ProxyClusterView>(
        page,
        '/api/proxy/cluster'
      )
      const savedNode = cluster.data?.nodes?.find(
        (item) => item.name === endpoint!.source_key
      )
      expect(savedNode?.domain).toBe(domain)
    } finally {
      const proof = await securityProof(page, 'egress_endpoint_domain', [
        endpointId,
      ])
      await apiRequest(
        page,
        `/api/proxy/egress/endpoints/${endpoint!.id}/domain`,
        {
          method: 'PUT',
          headers: { 'X-Security-Proof': proof },
          data: { domain: '' },
        }
      )
    }
  })
}
