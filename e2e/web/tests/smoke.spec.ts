import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('root can sign in and load the authenticated dashboard', async ({ page }) => {
  await loginAsRoot(page)

  const self = await apiRequest<{ id: number; username: string }>(page, '/api/user/self')
  expect(self.data?.username).toBe('root')
  expect(self.data?.id).toBeGreaterThan(0)

  await expect(page).toHaveURL(/\/dashboard(?:[/?#]|$)/)
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
})

test('root can open the users management route', async ({ page }) => {
  await loginAsRoot(page)
  await page.goto('/users')

  await expect(page).toHaveURL(/\/users(?:[/?#]|$)/)
  await expect(page.getByText('Users', { exact: true }).first()).toBeVisible()
})
