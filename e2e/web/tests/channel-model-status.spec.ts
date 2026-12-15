import { expect, test } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'
import type { AddressInfo } from 'node:net'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

type ChannelUsageModel = {
  model_name: string
  enabled: boolean
  request_count: number
  prompt_tokens: number
  completion_tokens: number
  total_tokens: number
  last_used_at: number
  success_rate_windows?: Record<string, number>
}

type ChannelUsageDetail = {
  channel_id: number
  request_count: number
  total_tokens: number
  models: ChannelUsageModel[]
}

// A loopback OpenAI-compatible provider. Every accepted request succeeds, so
// the fixture never depends on auto-ban behaviour or retry policy.
function startProvider() {
  let calls = 0
  const provider = createServer((request, response) => {
    const chunks: Buffer[] = []
    request.on('data', (chunk: Buffer) => chunks.push(chunk))
    request.on('end', () => {
      if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
        response.writeHead(404).end()
        return
      }
      const body = JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}') as {
        model?: string
      }
      calls += 1
      response.writeHead(200, { 'Content-Type': 'application/json' })
      response.end(
        JSON.stringify({
          id: `r61-completion-${calls}`,
          object: 'chat.completion',
          created: 1_780_000_000,
          model: body.model,
          choices: [
            {
              index: 0,
              message: { role: 'assistant', content: 'r61 loopback reply' },
              finish_reason: 'stop',
            },
          ],
          usage: { prompt_tokens: 11, completion_tokens: 4, total_tokens: 15 },
        })
      )
    })
  })
  return { provider, calls: () => calls }
}

