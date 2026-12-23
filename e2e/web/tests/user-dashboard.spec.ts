import { randomUUID } from 'node:crypto'

import { expect, test, type BrowserContext, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

const PERSONAL_PASSWORD = 'E2e-Dashboard-User-Passw0rd!'
const ROUTE_ENDPOINTS = [
  { route: '/dashboard/overview', endpoint: '/api/data/self' },
  { route: '/dashboard/models', endpoint: '/api/data/self' },
  { route: '/dashboard/flow', endpoint: '/api/data/flow/self' },
]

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
      browser,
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
      const username = `dash-${width}-${randomUUID().slice(0, 8)}`
      await createOrdinaryUser(page, username)

      const userContext: BrowserContext = await browser.newContext({
        baseURL: new URL(page.url()).origin,
        viewport: { width, height: 1000 },
      })
      const userPage = await userContext.newPage()
      try {
        await loginAs(userPage, username, PERSONAL_PASSWORD)

        for (const { route, endpoint } of ROUTE_ENDPOINTS) {
          const awaited = userPage.waitForResponse(
            (response) =>
              new URL(response.url()).pathname === endpoint &&
              response.request().method() === 'GET'
          )
          await userPage.goto(route)
          const response = await awaited
          expect(
            response.ok(),
            `${endpoint} on ${route} returned ${response.status()}`
          ).toBe(true)
          const body = (await response.json()) as { success: boolean }
          expect(body.success, `${endpoint} on ${route}`).toBe(true)
          await expect(
            userPage.getByText('Unauthorized, insufficient privileges')
          ).toHaveCount(0)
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
        await userContext.close()
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'ThemeSettings', value: originalTheme },
        })
      }
    })
  }
})
