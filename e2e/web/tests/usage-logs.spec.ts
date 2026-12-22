import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'

import { expect, test, type Locator, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type LogRow = {
  id: number
  request_id: string
  channel: number
  model_name: string
  other: string
}

const savedThemes = new WeakMap<Page, string>()

test.afterEach(async ({ page }) => {
  const original = savedThemes.get(page)
  if (original === undefined) return
  await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: [{ key: 'ThemeSettings', value: original }] } })
  savedThemes.delete(page)
})

async function rememberTheme(page: Page) {
  const options = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  savedThemes.set(page, options.data?.find((option) => option.key === 'ThemeSettings')?.value ?? '')
}

async function setTheme(page: Page, theme: 'light' | 'dark') {
  const viewport = page.viewportSize()
  if (viewport && viewport.width < 768) {
    await page.setViewportSize({ width: 1440, height: Math.max(viewport.height, 1000) })
  }
  try {
    await page.getByRole('button', { name: 'Open theme settings', exact: true }).click()
    const drawer = page.getByRole('dialog', { name: 'Theme Settings', exact: true })
    await drawer.getByRole('radio', { name: `Select ${theme}`, exact: true }).click()
    await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
    await expect.poll(async () => {
      const options = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
      const raw = options.data?.find((option) => option.key === 'ThemeSettings')?.value ?? '{}'
      return (JSON.parse(raw || '{}') as { mode?: string }).mode
    }).toBe(theme)
    await page.keyboard.press('Escape')
    await expect(drawer).toHaveCount(0)
  } finally {
    if (viewport && viewport.width < 768) await page.setViewportSize(viewport)
  }
  await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
}

// The clock is paused during the polling checks. Let the dialog run its exit
// frames while waiting for the real popup to unmount.
async function expectDialogClosed(page: Page, dialog: Locator) {
  await expect.poll(async () => {
    await page.clock.runFor(50)
    return dialog.count()
  }).toBe(0)
}

async function chooseRefresh(page: Page, option: 'Off' | '1 minute' | '5 minutes') {
  await page.getByRole('combobox', { name: 'Auto refresh', exact: true }).click()
  const refreshOption = page.getByRole('option', { name: option, exact: true })
  // This spec pauses browser time to test refresh intervals. Let the real
  // Select popup's scheduled layout frames run before locating its option.
  await page.clock.runFor(100)
  await expect(refreshOption).toBeVisible()
  await refreshOption.click()
}

async function diagnosticLog(page: Page, channel: number, previous: number): Promise<LogRow> {
  await apiRequest(page, `/api/channel/test/${channel}`, {
    params: { model: 'gpt-4o-mini', endpoint_type: 'openai', stream: false },
  })
  let newest: LogRow | undefined
  await expect.poll(async () => {
    const response = await apiRequest<{ items: LogRow[] }>(page, '/api/log/', {
      params: { channel, type: 2, p: 1, page_size: 20 },
    })
    newest = response.data?.items.find((row) => row.id > previous)
    return newest?.id ?? 0
  }, { message: 'the real diagnostic must persist a new usage-log id' }).toBeGreaterThan(previous)
  if (!newest) throw new Error('The diagnostic did not persist a usage log')
  return newest
}