for (const viewport of [
  { width: 1440, height: 1000, touch: false },
  { width: 375, height: 844, touch: true },
]) {
  test.describe(`R61 channel model status ${viewport.width}px`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('shows the model-square status bars per model, scoped to this channel, beside the unchanged usage metrics', async ({
      page,
    }, testInfo) => {
      test.setTimeout(180_000)
      const { provider, calls } = startProvider()
      await new Promise<void>((resolve, reject) => {
        provider.once('error', reject)
        provider.listen(0, '127.0.0.1', resolve)
      })
      let channelId: number | undefined
      let otherChannelId: number | undefined
      try {
        await loginAsRoot(page)
        const address = provider.address() as AddressInfo
        const suffix = randomUUID().slice(0, 8)
        const channelName = `r61-status-${suffix}`
        const otherName = `r61-other-${suffix}`

        const createChannel = async (name: string, key: string, baseUrl: string) => {
          const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
            method: 'POST',
            data: {
              mode: 'single',
              channel: {
                name,
                type: 1,
                status: 1,
                key,
                // The second model is never called: it proves the status stays
                // per model inside one channel, not just per channel.
                models: 'r61-ok-model,r61-idle-model',
                group: 'default',
                base_url: baseUrl,
                setting: JSON.stringify({
                  supported_endpoints: ['chat'],
                  no_health_probes: true,
                }),
              },
            },
          })
          const id = created.data?.ids[0]
          if (!id) throw new Error(`The R61 channel fixture ${name} was not created`)
          return id
        }
        channelId = await createChannel(
          channelName,
          `r61-${suffix}`,
          `http://127.0.0.1:${address.port}`
        )
        // A sibling channel serves the same models but receives no traffic.
        otherChannelId = await createChannel(
          otherName,
          `r61-other-${suffix}`,
          'http://127.0.0.1:1'
        )

        const origin = new URL(page.url()).origin
        for (let attempt = 0; attempt < 2; attempt += 1) {
          const response = await page.request.post(`${origin}/pg/chat/completions`, {
            headers: { ...(await sessionHeaders(page)), Origin: origin },
            data: {
              model: 'r61-ok-model',
              group: 'default',
              stream: false,
              messages: [{ role: 'user', content: 'R61 browser fixture' }],
            },
            maxRetries: 0,
            maxRedirects: 0,
          })
          expect(response.ok()).toBe(true)
          await response.dispose()
        }
        expect(calls()).toBe(2)

        // The channel detail API is the contract the drawer renders. Live
        // samples are visible before the flush, so no interval is shortened.
        const detail = await apiRequest<ChannelUsageDetail>(
          page,
          `/api/channel/${channelId}/usage`
        )
        const okModel = detail.data?.models.find(
          (item) => item.model_name === 'r61-ok-model'
        )
        const idleModel = detail.data?.models.find(
          (item) => item.model_name === 'r61-idle-model'
        )
        expect(okModel?.request_count).toBe(2)
        expect(okModel?.success_rate_windows?.['24h']).toBe(100)
        expect(idleModel?.success_rate_windows).toBeUndefined()

        // The sibling channel has no traffic, so it reports no window at all.
        const sibling = await apiRequest<ChannelUsageDetail>(
          page,
          `/api/channel/${otherChannelId}/usage`
        )
        for (const model of sibling.data?.models ?? []) {
          expect(model.success_rate_windows).toBeUndefined()
        }

        await page.addInitScript(() => {
          localStorage.setItem('channels:view-mode', 'table')
          localStorage.setItem('channel-status-filter', 'all')
        })
        await page.goto(`/channels/?filter=${channelName}`)
        const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
        await expect(row).toBeVisible()
        await row.click()

        const dialog = page.getByRole('dialog', { name: channelName, exact: true })
        await expect(dialog).toBeVisible()
        const list = dialog.getByRole('list', { name: 'Model status' })
        await expect(list).toBeVisible()
        const rows = list.getByRole('listitem')
        await expect(rows).toHaveCount(2)

        const okRow = rows.filter({ hasText: 'r61-ok-model' })
        const idleRow = rows.filter({ hasText: 'r61-idle-model' })

        // Five bars for the sampled model, the same fixed strip as the square.
        const okStrip = okRow.getByRole('img', { name: 'Success rate' })
        await expect(okStrip).toBeVisible()
        const okBars = okStrip.locator('span')
        await expect(okBars).toHaveCount(5)
        const emerald = await page.evaluate(() => {
          const token = getComputedStyle(document.documentElement)
            .getPropertyValue('--color-emerald-500')
            .trim()
          const reference = document.createElement('span')
          reference.style.color = token
          document.body.append(reference)
          const color = getComputedStyle(reference).color
          reference.remove()
          return color
        })
        await expect(okBars.nth(0)).toHaveCSS('background-color', emerald)
        await expect(okBars.nth(1)).toHaveCSS('background-color', emerald)
        for (const bar of await okBars.all()) {
          const box = await bar.boundingBox()
          if (!box) throw new Error('Every status bar needs visible bounds')
          expect(Math.round(box.width)).toBeGreaterThanOrEqual(4)
          expect(Math.round(box.height)).toBeGreaterThanOrEqual(12)
        }
        // The model with no request of this channel keeps every slot unknown.
        const idleStrip = idleRow.getByRole('img', {
          name: 'No performance data available',
        })
        await expect(idleStrip).toBeVisible()
        for (const bar of await idleStrip.locator('span').all()) {
          await expect(bar).toHaveCSS('opacity', '0.2')
        }
        await expect(
          idleRow.getByRole('img', { name: 'Success rate' })
        ).toHaveCount(0)

        // The tooltip keeps the model square's five ordered windows.
        const tooltipTrigger = okRow.getByRole('button', {
          name: /^Success rate: /,
        })
        await expect(tooltipTrigger).toBeVisible()
        if (!viewport.touch) {
          await tooltipTrigger.hover()
          const tooltip = page.locator('[data-slot="tooltip-content"]')
          await expect(tooltip).toBeVisible()
          await expect(tooltip.getByRole('term')).toHaveText([
            '24h',
            '12h',
            '6h',
            '1h',
            '10min',
          ])
          await expect(tooltip.getByRole('definition')).toHaveText([
            '100.00%',
            '100.00%',
            '100.00%',
            'No data',
            'No data',
          ])
          await page.keyboard.press('Escape')
          await expect(tooltip).toHaveCount(0)
        }

        // The original per-model metrics survive beside the new status bars.
        for (const label of [
          'Input tokens',
          'Output tokens',
          'Total tokens',
          'Requests',
          'Last used',
        ]) {
          await expect(okRow.getByText(label, { exact: true })).toBeVisible()
        }

        // The drawer keeps the single body scroller it had before R61.
        const scrollables = await dialog.evaluate(
          (element) =>
            element.querySelectorAll(
              '.overflow-auto, .overflow-scroll, .overflow-y-auto, .overflow-y-scroll'
            ).length
        )
        expect(scrollables).toBe(1)
        const overflow = await dialog.evaluate((element) => ({
          scroll: element.scrollWidth,
          width: element.clientWidth,
        }))
        expect(overflow.scroll).toBeLessThanOrEqual(overflow.width + 1)

        await page.screenshot({
          path: testInfo.outputPath(`r61-channel-status-${viewport.width}.png`),
          fullPage: true,
        })
      } finally {
        const cleanupErrors: unknown[] = []
        for (const id of [channelId, otherChannelId]) {
          if (id === undefined) continue
          try {
            await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
          } catch (error) {
            cleanupErrors.push(error)
          }
        }
        try {
          await new Promise<void>((resolve, reject) =>
            provider.close((error) => (error ? reject(error) : resolve()))
          )
        } catch (error) {
          cleanupErrors.push(error)
        }
        if (cleanupErrors.length) {
          throw new AggregateError(
            cleanupErrors,
            'Failed to clean up the R61 channels and upstream fixture'
          )
        }
      }
    })
  })
}
