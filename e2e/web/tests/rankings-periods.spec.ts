import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { join } from 'node:path'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const periods = [
  ['calendar_today', 'Today'],
  ['calendar_week', 'This week'],
  ['calendar_month', 'This month'],
  ['calendar_year', 'This year'],
  ['rolling_24h', 'Last 24 hours'],
  ['rolling_7d', 'Last 7 days'],
  ['rolling_30d', 'Last 30 days'],
  ['rolling_365d', 'Last 365 days'],
  ['all', 'All time'],
] as const

// The worker and gateway inherit the same TZ. Keep the browser in a different
// zone from the CI site so browser-local boundaries cannot pass as site dates.
test.use({ timezoneId: 'UTC' })

type RankingPeriod = (typeof periods)[number][0]
type Coverage = { start_timestamp: number; end_timestamp: number }

const rollingSeconds = {
  rolling_24h: 24 * 3600,
  rolling_7d: 7 * 24 * 3600,
  rolling_30d: 30 * 24 * 3600,
  rolling_365d: 365 * 24 * 3600,
} as const

function expectCalendarWindow(
  period: Extract<RankingPeriod, `calendar_${string}`>,
  bounds: Coverage
) {
  // Validate the actual snapshot, not the runner's current time: a cached
  // response and the live drawer can have different end timestamps.
  const start = new Date(bounds.start_timestamp * 1000)
  const end = new Date(bounds.end_timestamp * 1000)
  expect(bounds.start_timestamp).toBeGreaterThan(0)
  expect(bounds.start_timestamp).toBeLessThanOrEqual(bounds.end_timestamp)
  if (process.env.GITHUB_ACTIONS === 'true') {
    // Kathmandu midnight is 18:15 UTC. Don't let an unpinned UTC job pass.
    expect([start.getUTCHours(), start.getUTCMinutes()]).toEqual([18, 15])
  }
  expect([start.getHours(), start.getMinutes(), start.getSeconds()]).toEqual([
    0, 0, 0,
  ])
  if (period === 'calendar_today') {
    expect(start.toDateString()).toBe(end.toDateString())
  } else if (period === 'calendar_week') {
    expect(start.getDay()).toBe(1)
    const nextMonday = new Date(start)
    nextMonday.setDate(start.getDate() + 7)
    expect(end.getTime()).toBeLessThan(nextMonday.getTime())
  } else {
    expect(start.getDate()).toBe(1)
    expect(start.getFullYear()).toBe(end.getFullYear())
    expect(start.getMonth()).toBe(
      period === 'calendar_year' ? 0 : end.getMonth()
    )
  }
}

type RankingUsage = {
  model_name: string
  period: string
  start_time: number
  end_time: number
  totals: { requests: number; tokens: number }
  users: Array<{ display_name: string; tokens: number; requests: number }>
}

type RelayEvidence = {
  origin: string
  channel: number
  channel_name: string
  request_id: string
  received: Array<{ path: string; authorization: string | undefined }>
}

