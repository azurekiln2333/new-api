import { createServer, type Server } from 'node:http'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type Snapshot = {
  model_name: string
  requested_match_percent: number | null
  top_matched_model: string
  top_match_percent: number | null
  is_routed_mismatch: boolean
  sampled_at: number
  status: string
  fresh: boolean
  revision: string
  error_code: string
  effective_upstream_model: string
}

type RecheckAccepted = { job_id: string; model_name: string; status: string }

type FingerprintJob = {
  id: string
  state: string
  model: string
  revision: number
  requests_used: number
}

// The vendored bank contains this ordinary bank model, so a fixture channel can
// advertise an identity the detector can place and calibrate.
const FIXTURE_MODEL = 'gpt-4o'
const FIXTURE_GROUP = 'default'

// Detector acceptance needs at least 55% of the requested run and never fewer
// than 80 numbers. This is the exact two-band alternation the backend library
// test pins as model-like (`pkg/lmfp/lmfp_test.go` knownReplies), extended to
// 355 numbers so every challenge length is satisfied.
function detectorRun(): string {
  const numbers: string[] = []
  for (let index = 0; index < 355; index++) {
    numbers.push(
      index % 2 === 0
        ? String(300 - (index % 30))
        : String(5 + (index % 20))
    )
  }
  return numbers.join(' ')
}

// A real OpenAI-compatible provider. Every reply travels through the real relay
// and the real channel test path, so paid probes and the persisted snapshot are
// genuine.
function startProvider(state: { calls: number }) {
  const server: Server = createServer(async (request, response) => {
    for await (const _chunk of request) {
      // Drain the request body; the content is asserted by the fingerprint spec.
    }
    state.calls += 1
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(
      JSON.stringify({
        id: 'channel-drawer-fingerprint-fixture',
        object: 'chat.completion',
        model: FIXTURE_MODEL,
        choices: [
          {
            index: 0,
            message: { role: 'assistant', content: detectorRun() },
            finish_reason: 'stop',
          },
        ],
        usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 },
      })
    )
  })
  return server
}

async function listen(server: Server): Promise<number> {
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') {
    throw new Error('The channel drawer provider has no port')
  }
  return address.port
}

async function closeProvider(server: Server): Promise<void> {
  server.closeAllConnections()
  await new Promise<void>((resolve) => server.close(() => resolve()))
}

async function createFixtureChannel(
  page: Page,
  name: string,
  baseURL: string
): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name,
        type: 1,
        key: `e2e-channel-drawer-fingerprint-${name}`,
        base_url: baseURL,
        // A second model is configured but never measured, which is exactly the
        // untested row the drawer must expose.
        models: `${FIXTURE_MODEL},gpt-4.1`,
        group: FIXTURE_GROUP,
        status: 1,
        setting: '{"supported_endpoints":["chat"]}',
      },
    },
  })
  const id = created.data?.ids[0]
  if (!id) {
    throw new Error('The channel drawer fingerprint fixture was not created')
  }
  return id
}

test.use({ locale: 'en-US' })

