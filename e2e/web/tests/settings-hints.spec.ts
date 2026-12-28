import { expect, test, type Route } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

/**
 * "Set but silently not applied" hints: the console says why a configured rule
 * is idle instead of leaving the operator to guess.
 *
 * Both pages are stubbed at the read boundary only. The console's hint, link
 * and disabled control are what get exercised; the underlying options keep
 * their real values on the server.
 */

const disabledReason =
  'FINGERPRINT_DATA_DIR is set, so the reference bank is read from that directory'

/** Rewrites one flag on the real request_policy response. */
async function fulfillPolicy(route: Route, relayApiEnabled: boolean) {
  const response = await route.fetch()
  const body = (await response.json()) as {
    data: { relay_api_enabled: boolean }
  }
  body.data.relay_api_enabled = relayApiEnabled
  await route.fulfill({ response, json: body })
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000 },
  { name: 'mobile', width: 390, height: 844 },
] as const) {
  test.describe(`settings hints ${viewport.name}`, () => {
    test.use({ viewport: { width: viewport.width, height: viewport.height } })

    test('channel health explains that the rules are idle while the external API is off', async ({
      page,
    }, testInfo) => {
      await loginAsRoot(page)
      await page.route('**/api/option/request_policy', async (route) => {
        if (route.request().method() !== 'GET') {
          await route.continue()
          return
        }
        await fulfillPolicy(route, false)
      })

      await page.goto('/system-settings/request-policies/health')

      const warning = page.getByText(
        'The external API is turned off, so these channel health rules are not applied to external requests.',
        { exact: true }
      )
      await expect(warning).toBeVisible()
      const link = page.getByRole('link', {
        name: 'External API settings',
        exact: true,
      })
      await expect(link).toBeVisible()
      await expect(link).toHaveAttribute(
        'href',
        '/system-settings/request-policies/external-api'
      )
      const warningBox = await warning.boundingBox()
      if (!warningBox) throw new Error('the warning has no layout box')
      expect(warningBox.x).toBeGreaterThanOrEqual(0)
      expect(warningBox.x + warningBox.width).toBeLessThanOrEqual(
        viewport.width + 1
      )

      await testInfo.attach(
        `channel-health-external-api-off-${viewport.width}`,
        {
          body: await page.screenshot({ fullPage: true }),
          contentType: 'image/png',
        }
      )

      // Turning the external API on hides the hint.
      await page.route('**/api/option/request_policy', async (route) => {
        if (route.request().method() !== 'GET') {
          await route.continue()
          return
        }
        await fulfillPolicy(route, true)
      })
      await page.reload()
      await expect(
        page.getByRole('switch', { name: 'Scheduled channel tests' })
      ).toBeVisible()
      await expect(warning).toHaveCount(0)
    })

    test('fingerprint bank shows the FINGERPRINT_DATA_DIR reason inline and ties it to the button', async ({
      page,
    }, testInfo) => {
      await loginAsRoot(page)
      await page.route('**/api/option/fingerprint_bank**', async (route) => {
        const request = route.request()
        const pathname = new URL(request.url()).pathname
        if (
          pathname === '/api/option/fingerprint_bank' &&
          request.method() === 'GET'
        ) {
          const response = await route.fetch()
          const body = (await response.json()) as {
            data: {
              directory_override: boolean
              disabled_reason?: string
            }
          }
          body.data.directory_override = true
          body.data.disabled_reason = disabledReason
          await route.fulfill({ response, json: body })
          return
        }
        await route.fulfill({
          status: 404,
          contentType: 'application/json',
          body: JSON.stringify({ success: false, message: 'not found' }),
        })
      })

      await page.goto('/service-status/fingerprint')

      const reason = page.getByText(disabledReason, { exact: true })
      await expect(reason).toBeVisible()
      const update = page
        .locator('main')
        .getByRole('button', { name: 'Update fingerprint bank', exact: true })
      await expect(update).toBeVisible()
      await expect(update).toBeDisabled()
      // The visible line is the button's description, so keyboard and touch
      // users get the reason without a hover-only tooltip.
      await expect(update).toHaveAttribute(
        'aria-describedby',
        (await reason.getAttribute('id')) ?? ''
      )
      const reasonBox = await reason.boundingBox()
      if (!reasonBox) throw new Error('the reason has no layout box')
      expect(reasonBox.x).toBeGreaterThanOrEqual(0)
      expect(reasonBox.x + reasonBox.width).toBeLessThanOrEqual(
        viewport.width + 1
      )

      await testInfo.attach(
        `fingerprint-bank-directory-pinned-${viewport.width}`,
        {
          body: await page.screenshot({ fullPage: true }),
          contentType: 'image/png',
        }
      )
    })
  })
}
