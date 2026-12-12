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
// This whole file, including login and step-up, emits no credential artifacts.
test.use({ trace: 'off', video: 'off', screenshot: 'off' })

for (const width of [1440, 375]) {
  test(`site-model review key saves write-only, survives blank editing and clears explicitly at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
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
      const verification = page.getByRole('dialog', { name: 'Security verification', exact: true })
      const password = verification.getByLabel('Password', { exact: true }).and(verification.locator('input'))
      await expect(verification).toBeVisible()
      await password.fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
      await verification.getByRole('button', { name: 'Verify', exact: true }).click()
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
      await expect(verification).toBeVisible()
      await password.fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
      await verification.getByRole('button', { name: 'Verify', exact: true }).click()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await page.reload()
      await page.getByRole('button', { name: `Edit ${name}`, exact: true }).click()
      await expect(reopened.getByText('Review key configured', { exact: true })).toHaveCount(0)
      await reopened.getByRole('switch', { name: 'Review keyword hits with a site model', exact: true }).click()
      await expect(reopened.getByLabel('Review API key', { exact: true })).toHaveValue('')
      await expect.poll(() => reopened.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
      await reopened.getByRole('button', { name: 'Cancel', exact: true }).click()
    } finally {
      // Re-authenticate cleanup against the exact saved instance ID, using
      // the same public verification endpoint as the browser dialog.
      const current = await apiRequest<{ instances: Instance[] }>(page, '/api/request_plugin/instances')
      const fixture = current.data?.instances.find((item) => item.name === name)
      let proof: string | undefined
      if (fixture?.review_key_configured) {
        const authorization = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST',
          data: {
            method: 'password', scope: 'request_plugin.review.update', context: { instance_ids: [fixture.id] },
            password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
          },
        })
        proof = authorization.data?.proof_token
        if (!proof) throw new Error('Cleanup requires an authorized review-key removal')
      }
      if (created || fixture) {
        await apiRequest(page, '/api/request_plugin/instances', {
          method: 'PUT', data: { instances: initial.data?.instances ?? [] },
          headers: proof ? { 'X-Security-Proof': proof } : undefined,
        })
      }
    }
  })
}
