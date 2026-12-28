import { expect, test } from '@playwright/test'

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

function policyStub(relayApiEnabled: boolean) {
  return JSON.stringify({
    success: true,
    data: {
      relay_api_enabled: relayApiEnabled,
      relay_api_disabled_message: '',
      stream_timeout: 30,
      stream_retry_count: 2,
      non_stream_retry_count: 1,
      internal_retry_count: 2,
      auto_disable: { enabled: false, error_threshold: 0, keywords: '' },
      auto_enable: { enabled: false, test_model: '' },
      test_all: {
        enabled: false,
        cron: '0 */6 * * *',
        test_all_groups: false,
        groups: [],
        min_channels_per_group: 0,
        test_model: '',
        concurrency: 4,
      },
      upstream_error_custom_rules: [],
      auto_ban_enabled: false,
      retry_cooldown_seconds: 60,
      channel_test_model: '',
      channel_test_concurrency: 4,
      routing: { weights: {}, fail_group: [] },
    },
  })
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
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: policyStub(false),
        })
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

      await testInfo.attach(`channel-health-external-api-off-${viewport.width}`, {
        body: await page.screenshot({ fullPage: true }),
        contentType: 'image/png',
      })

      // Turning the external API on hides the hint.
      await page.route('**/api/option/request_policy', async (route) => {
        if (route.request().method() !== 'GET') {
          await route.continue()
          return
        }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: policyStub(true),
        })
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
        if (pathname === '/api/option/fingerprint_bank' && request.method() === 'GET') {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({
              success: true,
              data: {
                source: 'directory',
                built_at: '2026-12-22T02:55:47Z',
                model_count: 80,
                bank_sha256: 'c'.repeat(64),
                detector_sha256: 'd'.repeat(64),
                directory_override: true,
                disabled_reason: disabledReason,
              },
            }),
          })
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

      await testInfo.attach(`fingerprint-bank-directory-pinned-${viewport.width}`, {
        body: await page.screenshot({ fullPage: true }),
        contentType: 'image/png',
      })
    })
  })
}
