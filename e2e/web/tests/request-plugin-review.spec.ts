import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type Instance = {
  id: string
  name: string
  plugin: string
  enabled: boolean
  global: boolean
  groups: string[]
  models: string[]
  config: Record<string, unknown>
}

// A trace includes HTTP bodies even when PasswordInput masks its value.
// This whole file, including login and saves, emits no credential artifacts.
test.use({ trace: 'off', video: 'off', screenshot: 'off' })

for (const width of [1440, 375]) {
  test(`site-model review selects a site key by ID and reports its deletion at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const initial = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
    const name = `Site review fixture ${width}`
    const tokenName = `review-${width}-${Date.now()}`
    let tokenID: number | undefined
    let created = false
    const verificationRequests: string[] = []
    page.on('request', (request) => {
      if (new URL(request.url()).pathname.startsWith('/api/verify')) verificationRequests.push(request.url())
    })
    try {
      await apiRequest(page, '/api/token/', {
        method: 'POST',
        data: { name: tokenName, expired_time: -1, unlimited_quota: true, group: 'default' },
      })
      const options = await apiRequest<{ items: { id: number; name: string }[] }>(page, '/api/request_plugin/review_tokens')
      const token = options.data?.items.find((item) => item.name === tokenName)
      if (!token) throw new Error('Missing review token option')
      tokenID = token.id
      expect(Object.keys(token).sort()).toEqual(['id', 'name'])
      await page.goto('/request-processing')
      await page.getByRole('button', { name: 'Add', exact: true }).click()
      await page.getByRole('dialog', { name: 'Add request processing' })
        .getByRole('button', { name: /Request filter/ }).click()
      // Renaming changes the dialog's accessible name on each keystroke.
      const editor = page.getByRole('dialog')
      await expect(editor).toHaveAccessibleName(/Request filter/)
      await editor.getByRole('button', { name: 'Rename', exact: true }).click()
      await editor.getByRole('textbox', { name: 'Name', exact: true }).fill(name)
      await editor.getByRole('textbox', { name: 'Name', exact: true }).press('Enter')
      await editor.getByRole('switch', { name: 'Enabled', exact: true }).click()
      await editor.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
      await expect(editor.getByText('Selected request text is sent to the review model upstream provider.', { exact: true })).toBeVisible()
      const key = editor.getByLabel('Review API key', { exact: true })
      await key.click()
      await page.getByRole('option', { name: new RegExp(tokenName) }).click()
      await editor.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      created = true
      await expect(page.getByRole('button', { name: `Edit ${name}`, exact: true })).toBeVisible()

      const saved = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
      const selected = saved.data?.instances.find((item) => item.name === name)
      if (!selected) throw new Error('The review instance must survive the real settings save')
      expect(selected.config.reviewTokenId).toBe(tokenID)
      expect(selected.config).not.toHaveProperty('reviewApiKey')
      expect(selected).not.toHaveProperty('review_key_configured')
      expect(Object.hasOwn(selected.config, '_review_secret')).toBe(false)
      expect(selected.enabled).toBe(false)

      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      const reopened = page.getByRole('dialog', { name: new RegExp(name) })
      await expect(reopened.getByLabel('Review API key', { exact: true })).toContainText(tokenName)
      await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
      if (width === 1440) {
        for (let index = 0; index < 30; index++) {
          await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
          await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
          const savedRow = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/request_plugin/instances' && response.request().method() === 'PUT')
          await reopened.getByRole('button', { name: 'Save', exact: true }).click()
          const response = await savedRow
          expect(response.status()).toBe(200)
          expect((await response.json()).success).toBe(true)
          await expect(page.getByRole('dialog')).toHaveCount(0)
        }
      }
      await apiRequest(page, `/api/token/${tokenID}`, { method: 'DELETE' })
      tokenID = undefined
      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await expect(reopened.getByText('Review API key unavailable. Select another API key.')).toBeVisible()
      await expect.poll(() => reopened.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
      expect(verificationRequests).toEqual([])
    } finally {
      if (tokenID) await apiRequest(page, `/api/token/${tokenID}`, { method: 'DELETE' })
      const current = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
      const fixture = current.data?.instances.find((item) => item.name === name)
      if (created || fixture) {
        await apiRequest(page, '/api/request_plugin/instances', {
          method: 'PUT', data: { instances: initial.data?.instances ?? [] },
        })
      }
    }
  })
}
