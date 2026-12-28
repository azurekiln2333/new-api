import { expect, test, type Page, type Request } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'
import {
  openEngineSettings,
  openSubscriptionImport,
  proxyTab,
} from './helpers/proxies'

/** Routine proxy changes are saved by the signed-in browser session alone. */
async function expectNoStepUp(page: Page): Promise<void> {
  await expect(
    page.getByRole('dialog', { name: 'Security verification', exact: true })
  ).toHaveCount(0)
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`proxy management ${width} ${theme}: real CRUD, write-only secrets, node subscription import and optional engine`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await page.goto('/proxies')
      await expect(
        page.getByRole('heading', { name: 'Proxy management', exact: true })
      ).toBeVisible()
      // A failed attempt leaves its imported subscription behind, so every
      // attempt uses its own names and the row selectors stay unambiguous.
      const attempt = test.info().retry
      const name = `synthetic-proxy-${width}-${theme}-r${attempt}`
      const stepUpRequests: string[] = []
      let editId = 0
      let proxyCreateId = 0
      page.on('request', (request) => {
        const path = new URL(request.url()).pathname
        if (
          path === '/api/verify' ||
          (path.startsWith('/api/proxy') &&
            request.headers()['x-security-proof'])
        ) {
          stepUpRequests.push(`${request.method()} ${path}`)
        }
      })
      page.on('response', (response) => {
        if (
          response.url().endsWith('/api/proxy/') &&
          response.request().method() === 'POST' &&
          response.ok()
        ) {
          void response.json().then((body: { data?: { id?: number } }) => {
            if (body.data?.id) proxyCreateId = body.data.id
          })
        }
      })
      // Without any proxy the empty list repeats the button of the header.
      await page
        .getByRole('button', { name: 'Create proxy', exact: true })
        .first()
        .click()
      const editor = page.getByRole('dialog', {
        name: 'Create proxy',
        exact: true,
      })
      await editor.getByLabel('Name', { exact: true }).fill(name)
      await editor.getByLabel('Host', { exact: true }).fill('proxy.invalid')
      await editor.getByLabel('Port', { exact: true }).fill('8080')
      await editor
        .getByLabel('Proxy username', { exact: true })
        .fill('synthetic-e2e-user')
      await editor
        .getByLabel('Proxy password', { exact: true })
        .fill('synthetic-e2e-password')
      const created = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/proxy/' &&
          response.request().method() === 'POST'
      )
      await editor
        .getByRole('button', { name: 'Save changes', exact: true })
        .click()
      await expectNoStepUp(page)
      const createdResponse = await created
      expect(createdResponse.ok()).toBe(true)
      const createdBody = (await createdResponse.json()) as {
        data: { id: number }
      }
      editId = createdBody.data.id
      expect(editId).toBeGreaterThan(0)
      expect(proxyCreateId).toBe(editId)
      await expect(editor).toHaveCount(0)
      await page.reload()
      await expect(page.getByText(name, { exact: true })).toBeVisible()
      await page
        .getByRole('button', { name: `Details ${name}`, exact: true })
        .click()
      const detail = page.getByRole('dialog', {
        name: 'Proxy details',
        exact: true,
      })
      await expect(
        detail.getByText('proxy.invalid:8080', { exact: true })
      ).toBeVisible()
      await expect(detail).not.toContainText('synthetic-e2e-user')
      await expect(detail).not.toContainText('synthetic-e2e-password')
      await page.keyboard.press('Escape')
      await page
        .getByRole('button', { name: `Edit ${name}`, exact: true })
        .click()
      const edit = page.getByRole('dialog', { name: 'Edit proxy', exact: true })
      await expect(edit.getByLabel('Proxy username')).toHaveValue('')
      await expect(edit.getByLabel('Proxy password')).toHaveValue('')
      await edit.getByLabel('Name', { exact: true }).fill(`${name}-edited`)
      const updated = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}` &&
          response.request().method() === 'PUT'
      )
      await edit
        .getByRole('button', { name: 'Save changes', exact: true })
        .click()
      await expectNoStepUp(page)
      expect((await updated).ok()).toBe(true)
      await expect(edit).toHaveCount(0)
      await page.reload()
      await expect(
        page.getByText(`${name}-edited`, { exact: true })
      ).toBeVisible()

      // The probe runs in place: the row button shows progress, then the row
      // shows the result. The fixture host does not exist, so the test fails
      // and the row says why and offers to run it again. Nothing opens a
      // dialog and nothing asks for a proof. It runs before the delete below
      // removes the row.
      const verificationRequests: string[] = []
      const onVerify = (request: Request): void => {
        if (new URL(request.url()).pathname === '/api/verify') {
          verificationRequests.push(request.url())
        }
      }
      page.on('request', onVerify)
      const testResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}/test` &&
          response.request().method() === 'POST'
      )
      await page
        .getByRole('button', { name: `Test ${name}-edited`, exact: true })
        .click()
      const testReply = await testResponse
      expect(testReply.status()).toBe(200)
      expect((await testReply.json()).data.success).toBe(false)
      await expect(
        page.getByRole('button', { name: `Retry ${name}-edited`, exact: true })
      ).toBeVisible()
      await expect(page.getByRole('dialog')).toHaveCount(0)

      // A quality check has many results, so it opens the details, where it is
      // already running. It goes on when they are closed.
      const qualityResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}/quality` &&
          response.request().method() === 'POST'
      )
      await page
        .getByRole('button', {
          name: `Check quality ${name}-edited`,
          exact: true,
        })
        .click()
      await expect(
        detail.getByRole('region', { name: 'Proxy quality', exact: true })
      ).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(detail).toHaveCount(0)
      expect((await qualityResponse).status()).not.toBe(403)
      await expectNoStepUp(page)
      page.off('request', onVerify)
      expect(verificationRequests).toHaveLength(0)

      await page
        .getByRole('button', {
          name: `Actions for ${name}-edited`,
          exact: true,
        })
        .click()
      await page
        .getByRole('menuitem', { name: `Delete ${name}-edited` })
        .click()
      const removed = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `/api/proxy/${editId}` &&
          response.request().method() === 'DELETE'
      )
      await page
        .getByRole('alertdialog')
        .getByRole('button', { name: 'Delete', exact: true })
        .click()
      await expectNoStepUp(page)
      expect((await removed).ok()).toBe(true)
      await expect(
        page.getByText(`${name}-edited`, { exact: true })
      ).toHaveCount(0)

      await proxyTab(page, 'Subscription nodes').click()
      // Fixed product copy of the import dialog: its fields, placeholders and
      // values. Subscriptions keep the names their owners entered, so user
      // rows are not part of this check.
      const importer = await openSubscriptionImport(page)
      const fixedCopy = [
        importer.getByText('Name', { exact: true }),
        importer.getByText('Subscription file', { exact: true }),
        importer.getByRole('button', { name: 'Next', exact: true }),
        importer.getByRole('button', { name: 'Cancel', exact: true }),
        importer.getByLabel('Name', { exact: true }),
        importer.getByLabel('Subscription file', { exact: true }),
      ]
      for (const item of fixedCopy) {
        await expect(item).not.toHaveText(/mihomo|clash/i)
      }
      // Fixed placeholder copy of both text inputs: the visible values must
      // not name the engine. The file input has no value to assert on.
      for (const input of await importer
        .locator('input:not([type="file"])')
        .all()) {
        const placeholder = (await input.getAttribute('placeholder')) ?? ''
        expect(placeholder).not.toMatch(/mihomo|clash/i)
        await expect(input).toHaveValue('')
      }
      const subscriptionName = `synthetic-sub-${width}-${theme}-r${attempt}`
      const nodeName = `Synthetic SS ${width} ${theme} r${attempt}`
      await importer.getByLabel('Name', { exact: true }).fill(subscriptionName)
      await importer
        .getByLabel('Subscription file', { exact: true })
        .setInputFiles({
          name: 'synthetic.yaml',
          mimeType: 'application/yaml',
          buffer: Buffer.from(
            `proxies:\n  - {name: ${nodeName}, type: ss, server: node.invalid, port: 443, cipher: aes-256-gcm, password: synthetic-node-only}\nproxy-groups:\n  - {name: Synthetic group, type: select, proxies: [${nodeName}]}\n`
          ),
        })
      // The second step names what will be created before anything is saved.
      await importer.getByRole('button', { name: 'Next', exact: true }).click()
      await expect(importer.getByText('1 nodes will be imported')).toBeVisible()
      // Without an engine the nodes cannot be enabled, so it is not offered.
      await expect(
        importer.getByRole('checkbox', {
          name: 'Enable all supported nodes after import',
        })
      ).not.toBeChecked()
      const imported = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/proxy/subscriptions/import' &&
          response.request().method() === 'POST'
      )
      await importer
        .getByRole('button', { name: 'Import', exact: true })
        .click()
      await expectNoStepUp(page)
      expect((await imported).ok()).toBe(true)
      await expect(importer).toHaveCount(0)
      expect(stepUpRequests).toEqual([])
      await page.reload()
      await proxyTab(page, 'Subscription nodes').click()
      // Use the names of the current attempt: a previous failed attempt may
      // have left an import behind and retries are the same test.
      await page
        .getByPlaceholder('Search nodes', { exact: true })
        .fill(nodeName)
      await expect(
        page.getByRole('button', { name: `Details ${nodeName}`, exact: true })
      ).toBeVisible()
      await expect(
        page.getByRole('switch', { name: `Enable ${nodeName}`, exact: true })
      ).toBeDisabled()
      await expect(page.locator('body')).not.toContainText(
        'synthetic-node-only'
      )
      const settings = await openEngineSettings(page)
      await settings
        .getByRole('tab', { name: 'External engine', exact: true })
        .click()
      await expect(
        settings.getByLabel('Controller URL', { exact: true })
      ).toHaveValue('')
      await expect(
        settings.getByLabel('Controller secret', { exact: true })
      ).toHaveValue('')
      await expect(
        settings.getByLabel('Listener host', { exact: true })
      ).toHaveValue('127.0.0.1')
      await expect(
        settings.getByLabel('Listener port base', { exact: true })
      ).toHaveValue('17890')
      await expect(
        settings.getByText(
          'Leave empty to manage ordinary proxies and cluster egress without an external engine.'
        )
      ).toBeVisible()
      await expect(
        settings.getByRole('button', { name: 'Sync nodes', exact: true })
      ).toBeDisabled()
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
