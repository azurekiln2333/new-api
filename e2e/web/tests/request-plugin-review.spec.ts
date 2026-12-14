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
  review_key_configured?: boolean
}

// A trace includes HTTP bodies even when PasswordInput masks its value.
// This whole file, including login and saves, emits no credential artifacts.
test.use({ trace: 'off', video: 'off', screenshot: 'off' })

for (const width of [1440, 375]) {
  test(`site-model review key saves write-only, survives blank editing and clears explicitly at ${width}px`, async ({ page }) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const verificationRequests: string[] = []
    page.on('request', (request) => {
      if (new URL(request.url()).pathname.startsWith('/api/verify')) verificationRequests.push(request.url())
    })
    const initial = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
    const name = `Site review fixture ${width}`
    let created = false
    try {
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
      await expect(key).toHaveAttribute('type', 'password')
      await key.fill('sk-SyntheticBrowserReviewFixtureOnly1234567890')
      await editor.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      created = true
      await expect(page.getByRole('button', { name: `Edit ${name}`, exact: true })).toBeVisible()

      const saved = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
      const selected = saved.data?.instances.find((item) => item.name === name)
      if (!selected) throw new Error('The review instance must survive the real settings save')
      expect(selected.review_key_configured).toBe(true)
      expect(selected.config.reviewApiKey === '').toBe(true)
      expect(Object.hasOwn(selected.config, '_review_secret')).toBe(false)
      expect(selected.enabled).toBe(false)

      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      const reopened = page.getByRole('dialog', { name: new RegExp(name) })
      await expect(reopened.getByLabel('Review API key', { exact: true })).toHaveValue('')
      await expect(reopened.getByText('Review key configured', { exact: true })).toBeVisible()
      await reopened.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await expect(reopened.getByText('Review key configured', { exact: true })).toBeVisible()
      await expect(reopened.getByLabel('Review API key', { exact: true })).toHaveValue('')
      await reopened.getByRole('button', { name: 'Clear review key', exact: true }).click()
      await expect(reopened.getByText('Review key will be cleared when saved', { exact: true })).toBeVisible()
      await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await expect(reopened.getByText('Review key configured', { exact: true })).toBeVisible()
      await reopened.getByRole('button', { name: 'Clear review key', exact: true }).click()
      await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
      await reopened.getByRole('button', { name: 'Save', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await expect(reopened.getByText('Review key configured', { exact: true })).toHaveCount(0)
      await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
      await expect(reopened.getByLabel('Review API key', { exact: true })).toHaveValue('')
      await expect.poll(() => reopened.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
      if (width === 1440) {
        for (let index = 0; index < 30; index++) {
          await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
          await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
          if (await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).isChecked()) {
            await reopened.getByLabel('Review API key', { exact: true }).fill('sk-SyntheticBrowserReviewFixtureOnly1234567890')
          }
          const saved = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/request_plugin/instances' && response.request().method() === 'PUT')
          await reopened.getByRole('button', { name: 'Save', exact: true }).click()
          const response = await saved
          expect(response.status()).toBe(200)
          expect((await response.json()).success).toBe(true)
          await expect(page.getByRole('dialog')).toHaveCount(0)
        }
      }
      expect(verificationRequests).toEqual([])
    } finally {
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
