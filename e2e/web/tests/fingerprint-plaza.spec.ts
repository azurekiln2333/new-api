import { createServer, type Server } from 'node:http'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

type PublicFingerprintItem = {
  model_name: string
  match_percent: number
  min: number
  max: number
  sampled_at: number
}

type PublicFingerprintEnvelope = {
  success: boolean
  message?: string
  data?: { items?: unknown }
}

type ChannelFingerprintSnapshot = {
  model_name: string
  status: string
  sampled_at: number
  effective_upstream_model: string
  requested_probability?: number | null
  requested_match_percent?: number | null
  top_matched_model: string
  top_probability?: number | null
  top_match_percent?: number | null
  is_routed_mismatch: boolean
  fresh: boolean
  error_code: string
  revision: string
}

type FingerprintJob = {
  id: string
  state: string
  requests_used: number
}

// The recheck route answers with the accepted job descriptor.
type RecheckAccepted = {
  job_id: string
  model_name: string
  status: string
}

// The vendored reference bank ranks this ordinary bank model, so the fixture
// channel advertises an identity the detector can place and calibrate.
const FIXTURE_MODEL = 'gpt-4o'
const FIXTURE_GROUP = 'default'

// Detector acceptance needs at least 55% of the requested run (>= 161 for a
// 292..332 challenge) and never fewer than 80 numbers. This is the exact
// two-band alternation the backend library test pins as model-like
// (`pkg/lmfp/lmfp_test.go` knownReplies), extended to 355 numbers so every
// challenge length is satisfied: even indices sit in 271..300, odd indices in
// 5..24, every value stays inside 1..355, and the reply holds a single digit run
// so ParseNumbers keeps the whole sequence.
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
// and the real channel test path, so paid probes, scoring and the persisted
// snapshot are genuine.
function startProvider() {
  const state = { calls: 0, wires: [] as string[] }
  const server: Server = createServer(async (request, response) => {
    const chunks: Buffer[] = []
    for await (const chunk of request) chunks.push(Buffer.from(chunk))
    let body: unknown = null
    try {
      body = JSON.parse(Buffer.concat(chunks).toString())
    } catch {
      body = null
    }
    const messages =
      typeof body === 'object' && body !== null
        ? (body as { messages?: unknown }).messages
        : undefined
    // The relay may add a system message, so record every message content and
    // let the assertions look for the challenge text anywhere in the request.
    const wire = Array.isArray(messages)
      ? messages
          .map((message) =>
            typeof message === 'object' && message !== null
              ? (message as { content?: unknown }).content
              : undefined
          )
          .filter((content): content is string => typeof content === 'string')
          .join('\n')
      : ''
    state.calls += 1
    state.wires.push(wire)
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(
      JSON.stringify({
        id: 'fingerprint-plaza-fixture',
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
  return { server, state }
}

async function listen(server: Server): Promise<number> {
  await new Promise<void>((resolve, reject) => {
    server.once('error', reject)
    server.listen(0, '127.0.0.1', resolve)
  })
  const address = server.address()
  if (!address || typeof address === 'string') {
    throw new Error('The fingerprint plaza provider has no port')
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
        key: `e2e-fingerprint-plaza-${name}`,
        base_url: baseURL,
        models: FIXTURE_MODEL,
        group: FIXTURE_GROUP,
        status: 1,
        setting: '{"supported_endpoints":["chat"]}',
      },
    },
  })
  const id = created.data?.ids[0]
  if (!id) throw new Error('The fingerprint plaza fixture channel was not created')
  return id
}

// The recheck admission is production fail-closed: it refuses while the CPU
// guard holds no valid sample or one at or above 60%. No endpoint exposes the
// live sample, so the refusal is the only honest signal. Retry only that exact
// refusal, only while it provably created no job, and stop the moment a job
// exists. A generic 503 is never retried.
async function recheckUntilAdmitted(
  page: Page,
  channelID: number,
  origin: string
): Promise<{ jobID: string; acceptedStatus: string; refusedAttempts: number }> {
  let refusedAttempts = 0
  for (let attempt = 0; attempt < 40; attempt++) {
    const response = await page.request.post(
      `/api/channel/${channelID}/fingerprint/recheck`,
      {
        data: { model: FIXTURE_MODEL },
        headers: { ...(await sessionHeaders(page)), Origin: origin },
        timeout: 30_000,
        maxRetries: 0,
      }
    )
    const body = (await response.json().catch(() => ({}))) as {
      success?: boolean
      message?: unknown
      data?: RecheckAccepted
    }
    if (response.ok() && body.success === true && body.data?.job_id) {
      if (body.data.model_name !== FIXTURE_MODEL) {
        throw new Error(
          `the recheck accepted a different model: ${body.data.model_name}`
        )
      }
      return {
        jobID: body.data.job_id,
        acceptedStatus: body.data.status,
        refusedAttempts,
      }
    }
    const cpuAdmissionRefused =
      response.status() === 503 &&
      body.success === false &&
      body.message === 'channel fingerprint scheduling is paused' &&
      !body.data?.job_id
    if (!cpuAdmissionRefused) {
      throw new Error(
        `fingerprint recheck was refused for a non-CPU reason: HTTP ${response.status()} ${JSON.stringify(body)}`
      )
    }
    refusedAttempts += 1
    await new Promise((resolve) => setTimeout(resolve, 5_000))
  }
  throw new Error(
    `fingerprint recheck stayed CPU-admission refused after ${refusedAttempts} bounded attempts: the production fail-closed guard never admitted a paid probe`
  )
}

test.describe('fingerprint plaza public projection', () => {
  test.use({ locale: 'en-US' })

  test('publishes exactly the five public fields from a real measured channel and never widens a foreign group', async ({
    page,
    browser,
    baseURL,
  }, testInfo) => {
    test.setTimeout(400_000)
    const provider = startProvider()
    let channelID: number | undefined
    let jobID: string | undefined
    try {
      await loginAsRoot(page)
      const origin = new URL(page.url()).origin
      const port = await listen(provider.server)
      const name = `e2e-fingerprint-plaza-${testInfo.retry}`
      channelID = await createFixtureChannel(
        page,
        name,
        `http://127.0.0.1:${port}`
      )

      // A real paid snapshot run through the production admission gate.
      const admitted = await recheckUntilAdmitted(page, channelID, origin)
      jobID = admitted.jobID
      // The route answers with the accepted job; a repeated recheck of an active
      // pair returns that same job rather than spending again.
      expect(['queued', 'running']).toContain(admitted.acceptedStatus)

      // Poll only the job admission actually created.
      await expect
        .poll(
          async () => {
            const job = await apiRequest<FingerprintJob>(
              page,
              `/api/channel/${channelID}/fingerprint/${jobID}`
            )
            return job.data?.state ?? 'missing'
          },
          { timeout: 240_000, intervals: [1_000, 2_000, 5_000] }
        )
        .toMatch(/^(completed|failed|inconclusive|cancelled)$/)

      const job = await apiRequest<FingerprintJob>(
        page,
        `/api/channel/${channelID}/fingerprint/${jobID}`
      )
      expect(job.data?.state).toBe('completed')
      // The provider was really paid: one upstream call per challenge.
      expect(job.data?.requests_used).toBeGreaterThanOrEqual(1)
      expect(provider.state.calls).toBeGreaterThanOrEqual(1)
      // Each paid request carried the challenge text the gateway generated, so
      // the fixture proves it answered real challenges instead of a fixed test
      // string. A retried sample may repeat its prompt, so only non-emptiness is
      // asserted, not uniqueness.
      expect(provider.state.wires.length).toBe(provider.state.calls)
      expect(provider.state.wires.every((wire) => wire.trim().length > 0)).toBe(
        true
      )

      // The administrator snapshot is the persisted measurement.
      await expect
        .poll(
          async () => {
            const snapshots = await apiRequest<{
              items: ChannelFingerprintSnapshot[]
            }>(page, `/api/channel/${channelID}/fingerprint/snapshots`)
            return snapshots.data?.items ?? []
          },
          { timeout: 60_000 }
        )
        .toEqual(
          expect.arrayContaining([
            expect.objectContaining({
              model_name: FIXTURE_MODEL,
              status: 'completed',
              fresh: true,
            }),
          ])
        )
      const snapshots = await apiRequest<{
        items: ChannelFingerprintSnapshot[]
      }>(page, `/api/channel/${channelID}/fingerprint/snapshots`)
      const snapshot = snapshots.data?.items?.find(
        (item) => item.model_name === FIXTURE_MODEL
      )
      if (!snapshot) throw new Error('The measured snapshot is missing')
      // A calibrated run is the only outcome that publishes a public projection.
      // Every other terminal state (inconclusive/partial ranking) is reported as
      // the failure it is instead of being read as a pass.
      expect(snapshot.status).toBe('completed')
      expect(snapshot.error_code).toBe('')
      expect(snapshot.effective_upstream_model).toBe(FIXTURE_MODEL)
      expect(snapshot.revision.length).toBeGreaterThan(0)
      const probability = snapshot.requested_probability
      const topProbability = snapshot.top_probability
      if (typeof probability !== 'number') {
        throw new Error(
          'The run produced no calibrated requested probability, so it is inconclusive and cannot publish a public indicator'
        )
      }
      if (typeof topProbability !== 'number') {
        throw new Error(
          'The run produced no calibrated top probability, so the ranking was not scored'
        )
      }
      expect(Number.isFinite(probability)).toBe(true)
      expect(Number.isFinite(topProbability)).toBe(true)
      expect(probability).toBeGreaterThan(0)
      expect(probability).toBeLessThanOrEqual(1)
      expect(topProbability).toBeGreaterThan(0)
      expect(topProbability).toBeLessThanOrEqual(1)

      // The stored percentages are the calibrated probabilities scaled to a
      // percentage. The column is decimal(7,4), so each engine may round the
      // stored value to four decimals; assert the derivation within that
      // precision instead of exact float equality, then assert the public row
      // against the four-decimal projection the model layer defines. Asserting
      // this identity is what proves the value came from Probability and never
      // from the raw rank Score.
      const round4 = (value: number) => Math.round(value * 10000) / 10000
      const expectStoredPercent = (stored: unknown, probability: number) => {
        if (typeof stored !== 'number') {
          throw new Error('The measured snapshot has no stored match percentage')
        }
        expect(Math.abs(stored - probability * 100)).toBeLessThanOrEqual(0.00005)
      }
      expectStoredPercent(snapshot.requested_match_percent, probability)
      expectStoredPercent(snapshot.top_match_percent, topProbability)
      // The public projection is the model layer's four-decimal rounding of the
      // calibrated probability, so it is asserted against Probability, not
      // against the raw stored column.
      const requestedPublicPercent = round4(probability * 100)
      // The mismatch verdict is derived from the detected top model, not from a
      // rename mapping, so assert the boolean against the response itself.
      expect(snapshot.is_routed_mismatch).toBe(
        snapshot.top_matched_model !== '' &&
          snapshot.top_matched_model !== FIXTURE_MODEL
      )

      const publicResponse = await page.request.get(
        `/api/model-fingerprints?group=${encodeURIComponent(FIXTURE_GROUP)}&model=${encodeURIComponent(FIXTURE_MODEL)}`,
        {
          headers: { ...(await sessionHeaders(page)), Origin: origin },
          maxRetries: 0,
        }
      )
      expect(publicResponse.status()).toBe(200)
      expect(publicResponse.headers()['cache-control']).toContain('no-store')
      const body = (await publicResponse.json()) as PublicFingerprintEnvelope
      expect(body.success).toBe(true)
      expect(Array.isArray(body.data?.items)).toBe(true)
      const items = body.data?.items as PublicFingerprintItem[]
      const item = items.find((entry) => entry.model_name === FIXTURE_MODEL)
      if (!item) throw new Error('The measured model is missing from the projection')

      // Exactly the five public fields, nothing else.
      expect(Object.keys(item).sort()).toEqual([
        'match_percent',
        'max',
        'min',
        'model_name',
        'sampled_at',
      ])
      expect(Number.isFinite(item.match_percent)).toBe(true)
      expect(item.match_percent).toBeGreaterThanOrEqual(0)
      expect(item.match_percent).toBeLessThanOrEqual(100)
      expect(item.min).toBeLessThanOrEqual(item.match_percent)
      expect(item.max).toBeGreaterThanOrEqual(item.match_percent)
      expect(item.min).toBeGreaterThanOrEqual(0)
      expect(item.max).toBeLessThanOrEqual(100)
      expect(Number.isSafeInteger(item.sampled_at)).toBe(true)
      const now = Math.floor(Date.now() / 1000)
      expect(item.sampled_at).toBeLessThanOrEqual(now)
      expect(now - item.sampled_at).toBeLessThanOrEqual(24 * 60 * 60)
      // The aggregate is the calibrated measurement, not a new number. One
      // fixture channel on the only priority tier means the Weight+10 weighted
      // mean is that single value, so the public percentage is the model
      // layer's four-decimal rounding of the same calibrated probability.
      expect(item.match_percent).toBe(requestedPublicPercent)
      expect(item.min).toBe(item.match_percent)
      expect(item.max).toBe(item.match_percent)
      expect(item.sampled_at).toBe(Number(snapshot.sampled_at))
      expect(JSON.stringify(body)).not.toMatch(
        /channel|credential|mapping|upstream|mismatch|top_|error_code|probability/
      )

      // A concrete group the viewer cannot select is refused, never widened. The
      // configured usable groups are `default` and `vip`, so this name is outside
      // both the usable set and the billing-ratio set.
      const foreign = await page.request.get(
        '/api/model-fingerprints?group=e2e-foreign-group',
        {
          headers: { ...(await sessionHeaders(page)), Origin: origin },
          maxRetries: 0,
        }
      )
      expect(foreign.status()).toBe(403)
      expect(((await foreign.json()) as { success: boolean }).success).toBe(false)

      // An anonymous browser context gets the same public contract without any
      // credential and without the UI inventing data.
      const anonymousContext = await browser.newContext({ baseURL, locale: 'en-US' })
      try {
        const anonymousResponse = await anonymousContext.request.get(
          `/api/model-fingerprints?group=${encodeURIComponent(FIXTURE_GROUP)}&model=${encodeURIComponent(FIXTURE_MODEL)}`,
          { headers: { Origin: origin }, maxRetries: 0 }
        )
        expect(anonymousResponse.status()).toBe(200)
        const anonymousBody =
          (await anonymousResponse.json()) as PublicFingerprintEnvelope
        expect(anonymousBody.success).toBe(true)
        const anonymousItem = (
          anonymousBody.data?.items as PublicFingerprintItem[]
        ).find((entry) => entry.model_name === FIXTURE_MODEL)
        expect(anonymousItem).toEqual(item)
      } finally {
        await anonymousContext.close()
      }

      // No concrete group means no projection at all, not a broader one.
      for (const group of ['', 'all', 'auto']) {
        const empty = await page.request.get(
          `/api/model-fingerprints?group=${encodeURIComponent(group)}`,
          {
            headers: { ...(await sessionHeaders(page)), Origin: origin },
            maxRetries: 0,
          }
        )
        expect(empty.status()).toBe(200)
        const emptyBody = (await empty.json()) as PublicFingerprintEnvelope
        expect(emptyBody.success).toBe(true)
        expect(emptyBody.data?.items).toEqual([])
      }

      // The plaza renders the real value for the selected group.
      await page.goto(`/pricing?group=${encodeURIComponent(FIXTURE_GROUP)}`)
      const card = page.getByRole('button', {
        name: `Model details: ${FIXTURE_MODEL}`,
        exact: true,
      })
      await expect(card).toBeVisible({ timeout: 30_000 })
      const shownPercent = new Intl.NumberFormat('en-US', {
        maximumFractionDigits: 2,
      }).format(item.match_percent)
      // The ring is the shared ResourceUsage tooltip trigger: its accessible
      // name carries the model and the displayed percentage.
      const indicator = card.getByRole('button', {
        name: `Group fingerprint match for ${FIXTURE_MODEL}: ${shownPercent}%`,
        exact: true,
      })
      await expect(indicator).toBeVisible({ timeout: 30_000 })
      // The tooltip exposes the same measured range with the real check time.
      await indicator.hover()
      await expect(page.getByText('Reference consistency', { exact: true })).toBeVisible()
      await expect(page.getByText(/^Range .+ · Checked .+$/)).toBeVisible()
      await testInfo.attach('fingerprint-plaza-desktop', {
        body: await page.screenshot(),
        contentType: 'image/png',
      })
    } finally {
      await closeProvider(provider.server)
      if (channelID && jobID) {
        await apiRequest(
          page,
          `/api/channel/${channelID}/fingerprint/${jobID}/cancel`,
          { method: 'POST', data: { expected_revision: 1 } }
        ).catch(() => undefined)
      }
      if (channelID) {
        await apiRequest(page, `/api/channel/${channelID}`, {
          method: 'DELETE',
        }).catch(() => undefined)
      }
    }
  })

  test('an unmeasured group returns an empty projection and an anonymous visitor still issues the public read', async ({
    page,
    browser,
    baseURL,
  }, testInfo) => {
    test.setTimeout(120_000)
    let channelID: number | undefined
    await loginAsRoot(page)
    const origin = new URL(page.url()).origin
    try {
      // A current channel provides the group/model catalog, but nothing has been
      // measured for it, so the projection must be empty rather than invented.
      channelID = await createFixtureChannel(
        page,
        `e2e-fingerprint-plaza-empty-${testInfo.retry}`,
        'http://127.0.0.1:1'
      )
      const empty = await page.request.get(
        `/api/model-fingerprints?group=${encodeURIComponent(FIXTURE_GROUP)}&model=${encodeURIComponent(FIXTURE_MODEL)}`,
        { headers: { ...(await sessionHeaders(page)), Origin: origin }, maxRetries: 0 }
      )
      expect(empty.status()).toBe(200)
      const emptyBody = (await empty.json()) as PublicFingerprintEnvelope
      expect(emptyBody.success).toBe(true)
      expect(emptyBody.data?.items).toEqual([])

      const context = await browser.newContext({ baseURL, locale: 'en-US' })
      try {
        const anonymous = await context.newPage()
        // The public boot path decides an anonymous visitor without recording a
        // server verdict. Observe the real request the UI issues.
        const read = anonymous.waitForRequest(
          (candidate) =>
            new URL(candidate.url()).pathname === '/api/model-fingerprints',
          { timeout: 30_000 }
        )
        await anonymous.goto(
          `/pricing?group=${encodeURIComponent(FIXTURE_GROUP)}`
        )
        const observed = await read
        const url = new URL(observed.url())
        expect(url.searchParams.get('group')).toBe(FIXTURE_GROUP)
        // No session exists, so this is the public read and not an admin one.
        expect(observed.headers().authorization).toBeUndefined()
        const response = await observed.response()
        if (!response) throw new Error('The anonymous read produced no response')
        expect(response.status()).toBe(200)
        const body = (await response.json()) as PublicFingerprintEnvelope
        expect(body.success).toBe(true)
        expect(body.data?.items).toEqual([])
        // An empty projection never renders an indicator.
        await expect(
          anonymous.getByRole('button', {
            name: new RegExp(`Group fingerprint match for ${FIXTURE_MODEL}:`),
          })
        ).toHaveCount(0)
        await testInfo.attach('fingerprint-plaza-anonymous-empty', {
          body: await anonymous.screenshot(),
          contentType: 'image/png',
        })
      } finally {
        await context.close()
      }
    } finally {
      if (channelID) {
        await apiRequest(page, `/api/channel/${channelID}`, {
          method: 'DELETE',
        }).catch(() => undefined)
      }
    }
  })
})
