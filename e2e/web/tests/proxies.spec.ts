import { expect, test, type Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

async function verifyProxyAction(
  page: Page,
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
      .fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
    await expect(
      dialog.getByRole('button', { name: 'Verify', exact: true })
    ).toBeEnabled()
    await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
    await expect(dialog).toHaveCount(0)
    return
  }
  // Session reuse returns a fresh per-action proof without another password.
  await expect(dialog).toHaveCount(0)
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`proxy management ${width} ${theme}: real CRUD, write-only secrets, Clash and optional sidecar`, async ({ page }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await page.goto('/proxies')
      await expect(page.getByRole('heading', { name: 'Proxies', exact: true })).toBeVisible()
      const name = `synthetic-proxy-${width}-${theme}`
      const receivedProofs: { action: string; proof: string }[] = []
      let editId = 0
      let proxyCreateId = 0
      page.on('request', (request) => {
        const url = new URL(request.url())
        if (!url.pathname.startsWith('/api/proxy')) return
        const proof = request.headers()['x-security-proof']
        if (!proof) return
        const method = request.method()
        if (method === 'POST' && url.pathname === '/api/proxy/') {
          receivedProofs.push({ action: 'POST /api/proxy/', proof })
        } else if (method === 'PUT' && /^\/api\/proxy\/\d+$/.test(url.pathname)) {
          receivedProofs.push({ action: 'PUT /api/proxy/:id', proof })
        } else if (method === 'DELETE' && /^\/api\/proxy\/\d+$/.test(url.pathname)) {
          receivedProofs.push({ action: 'DELETE /api/proxy/:id', proof })
        } else if (method === 'POST' && url.pathname === '/api/proxy/subscriptions/import') {
          receivedProofs.push({ action: 'POST /api/proxy/subscriptions/import', proof })
        }
      })
      page.on('response', (response) => {
        if (response.url().endsWith('/api/proxy/') && response.request().method() === 'POST' && response.ok()) {
          void response.json().then((body: { data?: { id?: number } }) => {
            if (body.data?.id) proxyCreateId = body.data.id
          })
        }
      })
      await page.getByRole('button', { name: 'Create proxy', exact: true }).click()
      const editor = page.getByRole('dialog', { name: 'Create proxy', exact: true })
      await editor.getByLabel('Name', { exact: true }).fill(name)
      await editor.getByLabel('Host', { exact: true }).fill('proxy.invalid')
      await editor.getByLabel('Port', { exact: true }).fill('8080')
      await editor.getByLabel('Proxy username', { exact: true }).fill('synthetic-e2e-user')
      await editor.getByLabel('Proxy password', { exact: true }).fill('synthetic-e2e-password')
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/proxy/' &&
          response.request().method() === 'POST'
      )
      await editor.getByRole('button', { name: 'Save changes', exact: true }).click()
      await verifyProxyAction(page, true)
      const createdResponse = await created
      expect(createdResponse.ok()).toBe(true)
      const createdBody = (await createdResponse.json()) as { data: { id: number } }
      editId = createdBody.data.id
      expect(editId).toBeGreaterThan(0)
      expect(proxyCreateId).toBe(editId)
      await expect(editor).toHaveCount(0)
      await page.reload()
      await expect(page.getByText(name, { exact: true })).toBeVisible()
      await page.getByRole('button', { name: `Details ${name}`, exact: true }).click()
      const detail = page.getByRole('dialog', { name: 'Proxy details', exact: true })
      await expect(detail.getByText('proxy.invalid:8080', { exact: true })).toBeVisible()
      await expect(detail).not.toContainText('synthetic-e2e-user')
      await expect(detail).not.toContainText('synthetic-e2e-password')
      await page.keyboard.press('Escape')
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      const edit = page.getByRole('dialog', { name: 'Edit proxy', exact: true })
      await expect(edit.getByLabel('Proxy username')).toHaveValue('')
      await expect(edit.getByLabel('Proxy password')).toHaveValue('')
      await edit.getByLabel('Name', { exact: true }).fill(`${name}-edited`)
      const updated = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}` &&
          response.request().method() === 'PUT'
      )
      await edit.getByRole('button', { name: 'Save changes', exact: true }).click()
      await verifyProxyAction(page, false)
      expect((await updated).ok()).toBe(true)
      await expect(edit).toHaveCount(0)
      await page.reload()
      await expect(page.getByText(`${name}-edited`, { exact: true })).toBeVisible()
      await page.getByRole('button', { name: `Delete ${name}-edited`, exact: true }).click()
      const removed = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}` &&
          response.request().method() === 'DELETE'
      )
      await page.getByRole('alertdialog').getByRole('button', { name: 'Delete', exact: true }).click()
      await verifyProxyAction(page, false)
      expect((await removed).ok()).toBe(true)
      await expect(page.getByText(`${name}-edited`, { exact: true })).toHaveCount(0)

      await page.getByRole('tab', { name: 'Subscriptions', exact: true }).click()
      await expect(page.getByText('mihomo is not enabled', { exact: true })).toBeVisible()
      await page.getByRole('button', { name: 'Import Clash subscription', exact: true }).click()
      const importer = page.getByRole('dialog', { name: 'Import Clash subscription', exact: true })
      const subscriptionName = `synthetic-clash-${width}-${theme}`
      await importer.getByLabel('Name', { exact: true }).fill(subscriptionName)
      await importer.getByLabel('Clash file', { exact: true }).setInputFiles({
        name: 'synthetic.yaml', mimeType: 'application/yaml',
        buffer: Buffer.from('proxies:\n  - {name: Synthetic SS, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}\nproxy-groups:\n  - {name: Synthetic group, type: select, proxies: [Synthetic SS]}\n'),
      })
      const imported = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/proxy/subscriptions/import' &&
          response.request().method() === 'POST'
      )
      await importer.getByRole('button', { name: 'Import', exact: true }).click()
      await verifyProxyAction(page, false)
      expect((await imported).ok()).toBe(true)
      await expect(importer).toHaveCount(0)
      expect(receivedProofs.map((item) => item.action)).toEqual([
        'POST /api/proxy/',
        'PUT /api/proxy/:id',
        'DELETE /api/proxy/:id',
        'POST /api/proxy/subscriptions/import',
      ])
      expect(receivedProofs.every((item) => item.proof.length > 0)).toBe(true)
      expect(new Set(receivedProofs.map((item) => item.proof)).size).toBe(4)
      await page.reload()
      await page.getByRole('tab', { name: 'Subscriptions', exact: true }).click()
      await page.getByRole('button', { name: `View nodes ${subscriptionName}`, exact: true }).click()
      await expect(page.getByText('Synthetic SS', { exact: true })).toBeVisible()
      await expect(page.getByRole('button', { name: 'Enable Synthetic SS', exact: true })).toBeDisabled()
      await expect(page.locator('body')).not.toContainText('synthetic-node-only')
      await page.getByRole('button', { name: 'mihomo settings', exact: true }).click()
      const settings = page.getByRole('dialog', { name: 'mihomo settings', exact: true })
      await expect(settings.getByLabel('Controller URL', { exact: true })).toHaveValue('')
      await expect(settings.getByLabel('Controller secret', { exact: true })).toHaveValue('')
      await expect(settings.getByText('Keep mihomo unconfigured to manage ordinary proxies without a sidecar.')).toBeVisible()
      await expect(settings.getByRole('button', { name: 'Synchronize mihomo', exact: true })).toBeDisabled()
    })
  }
}