test('measures an untested model once from the drawer and refreshes the result', async ({ page }, testInfo) => {
  test.setTimeout(540_000)
  const providerState = { calls: 0 }
  const provider = startProvider(providerState)
  const name = `e2e-channel-drawer-fingerprint-${testInfo.retry}`
  let channelId: number | undefined
  let jobId: string | undefined
  const failures: unknown[] = []
  try {
    await loginAsRoot(page)
    const port = await listen(provider)
    channelId = await createFixtureChannel(page, name, `http://127.0.0.1:${port}`)
    const base = `/api/channel/${channelId}/fingerprint`
    const section = page.getByRole('dialog', { name, exact: true }).getByRole('region', {
      name: 'Model fingerprints',
    })
    const row = section.getByRole('listitem', { name: FIXTURE_MODEL, exact: true })
    const recheck = row.getByRole('button', { name: `Recheck ${FIXTURE_MODEL} fingerprint` })
    let starts = 0
    let applies = 0
    const reads: string[] = []
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname
      if (request.method() === 'POST' && path === `${base}/recheck`) starts++
      if (request.method() === 'POST' && path === `${base}/mapping`) applies++
      if (request.method() === 'GET' && path.startsWith(`${base}/`)) reads.push(path)
    })
    let rejected = 0
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: width === 375 ? 844 : 1000 })
      await page.evaluate(() => {
        localStorage.setItem('channels:view-mode', 'card')
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      })
      await page.goto(`/channels/?filter=${name}`)
      await page.locator(`[data-sortable-id="channel:${channelId}"]`)
        .getByRole('button', { name, exact: true }).click()
      const untested = section.getByRole('listitem', { name: 'gpt-4.1', exact: true })
      await expect(untested.getByText('Not tested', { exact: true })).toBeVisible()
      await expect(untested.getByText('0%')).toHaveCount(0)
      await expect(untested.getByRole('button', { name: 'Set mapping' })).toHaveCount(0)
      if (width === 1440) {
        await expect(row.getByText('Not tested', { exact: true })).toBeVisible()
        // Retry only a CPU refusal that created no job. Once admitted, all
        // further UI activity must consist of reads, including on mobile.
        for (let attempt = 0; attempt < 30; attempt++) {
          const responsePromise = page.waitForResponse((response) =>
            response.request().method() === 'POST' && new URL(response.url()).pathname === `${base}/recheck`
          )
          await recheck.click()
          const response = await responsePromise
          const body = await response.json() as { success: boolean; message?: string; message_key?: string; data?: RecheckAccepted }
          if (response.ok() && body.success && body.data?.job_id) {
            jobId = body.data.job_id
            expect(body.data.model_name).toBe(FIXTURE_MODEL)
            break
          }
          expect(response.status()).toBe(503)
          expect(body.success).toBe(false)
          expect(body.message).toBe('channel fingerprint scheduling is paused')
          expect(body.message_key).toBe('channel fingerprint scheduling is paused')
          expect(body.data?.job_id).toBeUndefined()
          rejected++
          await new Promise((resolve) => setTimeout(resolve, 5000))
        }
        if (!jobId) throw new Error('No model fingerprint job was admitted')
        await expect.poll(() => reads.indexOf(`${base}/${jobId}`)).toBeGreaterThan(-1)
        await expect.poll(() => reads.lastIndexOf(`${base}/snapshots`), {
          timeout: 240_000,
        }).toBeGreaterThan(reads.indexOf(`${base}/${jobId}`))
        await expect(recheck).toBeEnabled({ timeout: 30_000 })
        const job = await apiRequest<FingerprintJob>(page, `${base}/${jobId}`)
        expect(job.data?.state).toBe('completed')
        expect(job.data?.requests_used).toBe(3)
        expect(providerState.calls).toBe(3)
      }
      // The job becomes terminal before its snapshot write commits, so the
      // drawer re-reads snapshots. Poll only that GET until this model is
      // completed, fresh and scored; never issue a second paid POST.
      let measured: Snapshot | undefined
      await expect.poll(async () => {
        const snapshots = await apiRequest<{ items: Snapshot[] }>(page, `${base}/snapshots`)
        measured = snapshots.data?.items.find((item) => item.model_name === FIXTURE_MODEL)
        return measured !== undefined &&
          measured.status === 'completed' &&
          measured.fresh === true &&
          measured.requested_match_percent !== null &&
          measured.requested_match_percent !== undefined
      }, { timeout: 30_000 }).toBe(true)
      if (!measured || measured.requested_match_percent === null) throw new Error('Missing measured score')
      expect(measured.status).toBe('completed')
      expect(measured.fresh).toBe(true)
      const score = new Intl.NumberFormat('en-US', { maximumFractionDigits: 2 }).format(measured.requested_match_percent)
      await expect(row.getByText(`${score}%`, { exact: true })).toBeVisible({ timeout: 30_000 })
      await expect(recheck).toBeEnabled()
      expect(starts).toBe(rejected + 1)
      await row.scrollIntoViewIfNeeded()
      for (const theme of ['light', 'dark']) {
        await page.evaluate((value) => {
          document.documentElement.classList.toggle('dark', value === 'dark')
          document.documentElement.classList.toggle('light', value === 'light')
        }, theme)
        await testInfo.attach(`channel-drawer-fingerprints-${width}-${theme}`, {
          body: await page.screenshot(), contentType: 'image/png',
        })
      }
      expect(measured.is_routed_mismatch).toBe(true)
      const detected = measured.top_matched_model
      const target = measured.effective_upstream_model
      await row.getByRole('button', { name: 'Set mapping' }).click()
      const preview = page.getByRole('alertdialog', { name: 'Preview model mapping' })
      await expect(preview).toContainText(`${detected} → ${target}`)
      await expect(preview.getByRole('checkbox', {
        name: 'Remove the requested model from this channel',
      })).toBeChecked()
      expect(applies).toBe(0)
      const readChannel = async () => (await apiRequest<{ models: string; model_mapping: string }>(
        page, `/api/channel/${channelId}`
      )).data
      expect((await readChannel())?.models.split(',')).toContain(FIXTURE_MODEL)
      if (width === 1440) {
        await preview.getByRole('button', { name: 'Cancel' }).click()
        await expect(preview).toBeHidden()
        expect(applies).toBe(0)
        continue
      }
      await preview.getByRole('button', { name: 'Apply mapping' }).click()
      await expect(preview).toBeHidden()
      expect(applies).toBe(1)
      const saved = await readChannel()
      if (!saved) throw new Error('Missing channel after mapping correction')
      expect(saved.models.split(',')).toContain(detected)
      expect(saved.models.split(',')).toContain('gpt-4.1')
      expect(saved.models.split(',')).not.toContain(FIXTURE_MODEL)
      expect(JSON.parse(saved.model_mapping)).toEqual({ [detected]: target })
      await expect(row).toHaveCount(0)
      await expect(section.getByRole('listitem', { name: detected, exact: true })).toBeVisible()
      expect(starts).toBe(rejected + 1)
    }
  } catch (error) {
    failures.push(error)
  } finally {
    if (channelId && jobId) {
      const path = `/api/channel/${channelId}/fingerprint/${jobId}`
      try {
        const { data: job } = await apiRequest<FingerprintJob>(page, path)
        if (job && ['running', 'queued'].includes(job.state)) {
          await apiRequest(page, `${path}/cancel`, {
            method: 'POST', data: { expected_revision: job.revision },
          })
          await expect.poll(async () => (await apiRequest<FingerprintJob>(page, path)).data?.state)
            .toMatch(/^(completed|failed|inconclusive|cancelled)$/)
        }
      } catch (error) {
        failures.push(error)
      }
    }
    try {
      if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    } catch (error) {
      failures.push(error)
    } finally {
      await closeProvider(provider)
    }
  }
  if (failures.length === 1) throw failures[0]
  if (failures.length) throw new AggregateError(failures, 'Drawer check and cleanup failed')
})
