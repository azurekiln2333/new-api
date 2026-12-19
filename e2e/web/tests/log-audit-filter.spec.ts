import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// Browsers send the applied audit outcome filter to the real administrator log
// endpoint, keep the user scope it is combined with, never send it to the
// statistics endpoint, and clear it on reset.
// The caller has already authenticated as root; signing in again would
// redirect away from /sign-in before the form can be filled.
async function createFilterFixtureChannel(page: Parameters<typeof loginAsRoot>[0], name: string) {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name, type: 1, status: 2, key: 'planb-filter-fixture', models: 'gpt-4o-mini',
        group: 'default', base_url: 'http://127.0.0.1:1',
      },
    },
  })
  const channel = created.data?.ids?.[0]
  if (!channel) throw new Error('The audit filter fixture channel must exist')
  return channel
}

test('common log audit outcome filter is sent with the page scope and cleared on reset', async ({ page }) => {
  await loginAsRoot(page)
  const channel = await createFilterFixtureChannel(page, `planb-filter-${Date.now()}`)
  try {
    const lists: URL[] = []
    const stats: URL[] = []
    page.on('request', (request) => {
      const url = new URL(request.url())
      if (request.method() !== 'GET') return
      const path = url.pathname.replace(/\/$/, '')
      if (path === '/api/log') lists.push(url)
      if (path === '/api/log/stat') stats.push(url)
    })
    const now = Date.now()
    const query = new URLSearchParams({
      channel: String(channel), user_scope: 'others', match: 'exact',
      startTime: String(now - 86_400_000), endTime: String(now + 86_400_000),
    })
    await page.goto(`/usage-logs/common?${query}`)
    // The header also has a disabled "Search" submit button; the log filter
    // toolbar is the one inside the main content.
    const searchButton = page.getByRole('main').getByRole('button', { name: 'Search', exact: true })
    await expect(searchButton).toBeVisible()

    const filter = page.getByRole('combobox', { name: 'Security audit outcome', exact: true })
    await expect(filter).toBeVisible()
    await filter.click()
    await page.getByRole('option', { name: 'AI review: violation', exact: true }).click()

    lists.length = 0
    await searchButton.click()
    await expect.poll(() => new URL(page.url()).searchParams.get('auditFilter')).toBe('review_rejected')
    expect(new URL(page.url()).searchParams.get('page')).toBe('1')

    await expect.poll(() => lists.some((url) => url.searchParams.get('audit_filter') === 'review_rejected')).toBe(true)
    for (const url of lists) {
      expect(url.searchParams.get('user_scope')).toBe('others')
    }
    // The statistics facts do not carry the audit record: once the filter is
    // active the page states that totals cover all requests and never sends
    // audit_filter to the statistics endpoint.
    await expect(page.getByText('Usage totals cover all requests and ignore the audit filter')).toBeVisible()
    await expect.poll(() => stats.length).toBeGreaterThan(0)
    for (const url of stats) {
      expect(url.searchParams.get('audit_filter')).toBeNull()
    }
    const listed = await apiRequest<{ items: unknown[]; total: number }>(page, '/api/log/', {
      params: { audit_filter: 'review_rejected', user_scope: 'others', channel },
    })
    expect(Array.isArray(listed.data?.items)).toBe(true)

    await page.getByRole('button', { name: 'Reset', exact: true }).click()
    await expect.poll(() => new URL(page.url()).searchParams.get('auditFilter')).toBeNull()
    expect(new URL(page.url()).searchParams.get('page')).toBe('1')
    await expect(filter).toContainText('Security audit outcome')
  } finally {
    await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
  }
})
