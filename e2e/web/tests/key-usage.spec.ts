import { expect, test } from '@playwright/test'
import type { Browser, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }

type TokenPage = {
  items: Array<{
    id: number
    name: string
    key: string
    remain_quota: number
    used_quota: number
    unlimited_quota: boolean
    expired_time: number
    status: number
  }>
}

const PUBLIC_OPTION = 'token_setting.public_usage_enabled'

async function setPublicUsage(page: Page, enabled: boolean) {
  await apiRequest(page, '/api/option/', {
    method: 'PUT',
    data: { key: PUBLIC_OPTION, value: enabled },
  })
}

async function readOption(page: Page, key: string) {
  const options = await apiRequest<SystemOption[]>(page, '/api/option/')
  return options.data?.find((option) => option.key === key)
}

/** Create a real key through the admitted token API and read its plaintext. */
async function createKey(page: Page, name: string): Promise<{
  id: number
  key: string
}> {
  await apiRequest(page, '/api/token/', {
    method: 'POST',
    data: {
      name,
      remain_quota: 500000,
      unlimited_quota: false,
      expired_time: -1,
      model_limits_enabled: false,
      allow_ips: '',
      group: '',
    },
  })
  const listed = await apiRequest<TokenPage>(page, '/api/token/', {
    params: { p: 1, size: 100 },
  })
  const created = listed.data?.items.find((token) => token.name === name)
  if (!created) throw new Error('The created Key is not in the token list')
  const revealed = await apiRequest<{ key: string }>(
    page,
    `/api/token/${created.id}/key`,
    { method: 'POST' }
  )
  if (!revealed.data?.key) throw new Error('The Key plaintext is unavailable')
  return { id: created.id, key: revealed.data.key }
}

/**
 * Open the public page in a context that never logged in.
 *
 * The lookup page must work with no dashboard session at all, so the test
 * never reuses the authenticated context that prepared the fixtures.
 */
async function openAnonymous(
  browser: Browser,
  path = '/key-usage'
): Promise<{ context: Awaited<ReturnType<Browser['newContext']>>; page: Page }> {
  const context = await browser.newContext({
    viewport: { width: 1440, height: 1000 },
    locale: 'en-US',
  })
  const page = await context.newPage()
  await page.goto(path)
  return { context, page }
}

