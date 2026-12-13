import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

// The browser server starts with error recording disabled. Replay a retained
// admin row here. The relay integration tests cover storage and projection.
test('admin log details distinguish a provider refusal from the gateway reply', async ({ page }) => {
  await loginAsRoot(page)
  const now = Math.floor(Date.now() / 1000)
  const sample = {
    request_id: 'req-upstream-refusal', channel_id: 38, model_name: 'test-model',
    occurred_at: now, retry_index: 0, attempt_sequence: 1, category: 'upstream',
    status_code: 429, code: 'upstream_rate_limit', protocol: 'openai', phase: 'attempt',
  }
  const group = {
    ...sample, fingerprint: 'a'.repeat(64), count: 1, first_seen: now, latest_seen: now,
    channel_ids: [38], channel_ids_truncated: false,
    model_names: ['test-model'], model_names_truncated: false,
  }
  const log = {
    id: 901, user_id: 22, created_at: now, type: 5, content: 'Request failed',
    request_id: sample.request_id, channel: sample.channel_id, model_name: sample.model_name,
    other: JSON.stringify({
      upstream_status: 429,
      admin_info: {
        upstream_error: {
          status: 429, type: 'rate_limit_error', code: 'rate_limited',
          message: 'Provider quota reached', body: '{"error":"rate_limited","api_key":"***"}',
        },
        gateway_error: { status: 503, message: 'Service unavailable' },
      },
    }),
  }
  await page.route(/\/api\/log(?:\/errors(?:\/[a-f0-9]{64})?)?\/?(?:\?.*)?$/, async (route) => {
    const path = new URL(route.request().url()).pathname.replace(/\/$/, '')
    const items = path === '/api/log' ? [log] : path === '/api/log/errors' ? [group] : [sample]
    await route.fulfill({ json: { success: true, data: {
      items, total: 1, page: 1, page_size: 20, capture_enabled: true,
      retention_seconds: 604800, capacity: 50000, window_truncated: false,
      incomplete: false, capture_continuity_verified: true, discarded_total: 0,
      discarded_total_saturated: false, truncated_until: 0, observed_at: now,
      coverage_started_at: now - 100,
    } } })
  })

  for (const section of ['common', 'errors']) {
    await page.goto(`/usage-logs/${section}`)
    if (section === 'common') {
      await page.getByRole('row', { name: 'Log Details #901', exact: true }).press('Enter')
    } else {
      await page.getByRole('button', { name: 'View evidence' }).click()
      const evidence = page.getByRole('dialog', { name: 'Error evidence' })
      await evidence.getByRole('button', { name: 'Find retained logs' }).click()
      const retained = evidence.getByRole('region', { name: 'Matching retained logs' })
      await retained.getByRole('button', { name: 'Details', exact: true }).click()
    }
    const detail = page.getByRole('dialog', { name: /Log Details/ })
    await detail.getByRole('button', { name: /Upstream response.*HTTP 429/ }).click()
    await expect(detail.getByText('Provider quota reached', { exact: true })).toBeVisible()
    await expect(detail.getByText('rate_limit_error', { exact: true })).toBeVisible()
    await expect(detail.getByText('rate_limited', { exact: true })).toBeVisible()
    await expect(detail.locator('pre').filter({ hasText: 'rate_limited' })).toContainText('***')
    await detail.getByRole('button', { name: /Gateway response.*HTTP 503/ }).click()
    await expect(detail.getByText('Service unavailable', { exact: true })).toBeVisible()
  }
})