test('N1 keeps separate drawing and task routes, sidebar leaves and filters without redundant page tabs', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  await rememberTheme(page)
  for (const width of [1440, 375]) {
    await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
    for (const theme of ['light', 'dark'] as const) {
      for (const [section, title, endpoint] of [
        ['drawing', 'Drawing Logs', '/api/mj'],
        ['task', 'Task Logs', '/api/task'],
      ] as const) {
        const loaded = page.waitForResponse((response) => new URL(response.url()).pathname.replace(/\/$/, '') === endpoint && (response.status() < 300 || response.status() >= 400))
        await page.goto(`/usage-logs/${section}`)
        const response = await loaded
        expect(response.ok()).toBe(true)
        expect(await response.json()).toMatchObject({ success: true })
        await setTheme(page, theme)
        const content = page.getByRole('main').filter({ hasNot: page.getByRole('main') })
        await expect(content.getByRole('heading', { name: title, exact: true })).toBeVisible()
        await expect(content.getByRole('tab', { name: 'Drawing Logs', exact: true })).toHaveCount(0)
        await expect(content.getByRole('tab', { name: 'Task Logs', exact: true })).toHaveCount(0)
        await expect(content.getByRole('tab', { name: 'All', exact: true })).toBeVisible()
        await expect(content.getByRole('tab', { name: 'Only Mine', exact: true })).toBeVisible()
        if (width === 375) {
          await content.getByRole('button', { name: 'Filter', exact: true }).click()
        }
        const filters = width === 375
          ? page.getByRole('dialog', { name: 'Filter', exact: true })
          : content
        const taskId = filters.getByRole('textbox', { name: 'Task ID', exact: true })
        await taskId.fill(`n1-${section}`)
        const searched = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return (response.status() < 300 || response.status() >= 400) && url.pathname.replace(/\/$/, '') === endpoint &&
            url.searchParams.get(section === 'drawing' ? 'mj_id' : 'task_id') === `n1-${section}`
        })
        await filters.getByRole('button', { name: 'Search', exact: true }).click()
        const searchResponse = await searched
        expect(searchResponse.ok()).toBe(true)
        expect(await searchResponse.json()).toMatchObject({ success: true })
        await expect(page).toHaveURL(new RegExp(`/usage-logs/${section}\\?`))
        if (width === 1440) {
          const sidebar = page.locator('[data-slot="sidebar"]')
          for (const path of ['/usage-logs/drawing', '/usage-logs/task']) {
            await expect(sidebar.locator(`a[href="${path}"]`)).toHaveCount(1)
          }
        }
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
        await page.screenshot({ path: testInfo.outputPath(`n1-${section}-${theme}-${width}.png`), fullPage: true })
      }
    }
  }
})

