import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type LogRow = { id: number; request_id: string; channel: number; model_name: string }

async function chooseRefresh(page: Page, option: 'Off' | '1 minute' | '5 minutes') {
  await page.getByRole('combobox', { name: 'Auto refresh', exact: true }).click()
  await page.getByRole('option', { name: option, exact: true }).click()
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
        await page.evaluate(({ mode, selectedTheme }) => {
          localStorage.setItem('usage-logs:auto-refresh', 'off')
          localStorage.setItem('usage-logs:mobile-view-mode', mode)
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
        }, { mode: view === 'card' ? 'card' : 'compact', selectedTheme: theme })
        const query = new URLSearchParams({
          channel: String(channel), model: 'gpt-4o-mini', type: '2',
          user_scope: 'self', pageSize: '20', match: 'exact',
          // Explicit range keeps clock advances from changing the predicate.
          startTime: String(Date.now() - 86_400_000), endTime: String(Date.now() + 86_400_000),
        })
        await page.goto(`/usage-logs/common?${query}`)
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
        const added = await diagnosticLog(page, channel, last.id)
        const polled = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname.replace(/\/$/, '') === '/api/log' && url.searchParams.get('channel') === String(channel)
        })
        await page.clock.fastForward(60_000)
        expect((await polled).ok()).toBe(true)
        await page.clock.runFor(1)
        const fresh = page.getByRole(role, { name: `Log Details #${added.id}`, exact: true })
        await expect(fresh).toBeVisible()
        await expect(fresh).toHaveClass(/usage-log-row-arrive/)
        await expect(existing).not.toHaveClass(/usage-log-row-arrive/)
        const params = new URL(listRequests.at(-1)!).searchParams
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
        const fiveMinutePoll = page.waitForResponse((response) => new URL(response.url()).pathname.replace(/\/$/, '') === '/api/log')
        await page.clock.fastForward(1)
        expect((await fiveMinutePoll).ok()).toBe(true)
        await page.clock.runFor(1)
        const quietRow = page.getByRole(role, { name: `Log Details #${quiet.id}`, exact: true })
        await expect(quietRow).toBeVisible()
        await expect(quietRow).not.toHaveClass(/usage-log-row-arrive/)
        last = quiet
        await chooseRefresh(page, 'Off')
        const manual = await diagnosticLog(page, channel, last.id)
        const manuallyRefreshed = page.waitForResponse((response) => new URL(response.url()).pathname.replace(/\/$/, '') === '/api/log')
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