test('public key usage lookup answers without a session and never leaks the key or its owner', async ({
  page,
  browser,
}, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)

  const previous = await readOption(page, PUBLIC_OPTION)
  const name = `e2e-key-usage-${Date.now()}`
  let tokenId: number | undefined
  const requests: Array<{ url: string; method: string; body: string }> = []

  try {
    const created = await createKey(page, name)
    tokenId = created.id
    await setPublicUsage(page, true)

    const anonymous = await openAnonymous(browser)
    const publicPage = anonymous.page
    try {
      publicPage.on('request', (request) => {
        if (new URL(request.url()).pathname === '/api/key-usage/lookup') {
          requests.push({
            url: request.url(),
            method: request.method(),
            body: request.postData() ?? '',
          })
        }
      })

      await expect(
        publicPage.getByRole('heading', { name: 'API Key Usage', exact: true })
      ).toBeVisible()
      // No dashboard session may be created by visiting the public route.
      await expect(publicPage).toHaveURL(/\/key-usage$/)
      // A browser context that never signed in still has no dashboard session.
      expect(
        await publicPage.evaluate(() =>
          Object.keys(window.sessionStorage).length
        )
      ).toBe(0)

      const input = publicPage.getByLabel('API key', { exact: true })
      await expect(input).toHaveAttribute('type', 'password')
      await input.fill(created.key)
      await publicPage.getByRole('button', { name: 'Look up usage' }).click()

      const dayWindow = publicPage.getByLabel('Usage for 24h')
      await expect(dayWindow).toBeVisible()
      await expect(publicPage.getByLabel('Usage for 7d')).toBeVisible()
      await expect(publicPage.getByText('Remaining Quota')).toBeVisible()
      await expect(publicPage.getByText('Used Quota')).toBeVisible()
      await expect(dayWindow.getByText('Requests')).toBeVisible()
      await expect(dayWindow.getByText('Prompt tokens')).toBeVisible()
      await expect(publicPage.getByText('Recent Usage')).toBeVisible()

      // The credential travels once, in a same-origin JSON body, never in a URL.
      expect(requests).toHaveLength(1)
      expect(requests[0].method).toBe('POST')
      expect(new URL(requests[0].url).search).toBe('')
      expect(requests[0].body).toContain(created.key)
      expect(publicPage.url()).not.toContain(created.key)
      expect(
        await publicPage.evaluate(() => window.location.href)
      ).not.toContain(created.key)

      // Owner identity and the key itself must not appear in the rendered DOM.
      const html = await publicPage
        .locator('body')
        .evaluate((body) => body.outerHTML)
      expect(html).not.toContain(created.key)
      expect(html).not.toContain(created.key.replace(/^sk-/, ''))
      expect(html).not.toContain(name)

      // The page never calls a session-bearing endpoint for a public lookup.
      const sessionCalls: string[] = []
      publicPage.on('request', (request) => {
        const path = new URL(request.url()).pathname
        if (path.startsWith('/api/user') || path === '/api/token/') {
          sessionCalls.push(path)
        }
      })
      await input.fill(created.key)
      await publicPage.getByRole('button', { name: 'Look up usage' }).click()
      await expect(dayWindow).toBeVisible()
      expect(sessionCalls).toEqual([])

      for (const viewport of [
        { width: 1440, height: 1000 },
        { width: 375, height: 844 },
      ]) {
        for (const theme of ['light', 'dark'] as const) {
          await publicPage.setViewportSize(viewport)
          await publicPage.emulateMedia({ colorScheme: theme })
          await expect(dayWindow).toBeVisible()
          await expect
            .poll(() =>
              publicPage.evaluate(
                () =>
                  document.documentElement.scrollWidth -
                  document.documentElement.clientWidth
              )
            )
            .toBeLessThanOrEqual(1)
          await expect(publicPage.getByRole('button', { name: 'Look up usage' })).toBeInViewport()
          await publicPage.screenshot({
            path: testInfo.outputPath(
              `key-usage-${viewport.width}-${theme}.png`
            ),
            fullPage: true,
          })
        }
      }
    } finally {
      await anonymous.context.close()
    }

    // A rejected credential is indistinguishable from a missing one.
    const invalid = await openAnonymous(browser)
    try {
      await invalid.page.getByLabel('API key', { exact: true }).fill(
        'sk-thiskeydoesnotexist00'
      )
      await invalid.page
        .getByRole('button', { name: 'Look up usage' })
        .click()
      await expect(
        invalid.page.getByText(
          'This key is unavailable. Check the key value, expiration, status and allowed IP addresses.'
        )
      ).toBeVisible()
      await expect(invalid.page.getByLabel('Usage for 24h')).toHaveCount(0)
    } finally {
      await invalid.context.close()
    }

    // Turning the opt-in off hides the endpoint behind a plain disabled page.
    await setPublicUsage(page, false)
    const disabled = await openAnonymous(browser)
    try {
      await disabled.page.getByLabel('API key', { exact: true }).fill(created.key)
      await disabled.page
        .getByRole('button', { name: 'Look up usage' })
        .click()
      await expect(
        disabled.page.getByText('Public key usage lookup is disabled.')
      ).toBeVisible()
      await expect(disabled.page.getByLabel('Usage for 24h')).toHaveCount(0)
    } finally {
      await disabled.context.close()
    }
  } finally {
    const cleanupErrors: unknown[] = []
    try {
      await setPublicUsage(page, previous?.value === 'true')
    } catch (error) {
      cleanupErrors.push(error)
    }
    try {
      if (tokenId !== undefined) {
        await apiRequest(page, `/api/token/${tokenId}`, { method: 'DELETE' })
      }
    } catch (error) {
      cleanupErrors.push(error)
    }
    if (cleanupErrors.length > 0) {
      throw new AggregateError(
        cleanupErrors,
        'Failed to restore the public usage option or delete the Key'
      )
    }
  }
})

test('public key usage lookup reports a rate limit without echoing the key', async ({
  page,
  browser,
}) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  const previous = await readOption(page, PUBLIC_OPTION)
  const name = `e2e-key-usage-rate-${Date.now()}`
  let tokenId: number | undefined

  try {
    const created = await createKey(page, name)
    tokenId = created.id
    await setPublicUsage(page, true)

    const anonymous = await openAnonymous(browser)
    try {
      await anonymous.page
        .getByLabel('API key', { exact: true })
        .fill(created.key)
      const submit = anonymous.page.getByRole('button', {
        name: 'Look up usage',
      })
      // The key allowance is five per minute, so the sixth attempt is limited.
      for (let attempt = 0; attempt < 5; attempt += 1) {
        await submit.click()
        await expect(
          anonymous.page.getByLabel('Usage for 24h')
        ).toBeVisible()
      }
      await submit.click()
      await expect(
        anonymous.page.getByText('Too many requests')
      ).toBeVisible()
      const html = await anonymous.page
        .locator('body')
        .evaluate((body) => body.outerHTML)
      expect(html).not.toContain(created.key.replace(/^sk-/, ''))
    } finally {
      await anonymous.context.close()
    }
  } finally {
    const cleanupErrors: unknown[] = []
    try {
      await setPublicUsage(page, previous?.value === 'true')
    } catch (error) {
      cleanupErrors.push(error)
    }
    try {
      if (tokenId !== undefined) {
        await apiRequest(page, `/api/token/${tokenId}`, { method: 'DELETE' })
      }
    } catch (error) {
      cleanupErrors.push(error)
    }
    if (cleanupErrors.length > 0) {
      throw new AggregateError(
        cleanupErrors,
        'Failed to restore the public usage option or delete the Key'
      )
    }
  }
})