test('R100 hides captured-size metadata for storage-failed request content', async ({ page }) => {
  test.setTimeout(120_000)
  const provider = createServer((request, response) => {
    request.resume()
    request.on('end', () => {
      if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(JSON.stringify({
        id: 'r100-storage-failure-fixture', object: 'chat.completion', created: 1_780_000_000,
        model: 'gpt-4o-mini',
        choices: [{ index: 0, message: { role: 'assistant', content: 'Fixture reply' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
      }))
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  let channel: number | undefined
  try {
    await loginAsRoot(page)
    const address = provider.address()
    if (!address || typeof address === 'string') throw new Error('The fixture upstream needs a loopback port')
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: { mode: 'single', channel: {
        name: `r100-content-${randomUUID().slice(0, 8)}`, type: 1, status: 1,
        key: 'r100-upstream-fixture', models: 'gpt-4o-mini', group: 'default',
        base_url: `http://127.0.0.1:${address.port}`,
      } },
    })
    channel = created.data?.ids[0]
    if (!channel) throw new Error('The fixture channel must exist')
    const row = await diagnosticLog(page, channel, 0)

    await page.route('**/api/log*', async (route) => {
      const url = new URL(route.request().url())
      if (url.pathname.replace(/\/$/, '') !== '/api/log') {
        await route.continue()
        return
      }
      const response = await route.fetch()
      const body = await response.json() as { data?: { items?: LogRow[] } }
      const target = body.data?.items?.find((item) => item.id === row.id)
      if (target) {
        const other = JSON.parse(target.other) as { admin_info?: Record<string, unknown> }
        other.admin_info = {
          ...other.admin_info,
          request_content: { ref: '', status: 'storage_failed', captured_bytes: 262144, truncated: false },
        }
        target.other = JSON.stringify(other)
      }
      await route.fulfill({ response, json: body })
    })

    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto(`/usage-logs/common?channel=${channel}&requestId=${encodeURIComponent(row.request_id)}&type=2&match=exact`)
    const usageRow = page.getByRole('row', { name: `Log Details #${row.id}`, exact: true })
    await expect(usageRow).toBeVisible()
    // The table is wider than the viewport and its center lands on an
    // interactive cell, which the row handler intentionally ignores.
    await usageRow.getByRole('cell', { name: '12 / 5', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: /^Log Details/ })
    await expect(dialog).toBeVisible()
    const originalRequest = dialog.getByRole('button', { name: /^Original Request/ })
    await originalRequest.click()
    await expect(dialog.getByText('Prompt content could not be stored', { exact: true })).toHaveCount(2)
    await expect(dialog.getByText('262.1 KB stored', { exact: true })).toHaveCount(0)
  } finally {
    try {
      if (channel) await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
    } finally {
      await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
    }
  }
})

// Seed through the admitted channel diagnostic and read the real log endpoint.
// The list API, router, query hooks and permissions are never mocked here.
test('R57 optional refresh preserves live query filters, mobile modes and new-row motion in both themes', async ({ page }, testInfo) => {
  test.setTimeout(180_000)
  const provider = createServer((request, response) => {
    request.resume()
    request.on('end', () => {
      if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(JSON.stringify({
        id: 'r57-fixture-completion', object: 'chat.completion', created: 1_780_000_000,
        model: 'gpt-4o-mini',
        choices: [{ index: 0, message: { role: 'assistant', content: 'Refresh fixture reply' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
      }))
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  let channel: number | undefined
  try {
    await loginAsRoot(page)
    await rememberTheme(page)
    const address = provider.address()
    if (!address || typeof address === 'string') throw new Error('The fixture upstream needs a loopback port')
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: { mode: 'single', channel: {
        name: `r57-refresh-${randomUUID().slice(0, 8)}`, type: 1, status: 1,
        key: 'r57-upstream-fixture', models: 'gpt-4o-mini', group: 'default',
        base_url: `http://127.0.0.1:${address.port}`,
      } },
    })
    channel = created.data?.ids[0]
    if (!channel) throw new Error('The refresh fixture channel must exist')
    let last = await diagnosticLog(page, channel, 0)
    const listRequests: string[] = []
    page.on('request', (request) => {
      const url = new URL(request.url())
      if (request.method() === 'GET' && url.pathname.replace(/\/$/, '') === '/api/log') {
        listRequests.push(request.url())
      }
    })
    // Real browser timers advance the production interval without wall sleeps.
    await page.clock.install()
    for (const view of ['desktop', 'compact', 'card'] as const) {
      const width = view === 'desktop' ? 1440 : 375
      await page.setViewportSize({ width, height: width === 375 ? 1000 : 1100 })
      for (const theme of ['light', 'dark'] as const) {
        await page.clock.setSystemTime(new Date())
        await page.emulateMedia({ reducedMotion: 'no-preference' })
        await page.evaluate((mode) => {
          localStorage.setItem('usage-logs:auto-refresh', 'off')
          localStorage.setItem('usage-logs:mobile-view-mode', mode)
        }, view === 'card' ? 'card' : 'compact')
        const query = new URLSearchParams({
          channel: String(channel), model: 'gpt-4o-mini', type: JSON.stringify(['2']),
          user_scope: 'self', pageSize: '20', match: 'exact',
          // Explicit range keeps clock advances from changing the predicate.
          startTime: String(Date.now() - 86_400_000), endTime: String(Date.now() + 86_400_000),
        })
        await page.goto(`/usage-logs/common?${query}`)
        await setTheme(page, theme)
        const role = view === 'desktop' ? 'row' : 'group'
        const existing = page.getByRole(role, { name: `Log Details #${last.id}`, exact: true })
        await expect(existing).toBeVisible()
        await expect(existing).not.toHaveClass(/usage-log-row-arrive/)
        await expect(page.getByRole('button', { name: 'Refresh', exact: true })).toBeEnabled()
        await expect(page.getByRole('main').getByRole('button', { name: 'Search', exact: true })).toBeVisible()
        await expect(page.getByRole('button', { name: 'Export', exact: true })).toBeVisible()
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        if (view !== 'desktop') {
          await expect(page.getByRole('button', { name: view === 'card' ? 'Card view' : 'Compact view', exact: true })).toHaveAttribute('aria-pressed', 'true')
        }
        await page.clock.pauseAt(await page.evaluate(() => Date.now() + 1000))
        const offRequests = listRequests.length
        await page.clock.fastForward(5 * 60_000)
        expect(listRequests).toHaveLength(offRequests)

        await chooseRefresh(page, '1 minute')
        // Existing export and field inspection are real dialogs, not replacement
        // overlays. No list poll can replace the row while either is open.
        await page.getByRole('button', { name: 'Export', exact: true }).click()
        const exportDialog = page.getByRole('dialog', { name: 'Export logs', exact: true })
        await expect(exportDialog).toBeVisible()
        const exportingCount = listRequests.length
        await page.clock.fastForward(2 * 60_000)
        expect(listRequests).toHaveLength(exportingCount)
        await exportDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expectDialogClosed(page, exportDialog)
        if (view === 'card') {
          await existing.getByRole('button', { name: /^Time:/ }).click()
          const field = page.getByRole('dialog', { name: 'Time', exact: true })
          await expect(field.getByRole('button', { name: 'Copy to clipboard', exact: true })).toBeVisible()
          const inspectingCount = listRequests.length
          await page.clock.fastForward(2 * 60_000)
          expect(listRequests).toHaveLength(inspectingCount)
          await field.getByRole('button', { name: 'Close', exact: true }).click()
          await expectDialogClosed(page, field)
        }
        await page.getByRole('button', { name: /^RPM / }).click()
        const trend = page.getByRole('dialog', { name: 'RPM / TPM · Trend', exact: true })
        await expect(trend).toBeVisible()
        const trendingCount = listRequests.length
        await page.clock.fastForward(2 * 60_000)
        expect(listRequests).toHaveLength(trendingCount)
        await trend.getByRole('button', { name: 'Close', exact: true }).click()
        await expectDialogClosed(page, trend)
        if (view !== 'desktop') {
          await page.getByRole('button', { name: 'Filter', exact: true }).click()
          const filters = page.getByRole('dialog', { name: 'Filter', exact: true })
          await expect(filters.getByRole('button', { name: 'Search', exact: true })).toBeEnabled()
          const filteringCount = listRequests.length
          await page.clock.fastForward(2 * 60_000)
          expect(listRequests).toHaveLength(filteringCount)
          await page.keyboard.press('Escape')
          await expectDialogClosed(page, filters)
        }
        const added = await diagnosticLog(page, channel, last.id)
        const polled = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return (response.status() < 300 || response.status() >= 400) && url.pathname.replace(/\/$/, '') === '/api/log' && url.searchParams.get('channel') === String(channel)
        })
        await page.clock.fastForward(60_000)
        expect((await polled).ok()).toBe(true)
        await page.clock.runFor(1)
        const fresh = page.getByRole(role, { name: `Log Details #${added.id}`, exact: true })
        await expect(fresh).toBeVisible()
        await expect(fresh).toHaveClass(/usage-log-row-arrive/)
        await expect(existing).not.toHaveClass(/usage-log-row-arrive/)
        const lastListRequest = listRequests.at(-1)
        if (!lastListRequest) throw new Error('The refresh must issue a usage-log request')
        const params = new URL(lastListRequest).searchParams
        expect(Object.fromEntries(params)).toMatchObject({
          channel: String(channel), model_name: 'gpt-4o-mini', type: '2',
          p: '1', page_size: '20', user_scope: 'self', match_mode: 'exact',
        })
        expect(await page.evaluate(() => localStorage.getItem('usage-logs:auto-refresh'))).toBe('1m')
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
        await page.screenshot({ path: testInfo.outputPath(`r57-${view}-${theme}.png`), fullPage: true, animations: 'disabled' })
        await page.clock.runFor(1600)
        await expect(fresh).not.toHaveClass(/usage-log-row-arrive/)
        last = added

        // Reduced-motion uses the same real refresh; only its entrance marker is suppressed.
        await page.emulateMedia({ reducedMotion: 'reduce' })
        await chooseRefresh(page, '5 minutes')
        const quiet = await diagnosticLog(page, channel, last.id)
        const beforeFive = listRequests.length
        await page.clock.fastForward(5 * 60_000 - 1)
        expect(listRequests).toHaveLength(beforeFive)
        const fiveMinutePoll = page.waitForResponse((response) => (response.status() < 300 || response.status() >= 400) && new URL(response.url()).pathname.replace(/\/$/, '') === '/api/log')
        await page.clock.fastForward(1)
        expect((await fiveMinutePoll).ok()).toBe(true)
        await page.clock.runFor(1)
        const quietRow = page.getByRole(role, { name: `Log Details #${quiet.id}`, exact: true })
        await expect(quietRow).toBeVisible()
        await expect(quietRow).not.toHaveClass(/usage-log-row-arrive/)
        last = quiet
        await chooseRefresh(page, 'Off')
        const manual = await diagnosticLog(page, channel, last.id)
        const manuallyRefreshed = page.waitForResponse((response) => (response.status() < 300 || response.status() >= 400) && new URL(response.url()).pathname.replace(/\/$/, '') === '/api/log')
        await page.getByRole('button', { name: 'Refresh', exact: true }).click()
        await manuallyRefreshed
        await page.clock.runFor(1)
        await expect(page.getByRole(role, { name: `Log Details #${manual.id}`, exact: true })).not.toHaveClass(/usage-log-row-arrive/)
        last = manual
        await chooseRefresh(page, '5 minutes')
        await page.clock.resume()
        await page.reload()
        await expect(page.getByRole('combobox', { name: 'Auto refresh', exact: true })).toContainText('5 minutes')
        await chooseRefresh(page, 'Off')
      }
    }
  } finally {
    try {
      if (channel) await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
    } finally {
      await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
    }
  }
})
