import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'

import { expect, test, type BrowserContext, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

// R64: the administrator-only `other.admin_info.upstream_error` field. The
// provider's own refusal is captured before the gateway projects the client
// text, so every assertion here compares the captured admin copy with the safe
// user copy instead of trusting a synthesized list response.
type LogRow = {
  id: number
  request_id: string
  channel: number
  model_name: string
  type: number
  other: string
}

type UpstreamError = {
  status: number
  code?: string
  type?: string
  message?: string
  body?: string
}

const REFUSAL_BODY = JSON.stringify({
  error: {
    type: 'rate_limit_error',
    code: 'rate_limit_exceeded',
    message: 'Too many requests from this key',
  },
})
function startRefusingProvider(): Promise<{
  baseURL: string
  close: () => Promise<void>
}> {
  const provider = createServer((request, response) => {
    request.resume()
    request.on('end', () => {
      if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
        response.writeHead(404).end()
        return
      }
      response.writeHead(429, {
        'Content-Type': 'application/json',
        'Retry-After': '1',
      })
      response.end(REFUSAL_BODY)
    })
  })
  return new Promise((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', () => {
      const address = provider.address()
      if (!address || typeof address === 'string') {
        reject(new Error('The refusing provider needs a loopback port'))
        return
      }
      resolve({
        baseURL: `http://127.0.0.1:${address.port}`,
        close: () =>
          new Promise<void>((done, fail) =>
            provider.close((error) => (error ? fail(error) : done()))
          ),
      })
    })
  })
}

async function createRefusingChannel(
  page: Page,
  baseURL: string
): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name: `r64-refusal-${randomUUID().slice(0, 8)}`,
        type: 1,
        status: 1,
        key: 'r64-refusing-upstream',
        models: 'gpt-4o-mini',
        group: 'default',
        base_url: baseURL,
      },
    },
  })
  const channel = created.data?.ids[0]
  if (!channel) throw new Error('The refusing channel must exist')
  return channel
}

// A real admitted request through the channel diagnostic reaches the same
// RelayErrorHandler capture point as production relay traffic. The refusal
// makes that attempt write a genuine type-5 error log.
async function recordRefusal(page: Page, channel: number): Promise<LogRow> {
  await apiRequest(page, `/api/channel/test/${channel}`, {
    params: { model: 'gpt-4o-mini', endpoint_type: 'openai', stream: false },
  })
  let recorded: LogRow | undefined
  await expect
    .poll(
      async () => {
        const response = await apiRequest<{ items: LogRow[] }>(
          page,
          '/api/log/',
          { params: { channel, type: 5, p: 1, page_size: 20 } }
        )
        recorded = response.data?.items.find(
          (row) => row.channel === channel && row.model_name === 'gpt-4o-mini'
        )
        return recorded?.id ?? 0
      },
      { message: 'the refusal must persist a real type-5 error log' }
    )
    .toBeGreaterThan(0)
  if (!recorded) throw new Error('The refusal did not persist an error log')
  return recorded
}

function adminUpstreamError(log: LogRow): UpstreamError | undefined {
  const other = JSON.parse(log.other) as {
    admin_info?: { upstream_error?: UpstreamError }
  }
  return other.admin_info?.upstream_error
}

async function openLogDetails(page: Page, logId: number) {
  const row = page.getByRole('row', {
    name: `Log Details #${logId}`,
    exact: true,
  })
  await expect(row).toBeVisible()
  await row.click()
  const detail = page.getByRole('dialog', { name: /Log Details/ })
  await expect(detail).toBeVisible()
  return detail
}

