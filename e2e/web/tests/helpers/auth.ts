import { expect } from '@playwright/test'
import type { Page, Response } from '@playwright/test'

const accessTokens = new WeakMap<Page, Promise<string>>()
const observedPages = new WeakSet<Page>()

async function readAccessToken(response: Response): Promise<string> {
  const body: unknown = await response.json()
  if (
    !response.ok() ||
    typeof body !== 'object' ||
    body === null ||
    !('success' in body) ||
    body.success !== true ||
    !('data' in body) ||
    typeof body.data !== 'object' ||
    body.data === null ||
    !('access_token' in body.data) ||
    typeof body.data.access_token !== 'string' ||
    body.data.access_token.length === 0
  ) {
    throw new Error('The browser did not receive an authenticated session')
  }
  return body.data.access_token
}

// Capture only sessions issued by the real browser authentication flow. Keep
// credentials in this test worker, never in a storage-state file or report.
export async function sessionHeaders(page: Page): Promise<Record<string, string>> {
  const token = accessTokens.get(page)
  if (!token) {
    throw new Error('Call loginAsRoot(page) or loginAs(page, ...) before API seeding')
  }
  return { Authorization: `Bearer ${await token}` }
}

export async function loginAs(
  page: Page,
  username: string,
  password: string
): Promise<void> {
  if (!observedPages.has(page)) {
    observedPages.add(page)
    page.on('response', (response) => {
      const url = new URL(response.url())
      if (
        url.origin !== new URL(page.url()).origin ||
        response.request().method() !== 'POST'
      ) {
        return
      }
      if (url.pathname === '/api/user/auth/refresh' && response.ok()) {
        const refreshed = readAccessToken(response)
        // Attach a handler immediately; the API caller still receives failures
        // when it awaits the original promise instead of using an old token.
        void refreshed.catch(() => undefined)
        accessTokens.set(page, refreshed)
      }
      if (url.pathname === '/api/user/auth/logout' && response.ok()) {
        accessTokens.delete(page)
      }
    })
  }

  await page.addInitScript(() => {
    window.localStorage.setItem('i18nextLng', 'en')
  })
  await page.goto('/sign-in')
  await page.getByRole('textbox', { name: 'Username or Email', exact: true }).fill(username)
  await page.getByLabel('Password', { exact: true }).fill(password)
  const loginResponse = page.waitForResponse((response) => {
    const url = new URL(response.url())
    return (
      url.origin === new URL(page.url()).origin &&
      url.pathname === '/api/user/login' &&
      response.request().method() === 'POST'
    )
  })
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  const token = readAccessToken(await loginResponse)
  accessTokens.set(page, token)
  await token
  await expect(page).toHaveURL(/\/dashboard(?:[/?#]|$)/)
  await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
}

export async function loginAsRoot(page: Page): Promise<void> {
  await loginAs(page, 'root', process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
}
