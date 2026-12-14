import { spawn, spawnSync, type ChildProcess } from 'node:child_process'
import { once } from 'node:events'
import { mkdtemp, rm } from 'node:fs/promises'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'

import { expect, test, type Page } from '@playwright/test'

import globalSetup from '../global-setup'
import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const model = 'gpt-4o-mini-2024-07-18'
const period = 'rolling_7d'

// The isolated store needs the built binary. Without one, run the suite
// against a development server instead of guessing a shared database.
test.skip(
  !process.env.E2E_APP_BINARY,
  'The isolated ranking fixture launches the built application binary'
)

async function listenOnLoopback(server: Server): Promise<number> {
  server.listen(0, '127.0.0.1')
  await once(server, 'listening')
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('No loopback port')
  return address.port
}

async function closeServer(server: Server) {
  await new Promise<void>((done, reject) =>
    server.close((error) => (error ? reject(error) : done()))
  )
}

// start-server.ts forwards SIGTERM on POSIX. Windows cannot deliver it to the
// launcher's own child, so end that process tree explicitly and keep the
// temporary store removable.
function stopLauncher(server: ChildProcess) {
  if (server.exitCode !== null || server.signalCode !== null) return
  if (process.platform === 'win32' && server.pid) {
    spawnSync('taskkill', ['/pid', String(server.pid), '/T', '/F'], {
      stdio: 'ignore',
    })
    return
  }
  server.kill('SIGTERM')
}

// Rankings cache by period for five minutes. Launch the suite's real server
// with a fresh store per attempt so neither this row nor its cached snapshot
// can affect the periods spec, regardless of file order or retries.
const rowTest = test.extend<{ rankingPage: Page }>({
  rankingPage: async ({ browser }, use, testInfo) => {
    const binary = process.env.E2E_APP_BINARY
    if (!binary) throw new Error('The isolated ranking fixture needs E2E_APP_BINARY')
    const reservation = createServer()
    const port = await listenOnLoopback(reservation)
    await closeServer(reservation)
    const baseURL = `http://127.0.0.1:${port}`
    const launcher = fileURLToPath(new URL('../start-server.ts', import.meta.url))
    const dir = await mkdtemp(join(tmpdir(), 'ranking-row-'))
    const server = spawn('bun', [launcher], {
      cwd: dir,
      stdio: 'ignore',
      env: {
        ...process.env,
        E2E_APP_BINARY: resolve(binary),
        E2E_SQLITE_PATH: join(dir, 'row.sqlite'),
        HOST: '127.0.0.1',
        PORT: String(port),
      },
    })
    const closed = new Promise<void>((done) => server.once('close', () => done()))
    try {
      await once(server, 'spawn')
      await expect
        .poll(
          async () => {
            if (server.exitCode !== null || server.signalCode !== null) {
              throw new Error('The isolated ranking gateway exited before setup')
            }
            try {
              const status = await fetch(`${baseURL}/api/setup`)
              return await status.json()
            } catch {
              return null
            }
          },
          { timeout: 60_000 }
        )
        .toMatchObject({ success: true, data: { status: false } })

      const original = process.env.E2E_BASE_URL
      try {
        process.env.E2E_BASE_URL = baseURL
        await globalSetup(testInfo.config)
      } finally {
        if (original === undefined) delete process.env.E2E_BASE_URL
        else process.env.E2E_BASE_URL = original
      }
      const context = await browser.newContext({ baseURL, locale: 'en-US' })
      try {
        const page = await context.newPage()
        await loginAsRoot(page)
        await use(page)
      } finally {
        await context.close()
      }
    } finally {
      stopLauncher(server)
      await closed
      await rm(dir, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })
    }
  },
})

