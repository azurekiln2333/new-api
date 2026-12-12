import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

async function verifyCPAAction(page: Page): Promise<void> {
  const dialog = page.getByRole('dialog', { name: 'Security verification', exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('Password', { exact: true }).and(page.locator('input')).fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
  await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
  await expect(dialog).toHaveCount(0)
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`CPA source settings proof usage and lockout at ${width} in ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => localStorage.setItem('theme', mode), theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      let revision = 'synthetic-cpa-revision-1'
      let configured = true
      let stopped = false
      let lists = 0
      let usages = 0
      let saves = 0
      let probes = 0
      let lastUpdate: Record<string, unknown> = {}
      const credential = { auth_index: 'synthetic-cpa-claude', name: 'Synthetic CPA Claude', provider: 'claude', status: 'active', disabled: false, unavailable: false, plan_type: 'pro', last_refresh: '2030-01-02T03:04:05Z', quota: { signals: {} }, success: 0, failed: 0 }
      // Only the external CPA source is mocked. Browser login and the scoped
      // one-use verification dialogs run through the actual application.
      await page.route('**/api/cpa/**', async (route) => {
        const request = route.request()
        const path = new URL(request.url()).pathname
        const current = () => ({ base_url: 'https://synthetic-cpa.invalid', key_configured: configured, auth_failed_at: stopped ? 100 : 0, revision })
        if (path === '/api/cpa/settings' && request.method() === 'GET') {
          await route.fulfill({ json: { success: true, data: current() } })
        } else if (path === '/api/cpa/settings' && request.method() === 'PUT') {
          expect(request.headers()['x-security-proof']).toBeTruthy()
          lastUpdate = request.postDataJSON() as Record<string, unknown>
          expect(lastUpdate.revision).toBe(revision)
          configured = lastUpdate.clear_key !== true
          revision = `synthetic-cpa-revision-${++saves + 1}`
          await route.fulfill({ json: { success: true, data: current() } })
        } else if (path === '/api/cpa/credentials') {
          lists++
          await route.fulfill({ json: { success: true, data: { items: [credential], fetched_at: 100 } } })
        } else if (path.endsWith('/usage')) {
          usages++
          if (stopped) await route.fulfill({ status: 503, json: { success: false, code: 'CPA_OUTCOME_UNKNOWN', error_class: 'uncertain', message: 'Please try again later.' } })
          else await route.fulfill({ json: { success: true, data: { auth_index: credential.auth_index, usage: { fetched_at: 101, five_hour: { utilization: 0, resets_at: '2030-01-02T03:04:05Z' }, seven_day: { utilization: 73 } } } } })
        } else if (path === '/api/cpa/test') {
          expect(request.headers()['x-security-proof']).toBeTruthy()
          expect(request.postDataJSON()).toEqual({ revision })
          probes++
          stopped = false
          await route.fulfill({ json: { success: true, data: { items: [credential], fetched_at: 102 } } })
        } else await route.abort()
      })
      await page.goto('/accounts')
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      const row = page.getByRole(width === 375 ? 'group' : 'row', { name: /Synthetic CPA Claude/ })
      await expect(row).toBeVisible()
      await expect(row.getByText('Usage has not been fetched', { exact: true })).toBeVisible()
      await expect(page.getByRole('button', { name: 'Create account', exact: true })).toHaveCount(0)
      await row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true }).click()
      await expect(row.getByRole('progressbar', { name: '5h', exact: true })).toHaveAttribute('aria-valuenow', '0')
      await expect(row.getByText('0%', { exact: true })).toBeVisible()
      await expect(row.getByRole('progressbar', { name: '7d Opus', exact: true })).toHaveCount(0)
      await page.getByRole('button', { name: 'CPA settings', exact: true }).click()
      let settings = page.getByRole('dialog', { name: 'CPA settings', exact: true })
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveValue('')
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveAttribute('placeholder', 'Configured')
      await settings.getByLabel('Management key', { exact: true }).fill('synthetic-cpa-ui-replacement')
      await settings.getByRole('button', { name: 'Save changes', exact: true }).click()
      await verifyCPAAction(page)
      await expect(settings).toHaveCount(0)
      expect(saves).toBe(1)
      expect(lastUpdate.management_key).toBe('synthetic-cpa-ui-replacement')
      await page.getByRole('button', { name: 'CPA settings', exact: true }).click()
      settings = page.getByRole('dialog', { name: 'CPA settings', exact: true })
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveValue('')
      await settings.getByRole('button', { name: 'Cancel', exact: true }).click()
      stopped = true
      await row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('CPA request outcome is unknown. Test the connection to resume.')
      await expect(row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true })).toBeDisabled()
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeDisabled()
      const before = { lists, usages }
      await page.getByRole('tab', { name: 'new-api accounts', exact: true }).click()
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('CPA request outcome is unknown.')
      expect({ lists, usages }).toEqual(before)
      await page.getByRole('button', { name: 'Test CPA connection', exact: true }).click()
      await verifyCPAAction(page)
      await expect(page.getByRole('alert')).toHaveCount(0)
      expect(probes).toBe(1)
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeEnabled()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      expect(await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain('synthetic-cpa-ui-replacement')
    })
  }
}
