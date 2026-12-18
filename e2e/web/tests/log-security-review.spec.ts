import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// A non-administrator account created through the real user API, so the
// regular-user view is exercised by the real app and permissions, not a mock.
async function createAndLoginUser(page: Page, username: string, password: string) {
  await loginAsRoot(page)
  await apiRequest(page, '/api/user/', {
    method: 'POST',
    data: { username, password, display_name: username, group: 'default' },
  })
  await page.context().clearCookies()
  await page.evaluate(() => window.localStorage.clear())
  await page.goto('/sign-in')
  await page.getByRole('textbox', { name: 'Username or Email', exact: true }).fill(username)
  await page.getByLabel('Password', { exact: true }).fill(password)
  await page.getByRole('button', { name: 'Sign in', exact: true }).click()
  await expect(page).toHaveURL(/\/dashboard(?:[/?#]|$)/)
}

// Replay a retained administrator row on the real usage-logs page: the list
// API carries the admin projection only for administrators, so here the row
// holds the full admin_info and the server-style response is mocked.
const now = Math.floor(Date.now() / 1000)

const reviewStep = {
  instance: 'rp_review',
  name: 'Keyword filter',
  plugin: 'request-filter',
  stage: 'ingress',
  action: 'continue',
  hit_action: 'observe',
  judgment: 'confirmed',
  released: true,
  effects: 0,
  findings: [{ rule: 'keywords', category: 'forbidden-term', count: 1 }],
  duration_ms: 12,
  review: {
    model: 'gpt-judge',
    verdict: 'violates',
    category: 'malware',
    policy: 'allow',
  },
}

const observeHit = {
  instance: 'rp_release',
  name: 'Keyword filter',
  plugin: 'request-filter',
  stage: 'ingress',
  action: 'continue',
  hit_action: 'observe',
  effects: 0,
  findings: [{ rule: 'no-secrets', category: 'forbidden-term', count: 1 }],
  duration_ms: 4,
}

const blocked = {
  instance: 'rp_block',
  name: 'Keyword filter',
  plugin: 'request-filter',
  stage: 'ingress',
  action: 'reject',
  hit_action: 'reject',
  rule_id: 'no-secrets',
  effects: 0,
  findings: [{ rule: 'keywords', category: 'blocked-term', count: 1 }],
  duration_ms: 3,
}

function makeRow(id: number, other: Record<string, unknown>) {
  return {
    id,
    user_id: 1,
    created_at: now,
    type: 2,
    content: '',
    username: 'root',
    token_name: 'token',
    model_name: 'gpt-test',
    quota: 0,
    prompt_tokens: 0,
    completion_tokens: 0,
    use_time: 0,
    is_stream: false,
    channel: 1,
    channel_name: 'channel',
    token_id: 1,
    group: 'default',
    ip: '',
    other: JSON.stringify(other),
    request_id: `req-plan-a-${id}`,
    upstream_request_id: '',
  }
}

const rows = [
  // 9101: a violating review the filter was configured to let through.
  makeRow(9101, {
    admin_info: { request_plugins: [reviewStep, observeHit] },
  }),
  // 9102: a blocked keyword hit with no review.
  makeRow(9102, {
    admin_info: { request_plugins: [blocked] },
  }),
  // 9103: an allowed review that was released. The relay records every
  // released review as an observe hit, so the R83 word dimension counts it.
  makeRow(9103, {
    admin_info: {
      request_plugins: [
        {
          ...reviewStep,
          judgment: 'review_passed',
          review: { model: 'gpt-judge', verdict: 'allowed', category: 'none', policy: 'allow' },
        },
      ],
    },
  }),
  // 9105: a released failed review in the stored format: an observe hit,
  // released, review.failure and no verdict, and no keyword finding of its
  // own. It is a review failure, never Blocked and never Not recorded.
  makeRow(9105, {
    admin_info: {
      request_plugins: [
        {
          ...reviewStep,
          judgment: 'review_failed',
          findings: [],
          review: { model: 'gpt-judge', failure: 'timeout', policy: 'allow' },
        },
      ],
    },
  }),
]

// One real handler for every method on the log route (list, self list and the
// stat endpoint), so the page renders against a single consistent fixture.
// The same fixture is returned for every log route, including the self route
// a regular user calls: the fixture still carries the full administrator row,
// so the page itself must keep the audit verdict, matched words and review
// model off the regular user's view. Every requested path is recorded so a
// regression that sends a regular user to the administrator list fails the
// test instead of being papered over.
async function mockLogs(
  page: Page,
  items = rows,
  requested: string[] = []
) {
  await page.route(/\/api\/log(?:\/(?:self\/stat|self|stat))?\/?(?:\?.*)?$/, async (route) => {
    const path = new URL(route.request().url()).pathname.replace(/\/$/, '')
    requested.push(path)
    if (path === '/api/log/stat' || path === '/api/log/self/stat') {
      await route.fulfill({ json: { success: true, data: {} } })
      return
    }
    await route.fulfill({
      json: { success: true, data: { items, total: items.length, page: 1, page_size: 20 } },
    })
  })
}

test('administrator log list and details show the security review verdict', async ({ page }) => {
  await loginAsRoot(page)
  const requested: string[] = []
  await mockLogs(page, rows, requested)
  await page.goto('/usage-logs/common')

  const reviewedRow = page.getByRole('row', { name: /Log Details #9101/ })
  await expect(reviewedRow).toBeVisible()
  await expect(reviewedRow.getByText('Suspect hit', { exact: true })).toBeVisible()
  await expect(reviewedRow.getByText('AI: Violates', { exact: true })).toBeVisible()

  const blockedRow = page.getByRole('row', { name: /Log Details #9102/ })
  await expect(blockedRow.getByText('Blocked', { exact: true })).toBeVisible()
  await expect(blockedRow.getByText('Suspect hit', { exact: true })).toHaveCount(0)

  const allowedRow = page.getByRole('row', { name: /Log Details #9103/ })
  await expect(allowedRow.getByText('AI: Allowed', { exact: true })).toBeVisible()
  // A released review is recorded as an observe hit, so the word dimension
  // still states a suspect hit beside the allowed verdict.
  await expect(allowedRow.getByText('Suspect hit', { exact: true })).toBeVisible()

  const failedRow = page.getByRole('row', { name: /Log Details #9105/ })
  await expect(failedRow.getByText('Review failed', { exact: true })).toBeVisible()
  await expect(failedRow.getByText('AI: Review failed', { exact: true })).toBeVisible()
  await expect(failedRow.getByText('Blocked', { exact: true })).toHaveCount(0)
  await expect(failedRow.getByText('Suspect hit', { exact: true })).toHaveCount(0)

  await reviewedRow.press('Enter')
  const detail = page.getByRole('dialog', { name: /Log Details/ })
  await expect(detail.getByText('Security review and prohibited words', { exact: true })).toBeVisible()
  await expect(detail.getByText('Audit verdict', { exact: true })).toBeVisible()
  await expect(detail.getByText('Matched words', { exact: true })).toBeVisible()
  await expect(detail.getByText('forbidden-term', { exact: true }).first()).toBeVisible()
  await expect(detail.getByText('Matched rule', { exact: true })).toBeVisible()
  await expect(detail.getByText('no-secrets', { exact: true }).first()).toBeVisible()
  await expect(detail.getByText('gpt-judge', { exact: true }).first()).toBeVisible()
  await expect(detail.getByText('Violates', { exact: true }).first()).toBeVisible()
  await expect(detail.getByText('Request processing steps', { exact: true })).toBeVisible()
  // The details summary appears once, above the raw steps.
  await expect(detail.getByText('Audit verdict', { exact: true })).toHaveCount(1)
  expect(requested).toContain('/api/log')
  expect(requested).not.toContain('/api/log/self')

  await page.keyboard.press('Escape')
  await expect(detail).toHaveCount(0)
  await failedRow.focus()
  await failedRow.press('Enter')
  const failedDetail = page.getByRole('dialog', { name: /Log Details/ })
  const failedVerdict = failedDetail
    .getByText('Audit verdict', { exact: true })
    .first()
  await expect(failedVerdict).toBeVisible()
  await expect(
    failedVerdict.locator('xpath=following-sibling::*[1]')
  ).toContainText('Review failed')
  // The summary and the stored step state the failure; other rows (the
  // administrator node line) legitimately show "Not recorded".
  const failedVerdictRows = failedDetail.getByText('Review verdict', { exact: true })
  await expect(failedVerdictRows.first()).toBeVisible()
  const failedVerdictCount = await failedVerdictRows.count()
  expect(failedVerdictCount).toBeGreaterThanOrEqual(2)
  for (let index = 0; index < failedVerdictCount; index++) {
    await expect(
      failedVerdictRows.nth(index).locator('xpath=following-sibling::*[1]')
    ).toContainText('Review failed')
  }
  const failedHandling = failedDetail
    .getByText('Handling', { exact: true })
    .first()
  await expect(failedHandling).toBeVisible()
  await expect(
    failedHandling.locator('xpath=following-sibling::*[1]')
  ).toContainText('Released')
  // The review verdict rows never read as a block; the audit verdict must
  // not be Blocked.
  const failedAudit = failedDetail
    .getByText('Audit verdict', { exact: true })
    .first()
  await expect(
    failedAudit.locator('xpath=following-sibling::*[1]')
  ).not.toContainText('Blocked')
})

test('regular user never sees the audit verdict, matched words or review model', async ({ page }) => {
  // Both the username and the display name are capped at 20 characters.
  const username = `pa-${Date.now().toString(36)}`
  expect(username.length).toBeLessThanOrEqual(20)
  await createAndLoginUser(page, username, 'Plan-A-User-Passw0rd!')
  const requested: string[] = []
  await mockLogs(page, rows, requested)
  await page.goto('/usage-logs/common')

  const row = page.getByRole('row', { name: /Log Details #9101/ })
  await expect(row).toBeVisible()
  await expect(row.getByText('Suspect hit', { exact: true })).toHaveCount(0)
  await expect(row.getByText('AI: Violates', { exact: true })).toHaveCount(0)
  await expect(row.getByText('Blocked', { exact: true })).toHaveCount(0)

  await row.press('Enter')
  const detail = page.getByRole('dialog', { name: /Log Details/ })
  await expect(detail).toBeVisible()
  await expect(detail.getByText('Security review and prohibited words', { exact: true })).toHaveCount(0)
  await expect(detail.getByText('Audit verdict', { exact: true })).toHaveCount(0)
  await expect(detail.getByText('gpt-judge', { exact: true })).toHaveCount(0)
  await expect(detail.getByText('forbidden-term', { exact: true })).toHaveCount(0)
  await expect(detail.getByText('no-secrets', { exact: true })).toHaveCount(0)
  await expect(detail.getByText('AI: Violates', { exact: true })).toHaveCount(0)
  // The page asked only for the self list and self stats. It never called the
  // administrator list or stats, which would have handed it the full rows.
  expect(requested).toContain('/api/log/self')
  expect(requested).not.toContain('/api/log')
  expect(requested).not.toContain('/api/log/stat')
})

test.describe('mobile', () => {
  test.use({ viewport: { width: 375, height: 812 } })

  for (const [mode, marker] of [['compact', '[data-slot="mobile-log-row"]'], ['card', '[data-slot="mobile-log-card"]']] as const) {
    test(`administrator ${mode} view keeps the audit markers and the unknown verdict`, async ({ page }) => {
      await page.addInitScript((value) => {
        window.localStorage.setItem('usage-logs:mobile-view-mode', value)
      }, mode)
      await loginAsRoot(page)
      // An unknown verdict with no other hit must stay visible on mobile.
      const unknownRow = makeRow(9104, {
        admin_info: {
          request_plugins: [
            {
              instance: 'rp_unknown',
              plugin: 'request-filter',
              stage: 'ingress',
              review: { model: 'gpt-judge', verdict: 'custom-verdict' },
            },
          ],
        },
      })
      const requested: string[] = []
      await mockLogs(page, [...rows, unknownRow], requested)
      await page.goto('/usage-logs/common')

      const unknown = page.getByRole('group', { name: /Log Details #9104/ })
      await expect(unknown).toBeVisible()
      await expect(unknown.locator(marker)).toBeVisible()
      await expect(unknown.getByText('AI: custom-verdict', { exact: true })).toBeVisible()

      const reviewed = page.getByRole('group', { name: /Log Details #9101/ })
      await expect(reviewed.getByText('Suspect hit', { exact: true })).toBeVisible()
      await expect(reviewed.getByText('AI: Violates', { exact: true })).toBeVisible()
      expect(requested).toContain('/api/log')
    })
  }
})