async function seedRankingRow(page: Page) {
  // Only the upstream transport is a fixture. The channel diagnostic writes
  // the real usage record that the leaderboard reads.
  const upstream = createServer((request, response) => {
    request.resume()
    if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
      response.writeHead(404).end()
      return
    }
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(JSON.stringify({
      id: 'ranking-row', object: 'chat.completion', model,
      created: Math.floor(Date.now() / 1000),
      choices: [{ index: 0, message: { role: 'assistant', content: 'ok' }, finish_reason: 'stop' }],
      usage: {
        prompt_tokens: 12, completion_tokens: 5, total_tokens: 17,
        prompt_tokens_details: { cached_tokens: 4 },
      },
    }))
  })
  const port = await listenOnLoopback(upstream)
  try {
    const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: 'ranking-row', type: 1, status: 1, group: 'default', models: model,
          key: 'ranking-row-loopback-fixture', base_url: `http://127.0.0.1:${port}`,
          setting: JSON.stringify({ supported_endpoints: ['chat'] }),
        },
      },
    })
    const id = channel.data?.ids[0]
    if (!id) throw new Error('The ranking fixture channel was not created')
    await apiRequest(page, `/api/channel/test/${id}`, {
      params: { model, endpoint_type: 'openai', stream: false },
    })
    await expect
      .poll(
        async () => {
          const usage = await apiRequest<{ totals: { requests: number; tokens: number } }>(
            page, '/api/rankings/model-usage', { params: { model, period } }
          )
          return usage.data?.totals
        },
        { timeout: 30_000 }
      )
      .toMatchObject({ tokens: 17, requests: 1 })
  } finally {
    await closeServer(upstream)
  }
}

rowTest.describe.configure({ timeout: 120_000 })

rowTest('a long model name opens the correct drawer beside token and cache totals at 375px and 1440px', async ({ rankingPage: page }, testInfo) => {
  await seedRankingRow(page)
  for (const width of [375, 1440]) {
    await page.setViewportSize({ width, height: 1000 })
    await page.goto(`/rankings?period=${period}`)
    const action = page.getByRole('button', { name: model, exact: true })
    const row = page.getByRole('listitem').filter({ has: action })
    await expect(action).toBeVisible()
    await action.evaluate((button) => button.scrollIntoView({ block: 'center' }))
    await expect(row.getByText('17 tokens', { exact: true })).toBeVisible()
    for (const [label, value] of [['Cache Read', '4'], ['Cache Write', '0']]) {
      const term = row.getByText(label, { exact: true })
      await expect(term).toBeVisible()
      const count = term.locator('..').getByTitle(value, { exact: true })
      await expect(count).toBeVisible()
      await expect(count).toHaveText(value)
    }
    // The name column must contain the whole action, and the action must not
    // reach under the token/cache column: that overlap made a centre click
    // land on the numeric column. jsdom asserts the classes; this asserts
    // the real geometry without forcing or coordinate-specific clicks.
    await expect
      .poll(() =>
        action.evaluate((button) => {
          const column = button.parentElement!
          const totals = column.nextElementSibling!
          const bounds = button.getBoundingClientRect()
          const columnBounds = column.getBoundingClientRect()
          const totalsBounds = totals.getBoundingClientRect()
          const hit = document.elementFromPoint(
            bounds.left + bounds.width / 2, bounds.top + bounds.height / 2
          )
          return {
            insideColumn: bounds.left >= columnBounds.left - 1 &&
              bounds.right <= columnBounds.right + 1,
            clearsTotals: columnBounds.right <= totalsBounds.left + 1,
            centerHitsButton: button.contains(hit),
          }
        })
      )
      .toEqual({ insideColumn: true, clearsTotals: true, centerHitsButton: true })
    await expect(action).toHaveCSS('text-overflow', 'ellipsis')
    await row.screenshot({ path: testInfo.outputPath(`ranking-row-${width}.png`) })

    const [response] = await Promise.all([
      page.waitForResponse((result) => {
        const url = new URL(result.url())
        return url.pathname === '/api/rankings/model-usage' &&
          url.searchParams.get('model') === model &&
          url.searchParams.get('period') === period
      }),
      action.click(),
    ])
    expect(response.ok()).toBe(true)
    expect(await response.json()).toMatchObject({
      success: true,
      data: { model_name: model, period, totals: { requests: 1, tokens: 17 } },
    })

    const drawer = page.getByRole('dialog', { name: model, exact: true })
    const sheets = page.locator('[data-slot="sheet-content"], [data-slot="sheet-overlay"]')
    await expect(drawer.getByText('root', { exact: true })).toBeVisible()
    await expect(drawer.getByText('Tokens', { exact: true }).locator('..')).toContainText('17')
    await drawer.getByRole('button', { name: 'Close', exact: true }).click()
    await expect(sheets).toHaveCount(0)
    await action.focus()
    await expect(action).toBeFocused()
    await page.keyboard.press('Enter')
    await expect(drawer.getByText('root', { exact: true })).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(sheets).toHaveCount(0)
  }
})