test('rankings periods retain real usage, model drawer and reload selection at desktop and 375px', async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000)
  // A dated built-in model avoids editing prices or fabricating usage rows.
  // Only the upstream transport is a fixture; management, diagnostics,
  // statistics, rankings and the browser drawer use the real application.
  const model = 'gpt-4o-mini-2024-07-18'
  const credential = 'r50-loopback-fixture-credential'
  const received: Array<{ path: string; authorization: string | undefined }> =
    []
  const provider = createServer((request, response) => {
    received.push({
      path: request.url ?? '',
      authorization: request.headers.authorization,
    })
    request.resume()
    request.on('end', () => {
      if (request.url !== '/v1/chat/completions' || request.method !== 'POST') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(
        JSON.stringify({
          id: 'r50-ranking-usage',
          object: 'chat.completion',
          created: Math.floor(Date.now() / 1000),
          model,
          choices: [
            {
              index: 0,
              message: { role: 'assistant', content: 'ranking fixture reply' },
              finish_reason: 'stop',
            },
          ],
          usage: {
            prompt_tokens: 12,
            completion_tokens: 5,
            total_tokens: 17,
            prompt_tokens_details: { cached_tokens: 4 },
          },
        })
      )
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  let channelId: number | undefined
  try {
    await loginAsRoot(page)
    const address = provider.address()
    if (!address || typeof address === 'string') {
      throw new Error('The ranking fixture needs a loopback port')
    }
    const channelName = `r50-periods-${testInfo.testId}`
    const evidencePath = join(
      testInfo.project.outputDir,
      `r50-relay-${encodeURIComponent(testInfo.testId)}.json`
    )
    const before = await apiRequest<RankingUsage>(
      page,
      '/api/rankings/model-usage',
      { params: { model, period: 'all' } }
    )
    let evidence: RelayEvidence
    if (testInfo.retry > 0 && before.data?.totals.requests === 1) {
      // The application survives Playwright retries, including durable usage
      // and its five-minute ranking snapshots. Reuse only this test's proven
      // relay instead of adding a second occurrence behind the old snapshot.
      evidence = JSON.parse(await readFile(evidencePath, 'utf8')) as RelayEvidence
      expect(evidence.origin).toBe(new URL(page.url()).origin)
      expect(evidence.channel_name).toBe(channelName)
      expect(evidence.channel).toBeGreaterThan(0)
      expect(evidence.request_id).not.toBe('')
      expect(evidence.received).toEqual([
        { path: '/v1/chat/completions', authorization: `Bearer ${credential}` },
      ])
      expect(before.data.totals).toMatchObject({ tokens: 17, requests: 1 })
      expect(received).toEqual([])
    } else {
      // A first attempt must start without usage for this dedicated model.
      // Pre-existing or duplicated usage is pollution, never a passing fixture.
      expect(before.data?.totals).toMatchObject({ tokens: 0, requests: 0 })
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name: channelName,
            type: 1,
            status: 1,
            key: credential,
            models: model,
            group: 'default',
            base_url: `http://127.0.0.1:${address.port}`,
            setting: JSON.stringify({ supported_endpoints: ['chat'] }),
          },
        },
      })
      channelId = created.data?.ids[0]
      if (!channelId) {
        throw new Error('The ranking fixture channel was not created')
      }
      await apiRequest(page, `/api/channel/test/${channelId}`, {
        params: { model, endpoint_type: 'openai', stream: false },
      })
      expect(received).toEqual([
        { path: '/v1/chat/completions', authorization: `Bearer ${credential}` },
      ])
      const recorded = await apiRequest<{
        items: Array<{ request_id: string; channel: number }>
        total: number
      }>(page, '/api/log/', {
        params: {
          channel: channelId, type: 2, model_name: model, match_mode: 'exact',
        },
      })
      expect(recorded.data?.total).toBe(1)
      expect(recorded.data?.items).toHaveLength(1)
      const log = recorded.data?.items[0]
      if (!log?.request_id) {
        throw new Error('The real ranking relay needs a recorded request id')
      }
      evidence = {
        origin: new URL(page.url()).origin,
        channel: channelId,
        channel_name: channelName,
        request_id: log.request_id,
        received,
      }
      await mkdir(testInfo.project.outputDir, { recursive: true })
      await writeFile(evidencePath, JSON.stringify(evidence))
    }
    const verified = await apiRequest<{
      items: Array<{
        request_id: string
        channel: number
        model_name: string
        token_name: string
        username: string
        prompt_tokens: number
        completion_tokens: number
      }>
      total: number
    }>(page, '/api/log/', {
      params: { request_id: evidence.request_id, type: 2, match_mode: 'exact' },
    })
    expect(verified.data?.total).toBe(1)
    expect(verified.data?.items).toEqual([
      expect.objectContaining({
        request_id: evidence.request_id,
        channel: evidence.channel,
        model_name: model,
        token_name: 'Model test',
        username: 'root',
        prompt_tokens: 12,
        completion_tokens: 5,
      }),
    ])
    await expect
      .poll(async () => {
        const usage = await apiRequest<RankingUsage>(
          page, '/api/rankings/model-usage',
          { params: { model, period: 'all' } }
        )
        return usage.data?.totals
      })
      .toMatchObject({ tokens: 17, requests: 1 })
    await testInfo.attach('real-relay-fixture', {
      path: evidencePath,
      contentType: 'application/json',
    })

    // Every ranking cache is first read after the real usage was recorded.
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 1000 })
      const loaded = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return (
          url.pathname === '/api/rankings' &&
          url.searchParams.get('period') === 'rolling_7d'
        )
      })
      await page.goto('/rankings')
      expect((await loaded).ok()).toBe(true)
      await expect(
        page.getByRole('heading', { name: 'Rankings', exact: true })
      ).toBeVisible()
      const selector = page.getByRole('combobox', {
        name: 'Period',
        exact: true,
      })
      await expect(selector).toHaveText('Last 7 days')

      for (const [period, label] of periods) {
        await selector.click()
        await expect(page.getByRole('option')).toHaveCount(9)
        const option = page.getByRole('option', { name: label, exact: true })
        await expect(option).toBeVisible()
        const selected = page
          .waitForResponse((response) => {
            const url = new URL(response.url())
            return (
              url.pathname === '/api/rankings' &&
              url.searchParams.get('period') === period
            )
          })
          .then(async (response) => {
            expect(response.ok()).toBe(true)
            return response.json()
          })
        await option.click()
        await expect
          .poll(() => new URL(page.url()).searchParams.get('period'))
          .toBe(period)
        await expect(selector).toHaveText(label)
        // Finish consuming the selection request before navigating away from
        // its document, so the reload waiter cannot capture its old response.
        expect((await selected).success).toBe(true)
        const reloaded = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return (
            url.pathname === '/api/rankings' &&
            url.searchParams.get('period') === period
          )
        })
        await page.reload()
        const response = await reloaded
        expect(response.ok()).toBe(true)
        const ranking = (await response.json()) as {
          success: boolean
          data: { models: Array<{ model_name: string; total_tokens: number }> }
          coverage: Coverage
          previous_coverage: Coverage
        }
        expect(ranking.success).toBe(true)
        const current = ranking.coverage
        const previous = ranking.previous_coverage
        expect(current.end_timestamp).toBeGreaterThan(0)
        if (period === 'all') {
          expect(current.start_timestamp).toBe(0)
          expect(previous).toMatchObject({ start_timestamp: 0, end_timestamp: 0 })
        } else {
          expect(previous.end_timestamp).toBe(current.start_timestamp - 1)
        }
        const ranked = ranking.data.models.find(
          (row) => row.model_name === model
        )
        expect(ranked?.total_tokens).toBe(17)
        await expect(selector).toHaveText(label)
        await expect(
          page.getByText(`Token usage by model · ${label}`, { exact: true })
        ).toBeVisible()
        await expect(
          page.getByText(`Token share by model author · ${label}`, {
            exact: true,
          })
        ).toBeVisible()
        await expect(
          page.getByText('Unable to load rankings', { exact: true })
        ).toHaveCount(0)
        await expect
          .poll(() =>
            page.evaluate(
              () => document.documentElement.scrollWidth <= window.innerWidth
            )
          )
          .toBe(true)

        const drawerLoaded = page.waitForResponse((result) => {
          const url = new URL(result.url())
          return (
            url.pathname === '/api/rankings/model-usage' &&
            url.searchParams.get('period') === period &&
            url.searchParams.get('model') === model
          )
        })
        const modelButton = page.getByRole('button', {
          name: model,
          exact: true,
        })
        // At 375px, reloading retains the previous scroll position. The first
        // leaderboard row can then sit underneath the fixed navigation bar;
        // center it in the viewport before using a normal, actionable click.
        await modelButton.evaluate((element) =>
          element.scrollIntoView({ block: 'center' })
        )
        await modelButton.click()
        const drawerResponse = await drawerLoaded
        expect(drawerResponse.ok()).toBe(true)
        const usage = (await drawerResponse.json()) as {
          success: boolean
          data: RankingUsage
        }
        expect(usage.success).toBe(true)
        expect(usage.data).toMatchObject({ model_name: model, period })
        if (
          period === 'rolling_24h' || period === 'rolling_7d' ||
          period === 'rolling_30d' || period === 'rolling_365d'
        ) {
          const seconds = rollingSeconds[period]
          expect(current.end_timestamp - current.start_timestamp).toBe(seconds)
          expect(previous.start_timestamp).toBe(
            current.start_timestamp - seconds
          )
          expect(usage.data.end_time - usage.data.start_time).toBe(seconds)
          expect(usage.data.start_time).toBeGreaterThanOrEqual(
            ranking.coverage.start_timestamp
          )
          expect(usage.data.start_time - ranking.coverage.start_timestamp).toBe(
            usage.data.end_time - ranking.coverage.end_timestamp
          )
        } else {
          expect(usage.data.start_time).toBe(ranking.coverage.start_timestamp)
          if (period !== 'all') {
            expectCalendarWindow(period, current)
            expectCalendarWindow(period, previous)
          }
        }
        expect(usage.data.end_time).toBeGreaterThanOrEqual(
          ranking.coverage.end_timestamp
        )
        expect(usage.data.totals.tokens).toBe(ranked?.total_tokens)
        expect(usage.data.totals.requests).toBe(1)
        expect(usage.data.users).toContainEqual(
          expect.objectContaining({
            display_name: 'root',
            tokens: usage.data.totals.tokens,
          })
        )
        const drawer = page.getByRole('dialog', { name: model, exact: true })
        await expect(drawer).toBeVisible()
        await expect(drawer.getByText('root', { exact: true })).toBeVisible()
        await expect(
          drawer.getByText('Tokens', { exact: true }).locator('..')
        ).toContainText(String(usage.data.totals.tokens))
        await expect(
          drawer.getByText('Requests', { exact: true }).locator('..')
        ).toContainText(String(usage.data.totals.requests))
        await expect
          .poll(() =>
            drawer.evaluate(
              (element) => element.scrollWidth <= element.clientWidth
            )
          )
          .toBe(true)
        await drawer.getByRole('button', { name: 'Close', exact: true }).click()
        await expect(drawer).toHaveCount(0)
        await expect(
          page.locator('[data-slot="sheet-content"], [data-slot="sheet-overlay"]')
        ).toHaveCount(0)

        if (period === 'calendar_today') {
          await test.step('Today selection and drawer re-entry revalidate', async () => {
            await selector.click()
            await page.getByRole('option', { name: 'Last 7 days', exact: true }).click()
            await expect(selector).toHaveText('Last 7 days')
            await expect(modelButton).toBeVisible()
            const selectedAgain = page.waitForResponse((result) =>
              result.url() === response.url()
            )
            await selector.click()
            await page.getByRole('option', { name: 'Today', exact: true }).click()
            expect((await selectedAgain).ok()).toBe(true)
            await expect(selector).toHaveText('Today')
            const drawerAgain = page.waitForResponse((result) =>
              result.url() === drawerResponse.url()
            )
            await modelButton.evaluate((element) =>
              element.scrollIntoView({ block: 'center' })
            )
            await modelButton.click()
            const reopened = await drawerAgain
            expect(reopened.ok()).toBe(true)
            expect((await reopened.json()).data).toMatchObject({
              model_name: model, period, totals: { tokens: 17, requests: 1 },
            })
            await expect(drawer.getByText('root', { exact: true })).toBeVisible()
            await drawer.getByRole('button', { name: 'Close', exact: true }).click()
            await expect(drawer).toHaveCount(0)
          })
        }

        if (period === 'all') {
          await expect(
            page.getByText('Trending up', { exact: true })
          ).toHaveCount(0)
          await expect(
            page.getByText('Trending down', { exact: true })
          ).toHaveCount(0)
        }
        if (period === 'calendar_month' || period === 'rolling_7d') {
          await page.evaluate(() => window.scrollTo({ top: 0, behavior: 'instant' }))
          await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0)
          await page.screenshot({
            animations: 'disabled',
            path: testInfo.outputPath(`rankings-${period}-${width}.png`),
            fullPage: true,
          })
        }
      }

      await selector.focus()
      await page.keyboard.press('Enter')
      const list = page.getByRole('listbox')
      await expect(list).toBeVisible()
      // The popup can still be opening when the listbox first becomes visible.
      await expect(page.locator('[data-slot="select-content"][data-starting-style]')).toHaveCount(0)
      await expect(list.getByRole('option', { name: 'All time', exact: true })).toBeFocused()
      // Move from the selected final option through the full list with real
      // combobox keyboard input. In the failed trace, Home left the URL on
      // `all`, so walk the options with the select's supported arrow keys.
      for (let index = 0; index < periods.length - 1; index++) {
        await page.keyboard.press('ArrowUp')
        const name = periods[periods.length - 2 - index][1]
        await expect(list.getByRole('option', { name, exact: true })).toBeFocused()
      }
      await page.keyboard.press('Enter')
      await expect
        .poll(() => new URL(page.url()).searchParams.get('period'))
        .toBe('calendar_today')
      await expect(selector).toHaveText('Today')
    }
  } finally {
    try {
      if (channelId !== undefined) {
        await apiRequest(page, `/api/channel/${channelId}`, {
          method: 'DELETE',
        })
      }
    } finally {
      await new Promise<void>((resolve, reject) =>
        provider.close((error) => (error ? reject(error) : resolve()))
      )
    }
  }
})

test('old rankings URLs keep their rolling meaning instead of becoming calendar windows', async ({
  page,
}) => {
  await loginAsRoot(page)
  for (const [legacy, canonical, label] of [
    ['today', 'rolling_24h', 'Last 24 hours'],
    ['week', 'rolling_7d', 'Last 7 days'],
    ['month', 'rolling_30d', 'Last 30 days'],
    ['year', 'rolling_365d', 'Last 365 days'],
  ] as const) {
    const loaded = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return (
        url.pathname === '/api/rankings' &&
        url.searchParams.get('period') === canonical
      )
    })
    await page.goto(`/rankings?period=${legacy}`)
    const response = await loaded
    expect(response.ok()).toBe(true)
    const ranking = (await response.json()) as {
      success: boolean
      coverage: Coverage
    }
    expect(ranking.success).toBe(true)
    expect(
      ranking.coverage.end_timestamp - ranking.coverage.start_timestamp
    ).toBe(rollingSeconds[canonical])
    await expect(
      page.getByRole('combobox', { name: 'Period', exact: true })
    ).toHaveText(label)
  }
})
