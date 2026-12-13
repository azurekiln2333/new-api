import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('Cloudflare rotation starts disabled and the root form never reloads a token', async ({ page }) => {
  await loginAsRoot(page)
  const { data } = await apiRequest<Record<string, unknown>>(
    page,
    '/api/system-info/cloudflare'
  )
  expect(data).toMatchObject({ enabled: false, token_configured: false })
  expect(data).not.toHaveProperty('token')
  await page.goto('/system-settings/operations/cloudflare')
  const token = page.getByLabel('Cloudflare API token', { exact: true })
  await expect(token).toHaveAttribute('type', 'password')
  await expect(page.getByRole('button', { name: 'Test connection', exact: true })).toBeVisible()
  await token.fill('unsaved-test-placeholder')
  await page.reload()
  await expect(token).toHaveValue('')
  await expect(page.getByText('Cloudflare Origin CA', { exact: true })).toBeVisible()
})
