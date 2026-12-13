import { createServer } from 'node:http'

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

type RankingUsage = {
  model_name: string
  period: string
  start_time: number
  end_time: number
  totals: { requests: number; tokens: number }
  users: Array<{ display_name: string; tokens: number; requests: number }>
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
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: `r50-periods-${testInfo.testId}`,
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
        await option.click()
        await expect
          .poll(() => new URL(page.url()).searchParams.get('period'))
          .toBe(period)
        await expect(selector).toHaveText(label)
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
          coverage: { start_timestamp: number; end_timestamp: number }
        }
        expect(ranking.success).toBe(true)
        const ranked = ranking.data.models.find(
          (row) => row.model_name === model
        )
        expect(ranked?.total_tokens).toBeGreaterThanOrEqual(17)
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
        await page.getByRole('button', { name: model, exact: true }).click()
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
          const seconds = {
            rolling_24h: 24 * 3600,
            rolling_7d: 7 * 24 * 3600,
            rolling_30d: 30 * 24 * 3600,
            rolling_365d: 365 * 24 * 3600,
          }[period]
          expect(usage.data.end_time - usage.data.start_time).toBe(seconds)
          expect(usage.data.start_time).toBeGreaterThanOrEqual(
            ranking.coverage.start_timestamp
          )
          expect(usage.data.start_time - ranking.coverage.start_timestamp).toBe(
            usage.data.end_time - ranking.coverage.end_timestamp
          )
        } else {
          expect(usage.data.start_time).toBe(ranking.coverage.start_timestamp)
        }
        expect(usage.data.end_time).toBeGreaterThanOrEqual(
          ranking.coverage.end_timestamp
        )
        expect(usage.data.totals.tokens).toBe(ranked?.total_tokens)
        expect(usage.data.totals.requests).toBeGreaterThanOrEqual(1)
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

        if (period === 'all') {
          await expect(
            page.getByText('Trending up', { exact: true })
          ).toHaveCount(0)
          await expect(
            page.getByText('Trending down', { exact: true })
          ).toHaveCount(0)
        }
        if (period === 'calendar_month' || period === 'rolling_7d') {
          await page.screenshot({
            path: testInfo.outputPath(`rankings-${period}-${width}.png`),
            fullPage: true,
          })
        }
      }

      await selector.focus()
      await page.keyboard.press('Enter')
      await expect(page.getByRole('listbox')).toBeVisible()
      await page.keyboard.press('Home')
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
  ]) {
    const loaded = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return (
        url.pathname === '/api/rankings' &&
        url.searchParams.get('period') === canonical
      )
    })
    await page.goto(`/rankings?period=${legacy}`)
    expect((await loaded).ok()).toBe(true)
    await expect(
      page.getByRole('combobox', { name: 'Period', exact: true })
    ).toHaveText(label)
  }
})
