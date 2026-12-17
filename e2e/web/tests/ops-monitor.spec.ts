import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

const dashboard = {
  generated_at: 1760000000,
  windows: [],
  totals: {
    start_timestamp: 1759996400,
    end_timestamp: 1760000000,
    consume_count: 12,
    error_count: 1,
    unknown_measure: 0,
    prompt_tokens: 100,
    completion_tokens: 50,
    quota_magnitude: 20,
    coverage: 'exact',
    ready: true,
    detail: 'complete for the requested window',
  },
  latency: {
    samples: 3,
    p50_ms: 2000,
    p95_ms: 4000,
    p99_ms: 4000,
    avg_ms: 3000,
    max_ms: 4000,
  },
  errors: [
    {
      category: 'upstream',
      code: 'upstream',
      status_code: 503,
      count: 1,
      share: 100,
    },
  ],
  error_coverage: {
    capture_enabled: false,
    retention_seconds: 604800,
    capacity: 50000,
    window_truncated: false,
    incomplete: true,
    capture_continuity_verified: false,
    discarded_total: 0,
    discarded_total_saturated: false,
    truncated_until: 0,
    observed_at: 1760000000,
    coverage_started_at: 1759990000,
  },
  channel_switch: {
    window_seconds: 300,
    switches: 1,
    attempts: 3,
    rate: 33.33,
    detail: 'retained consume logs in window',
  },
  health: {
    score: 97,
    grade: 'healthy',
    detail: 'error 1.00% · p95 4000ms',
    error_rate: 1,
    p95_ms: 4000,
    cpu_percent: 10,
    coverage: 'exact',
  },
  system: {
    cpu_percent: 10,
    cpu_sampled: true,
    memory_percent: 20,
    disk_percent: 30,
    sampled_at: 1760000000,
  },
  firing_rules: 0,
  recent_alert_events: 1,
  channels: [
    {
      channel_id: 7,
      channel_name: 'primary',
      success_count: 12,
      error_count: 1,
      error_rate: 7.69,
      observed: true,
    },
  ],
}

const rules = [
  {
    id: 1,
    name: 'Error rate',
    kind: 'error_rate',
    threshold: 5,
    window_seconds: 300,
    cooldown_seconds: 600,
    channel_id: 0,
    notify_channel: 'webhook',
    has_secret: true,
    has_target: true,
    enabled: true,
    status: 'normal',
    last_triggered_at: 0,
    last_evaluated_at: 1760000000,
    last_observed_value: 1,
    last_observed_detail: '1 errors of 13 events',
    revision: 1,
    updated_at: 1760000000,
  },
]

const settings = {
  event_retention_days: 30,
  system_log_retention_days: 7,
  system_log_capacity: 2000,
  report_enabled: false,
  report_frequency: 'daily',
  report_recipient: '',
  ring_retained: 2,
  ring_capacity: 2000,
  ring_dropped: 0,
}

const systemLogs = {
  items: [
    { id: 2, level: 'error', message: 'upstream failed key=abc123', timestamp: 1760000000 },
    { id: 1, level: 'info', message: 'started', timestamp: 1759999900 },
  ],
  total: 2,
  retained: 2,
  capacity: 2000,
  dropped: 0,
  retention_days: 7,
  page_size: 200,
  has_more: false,
}

test('ops monitor dashboard, rules and bounded system log ring', async ({ page }) => {
  await loginAsRoot(page)
  let cleared = false
  await page.route('**/api/ops/dashboard**', (route) =>
    route.fulfill({ json: { success: true, data: dashboard } })
  )
  await page.route('**/api/ops/settings**', (route) =>
    route.fulfill({ json: { success: true, data: settings } })
  )
  await page.route('**/api/ops/alert-rules**', (route) =>
    route.fulfill({ json: { success: true, data: { items: rules } } })
  )
  await page.route('**/api/ops/alert-events**', (route) =>
    route.fulfill({
      json: {
        success: true,
        data: { items: [], total: 0, page: 1, page_size: 50 },
      },
    })
  )
  await page.route('**/api/ops/system-logs**', async (route) => {
    const request = route.request()
    if (request.method() === 'DELETE') {
      cleared = true
      await route.fulfill({ json: { success: true, data: { cleared: true, node: 'test' } } })
      return
    }
    await route.fulfill({ json: { success: true, data: systemLogs } })
  })

  await page.goto('/ops-monitor')
  await expect(page.getByRole('heading', { name: 'Ops monitoring' })).toBeVisible()
  await expect(page.getByText('Composite gateway health')).toBeVisible()
  await expect(page.getByText('p95', { exact: false })).toBeVisible()

  await page.getByRole('tab', { name: 'Alert rules' }).click()
  await expect(page.getByText('Error rate').first()).toBeVisible()
  await expect(page.getByText('Secret configured')).toBeVisible()

  await page.getByRole('tab', { name: 'System logs' }).click()
  await expect(page.getByText('upstream failed key=abc123')).toBeVisible()
  await page.getByRole('button', { name: 'Clear logs' }).click()
  await page.getByRole('button', { name: 'Clear' }).click()
  await expect.poll(() => cleared).toBe(true)
})
