import { expect, test, type Page, type Response } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

const PERSONAL_PASSWORD = 'E2e-Dashboard-User-Passw0rd!'
const SELF_ENDPOINTS = ['/api/data/self', '/api/data/flow/self']

async function createOrdinaryUser(page: Page, username: string): Promise<void> {
  await apiRequest(page, '/api/user/', {
    method: 'POST',
    data: { username, password: PERSONAL_PASSWORD },
  })
}

test.describe('ordinary user dashboard and theme switch', () => {
  test.setTimeout(180_000)

  for (const width of [1440, 390]) {
    test(`ordinary user opens personal dashboard and switches theme at ${width}px`, async ({
      page,
    }) => {
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const options = await apiRequest<{ key: string; value: string }[]>(
        page,
        '/api/option/'
      )
      const originalTheme =
        options.data?.find((item) => item.key === 'ThemeSettings')?.value ?? ''
      await apiRequest(page, '/api/option/', {
        method: 'PUT',
        data: {
          key: 'ThemeSettings',
          value: JSON.stringify({
            mode: 'light',
            preset: 'ocean-breeze',
            radius: 'md',
          }),
        },
      })
      const username = `dash-user-${width}`
      await createOrdinaryUser(page, username)
      await apiRequest(page, '/api/user/auth/logout', { method: 'POST' })

      const userPage = await page.context().newPage()
      await userPage.setViewportSize({ width, height: 1000 })
      try {
        await loginAs(userPage, username, PERSONAL_PASSWORD)
        const responses = new Map<string, Response[]>()
        userPage.on('response', (response) => {
          const pathname = new URL(response.url()).pathname
          if (SELF_ENDPOINTS.includes(pathname)) {
            const list = responses.get(pathname) ?? []
            list.push(response)
            responses.set(pathname, list)
          }
        })

        for (const route of ['/dashboard/overview', '/dashboard/models']) {
          await userPage.goto(route)
          await expect(
            userPage.getByText('Unauthorized, insufficient privileges')
          ).toHaveCount(0)
          for (const endpoint of SELF_ENDPOINTS) {
            await expect
              .poll(() => (responses.get(endpoint) ?? []).length)
              .toBeGreaterThan(0)
          }
        }
        for (const endpoint of SELF_ENDPOINTS) {
          const list = responses.get(endpoint) ?? []
          expect(list.length, endpoint).toBeGreaterThan(0)
          for (const response of list) {
            expect(
              response.ok(),
              `${endpoint} returned ${response.status()}`
            ).toBe(true)
            const body = (await response.json()) as { success: boolean }
            expect(body.success).toBe(true)
          }
        }

        // The same ThemeSwitch is available to every signed-in user (no role gate).
        const themeButton = userPage.getByRole('button', {
          name: 'Toggle theme',
        })
        await expect(themeButton).toBeVisible()
        const bounds = await themeButton.boundingBox()
        expect(bounds).not.toBeNull()
        if (!bounds) throw new Error('Theme switch has no bounding box')
        expect(bounds.x).toBeGreaterThanOrEqual(0)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width)
        await expect(userPage.locator('html')).toHaveClass(/\blight\b/)
        await themeButton.click()
        await userPage
          .getByRole('menuitem', { name: 'Dark', exact: true })
          .click()
        await expect(userPage.locator('html')).toHaveClass(/\bdark\b/)
        await userPage.reload()
        await expect(userPage.locator('html')).toHaveClass(/\bdark\b/)
      } finally {
        await userPage.close()
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'ThemeSettings', value: originalTheme },
        })
      }
    })
  }
})