test.describe('R64 upstream refusal is administrator-only', () => {
  test.use({ viewport: { width: 1440, height: 1000 } })

  test('shows the captured provider refusal in the admin usage-log detail without disturbing the list', async ({
    page,
  }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    const provider = await startRefusingProvider()
    let channel: number | undefined
    try {
      channel = await createRefusingChannel(page, provider.baseURL)
      const log = await recordRefusal(page, channel)
      // The backend contract is the fixture: the provider's own status, code,
      // type, message and bounded body were recorded for administrators.
      expect(adminUpstreamError(log)).toMatchObject({
        status: 429,
        code: 'rate_limit_exceeded',
        type: 'rate_limit_error',
        message: expect.stringContaining('Too many requests'),
      })
      expect(adminUpstreamError(log)?.body ?? '').toContain(
        'rate_limit_exceeded'
      )

      await page.goto(`/usage-logs/common?channel=${channel}&type=5`)
      // Existing list features keep working alongside the new section.
      await expect(
        page.getByRole('combobox', { name: 'Auto refresh', exact: true })
      ).toBeVisible()
      await expect(
        page.getByRole('button', { name: 'Export', exact: true })
      ).toBeVisible()

      const detail = await openLogDetails(page, log.id)
      const upstream = detail.getByRole('button', { name: /Upstream response/ })
      await expect(upstream).toHaveAttribute('aria-expanded', 'false')
      await expect(upstream).toContainText('HTTP 429')
      await upstream.click()
      await expect(upstream).toHaveAttribute('aria-expanded', 'true')
      await expect(detail.getByText('rate_limit_exceeded')).toBeVisible()
      await expect(detail.getByText('rate_limit_error')).toBeVisible()
      await expect(
        detail.getByText(/Too many requests from this key/)
      ).toBeVisible()
      await expect(detail.getByText(REFUSAL_BODY)).toBeVisible()
      // The safe gateway copy keeps its own section; the provider refusal never
      // replaces it.
      await expect(
        detail.getByRole('button', { name: /Gateway response/ })
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath('r64-admin-usage-log-detail.png'),
        fullPage: true,
      })

      await page.keyboard.press('Escape')
      await expect(detail).toHaveCount(0)
    } finally {
      if (channel) {
        await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
      }
      await provider.close()
    }
  })

  test('opens the same refusal from the error-monitor evidence viewer', async ({
    page,
  }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    const provider = await startRefusingProvider()
    let channel: number | undefined
    try {
      channel = await createRefusingChannel(page, provider.baseURL)
      const log = await recordRefusal(page, channel)

      await page.goto('/usage-logs/errors')
      await expect(
        page.getByRole('heading', { name: 'Error Monitor', exact: true })
      ).toBeVisible()
      // Filter by the channel under test so the group is deterministic; the
      // monitor groups by fingerprint and other specs share this database.
      await page.getByRole('textbox', { name: 'Channel ID', exact: true }).fill(String(channel))
      await page.getByRole('button', { name: 'Search', exact: true }).click()
      const groupRow = page.getByRole('row', {
        name: new RegExp(`#${channel}(?!\\d)`),
      })
      await expect(groupRow.first()).toBeVisible()
      const evidenceButton = groupRow
        .first()
        .getByRole('button', { name: 'View evidence' })
      if ((await evidenceButton.count()) === 0) {
        throw new Error(
          'The filtered error group must offer its safe evidence viewer'
        )
      }
      await evidenceButton.click()

      const evidence = page.getByRole('dialog', { name: 'Error evidence' })
      await expect(evidence).toBeVisible()
      const matches = evidence.getByRole('region', {
        name: 'Matching retained logs',
      })
      await evidence
        .getByRole('button', { name: 'Find retained logs' })
        .first()
        .click()
      await matches
        .getByRole('row', { name: new RegExp(`\\b${log.id}\\b`) })
        .getByRole('button', { name: 'Details' })
        .click()

      const detail = page.getByRole('dialog', { name: /Log Details/ })
      const upstream = detail.getByRole('button', { name: /Upstream response/ })
      await expect(upstream).toContainText('HTTP 429')
      await upstream.click()
      await expect(detail.getByText('rate_limit_exceeded')).toBeVisible()
      await expect(
        detail.getByText(/Too many requests from this key/)
      ).toBeVisible()
      await page.screenshot({
        path: testInfo.outputPath('r64-error-monitor-detail.png'),
        fullPage: true,
      })
    } finally {
      if (channel) {
        await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
      }
      await provider.close()
    }
  })

  test('ordinary users neither receive nor render the provider refusal', async ({
    page,
  }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 8)
    const username = `r64-user-${suffix}`
    const password = 'R64-Ordinary-Passw0rd!'
    const provider = await startRefusingProvider()
    let channel: number | undefined
    let userId: number | undefined
    let userContext: BrowserContext | undefined
    try {
      channel = await createRefusingChannel(page, provider.baseURL)
      const log = await recordRefusal(page, channel)
      await apiRequest(page, '/api/user/', {
        method: 'POST',
        data: {
          username,
          password,
          display_name: username,
          role: 1,
          quota: 10_000_000,
          group: 'default',
        },
      })
      const users = await apiRequest<{ items: { id: number }[] }>(
        page,
        '/api/user/search',
        { params: { keyword: username } }
      )
      userId = users.data?.items[0]?.id
      if (!userId) throw new Error('The ordinary user must exist')

      const browser = page.context().browser()
      if (!browser) throw new Error('The browser must be available')
      userContext = await browser.newContext({
        baseURL: new URL(page.url()).origin,
        viewport: { width: 1440, height: 1000 },
        locale: 'en-US',
      })
      const userPage = await userContext.newPage()
      await loginAs(userPage, username, password)

      // The ordinary user's own projection must never carry the field. This is
      // the server contract the UI assertion below depends on.
      const self = await apiRequest<{ items: LogRow[] }>(
        userPage,
        '/api/log/self',
        { params: { type: 5, p: 1, page_size: 20 } }
      )
      for (const item of self.data?.items ?? []) {
        const publicOther = JSON.parse(item.other) as Record<string, unknown>
        expect(publicOther).not.toHaveProperty('admin_info')
        expect(item.other).not.toContain('upstream_error')
      }

      // The ordinary user's log list still renders; its detail must not expose
      // the admin-only section, even for the row that carries the refusal.
      await userPage.goto(`/usage-logs/common?channel=${channel}&type=5`)
      const row = userPage.getByRole('row', {
        name: `Log Details #${log.id}`,
        exact: true,
      })
      await expect(row).toBeVisible()
      await row.click()
      const detail = userPage.getByRole('dialog', { name: /Log Details/ })
      await expect(detail).toBeVisible()
      await expect(
        detail.getByRole('button', { name: /Upstream response/ })
      ).toHaveCount(0)
      await expect(detail.getByText(REFUSAL_BODY)).toHaveCount(0)
      await expect(
        detail.getByText(/Too many requests from this key/)
      ).toHaveCount(0)
      await userPage.screenshot({
        path: testInfo.outputPath('r64-ordinary-user-detail.png'),
        fullPage: true,
      })
    } finally {
      if (userContext) await userContext.close()
      // Administrator deletion consumes a fresh target-bound proof; the same
      // chain the other user-creating specs use, never a replayed token.
      if (userId) {
        try {
          const proof = await apiRequest<{ proof_token: string }>(
            page,
            '/api/verify',
            {
              method: 'POST',
              data: {
                scope: 'admin.user.delete',
                context: { user_id: userId },
                method: 'password',
                password:
                  process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
              },
            }
          )
          if (proof.data?.proof_token) {
            await apiRequest(page, `/api/user/${userId}`, {
              method: 'DELETE',
              headers: { 'X-Security-Proof': proof.data.proof_token },
            })
          }
        } catch {
          // Cleanup runs after assertions; a failed delete must not mask them.
        }
      }
      if (channel) {
        await apiRequest(page, `/api/channel/${channel}`, { method: 'DELETE' })
      }
      await provider.close()
    }
  })
})
