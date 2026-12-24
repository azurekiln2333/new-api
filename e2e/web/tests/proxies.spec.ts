import { expect, test, type Page, type Request } from '@playwright/test'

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
    test(`proxy management ${width} ${theme}: real CRUD, write-only secrets, node subscription import and optional engine`, async ({ page }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await page.goto('/proxies')
      await expect(page.getByRole('heading', { name: 'Proxies', exact: true })).toBeVisible()
      // A failed attempt leaves its imported subscription behind, so every
      // attempt uses its own names and the row selectors stay unambiguous.
      const attempt = test.info().retry
      const name = `synthetic-proxy-${width}-${theme}-r${attempt}`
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

      // The probe runs in place: the row button shows progress, then the status
      // column shows the result or the failure reason. Nothing opens a dialog.
      // The fixture host is unreachable, so the probe itself may fail; what
      // matters is that the server answered the call instead of demanding a
      // proof. It runs before the delete below removes the row.
      const verificationRequests: string[] = []
      const onVerify = (request: Request): void => {
        if (new URL(request.url()).pathname === '/api/verify') {
          verificationRequests.push(request.url())
        }
      }
      page.on('request', onVerify)
      await page.getByRole('button', { name: `Test ${name}-edited`, exact: true }).click()
      const testResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}/test` &&
          response.request().method() === 'POST'
      )
      expect((await testResponse).status()).not.toBe(403)
      await expect(page.getByRole('dialog', { name: 'Security verification' })).toHaveCount(0)
      await expect(page.getByRole('dialog', { name: 'Test proxy', exact: true })).toHaveCount(0)
      await expect(page.getByText(/^Test passed: /).or(page.getByText(/^Test failed: /))).toBeVisible()
      await page.getByRole('button', { name: `Actions for ${name}-edited`, exact: true }).click()
      await page.getByRole('menuitem', { name: /Quality/ }).click()
      const quality = page.getByRole('dialog', { name: 'Proxy quality', exact: true })
      const qualityResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}/quality` &&
          response.request().method() === 'POST'
      )
      await quality.getByRole('button', { name: 'Run check', exact: true }).click()
      expect((await qualityResponse).status()).not.toBe(403)
      await expect(
        page.getByRole('dialog', { name: 'Security verification' })
      ).toHaveCount(0)
      await quality
        .locator('[data-slot="dialog-footer"]')
        .getByRole('button', { name: 'Close', exact: true })
        .click()
      page.off('request', onVerify)
      expect(verificationRequests).toHaveLength(0)

      await page.getByRole('button', { name: `Actions for ${name}-edited`, exact: true }).click()
      await page.getByRole('menuitem', { name: `Delete ${name}-edited` }).click()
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
      // Fixed product copy on the subscription panel: the import entry and
      // the import dialog's fields, placeholders and values. Node
      // subscriptions keep the names their owners entered, so user rows are
      // not part of this check.
      await expect(page.getByRole('button', { name: 'Import node subscription', exact: true })).toBeVisible()
      await page.getByRole('button', { name: 'Import node subscription', exact: true }).click()
      const importer = page.getByRole('dialog', { name: 'Import node subscription', exact: true })
      await expect(importer).toBeVisible()
      const fixedCopy = [
        importer.getByText('Name', { exact: true }),
        importer.getByText('Subscription file', { exact: true }),
        importer.getByRole('button', { name: 'Import', exact: true }),
        importer.getByRole('button', { name: 'Cancel', exact: true }),
        importer.getByLabel('Name', { exact: true }),
        importer.getByLabel('Subscription file', { exact: true }),
      ]
      for (const item of fixedCopy) {
        await expect(item).not.toHaveText(/mihomo|clash/i)
      }
      // Fixed placeholder copy of both text inputs: the visible values must
      // not name the engine. The file input has no value to assert on.
      for (const input of await importer.locator('input:not([type="file"])').all()) {
        const placeholder = (await input.getAttribute('placeholder')) ?? ''
        expect(placeholder).not.toMatch(/mihomo|clash/i)
        await expect(input).toHaveValue('')
      }
      const subscriptionName = `synthetic-sub-${width}-${theme}-r${attempt}`
      await importer.getByLabel('Name', { exact: true }).fill(subscriptionName)
      await importer.getByLabel('Subscription file', { exact: true }).setInputFiles({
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
      // Use the names of the current attempt: a previous failed attempt may
      // have left an import behind and retries are the same test.
      await page.getByRole('button', { name: `View nodes ${subscriptionName}`, exact: true }).click()
      await expect(page.getByText('Synthetic SS', { exact: true }).first()).toBeVisible()
      await expect(page.getByRole('button', { name: 'Enable Synthetic SS', exact: true }).first()).toBeDisabled()
      await expect(page.locator('body')).not.toContainText('synthetic-node-only')
      await page.getByRole('button', { name: 'Proxy engine settings', exact: true }).click()
      const settings = page.getByRole('dialog', { name: 'Proxy engine settings', exact: true })
      await expect(settings.getByLabel('Controller URL', { exact: true })).toHaveValue('')
      await expect(settings.getByLabel('Controller secret', { exact: true })).toHaveValue('')
      await expect(settings.getByLabel('Listener host', { exact: true })).toHaveValue('127.0.0.1')
      await expect(settings.getByLabel('Listener port base', { exact: true })).toHaveValue('17890')
      await expect(settings.getByText('Leave empty to manage ordinary proxies and cluster egress without an external engine.')).toBeVisible()
      await expect(settings.getByRole('button', { name: 'Sync nodes', exact: true })).toBeDisabled()
      // No visible value or placeholder in the dialog may name the engine.
      for (const input of await settings.locator('input').all()) {
        const value = await input.inputValue()
        const placeholder = (await input.getAttribute('placeholder')) ?? ''
        expect(value).not.toMatch(/mihomo|clash/i)
        expect(placeholder).not.toMatch(/mihomo|clash/i)
      }
      await expect(settings).not.toContainText(/mihomo|clash/i)
    })
  }
}
