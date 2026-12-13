import { createServer, type Server } from 'node:http'

import { expect, test, type Locator, type Page } from '@playwright/test'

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

type FingerprintProbe = {
  id: string
  prompt: string
  state: string
  attempt: number
  prompt_tokens?: number
  output_tokens?: number
}

type FingerprintJob = {
  id: string
  revision: number
  state: string
  request_budget: number
  requests_used: number
  probes: FingerprintProbe[]
}

type ConsumeLog = {
  channel: number
  model_name: string
  type: number
  prompt_tokens: number
  completion_tokens: number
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
// Pin the view to the measured group and model, so pagination of an unrelated
// model catalog can never hide the card this test asserts on.
const PLAZA_PATH = `/pricing?group=${encodeURIComponent(FIXTURE_GROUP)}&search=${encodeURIComponent(FIXTURE_MODEL)}`
const TERMINAL_STATES = /^(completed|failed|inconclusive|cancelled)$/
const VIEWPORTS = [
  { width: 1440, height: 1000 },
  { width: 375, height: 844 },
]
const THEMES = ['light', 'dark'] as const

// Detector acceptance needs at least 55% of the requested run (>= 183 for a
// 332 challenge) and never fewer than 80 numbers. This is the exact two-band
// alternation the backend library test pins as model-like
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
        // The projection publishes only the highest effective priority tier of a
        // group/model. Pinning this fixture at the suite's top fixture tier
        // (32760, the same isolation value the affinity spec uses) keeps it in
        // that tier even when a sibling spec still holds an unmeasured channel
        // for the same model. A tie at the top tier is harmless: only this
        // channel has a measurement row, and an unmeasured peer contributes no
        // weight, so the aggregate cannot gain a second contributor.
        priority: 32760,
        setting: '{"supported_endpoints":["chat"]}',
      },
    },
  })
  const id = created.data?.ids[0]
  if (!id) throw new Error('The fingerprint plaza fixture channel was not created')
  return id
}

// The ring is the shared ResourceUsage tooltip trigger. It is nested inside the
// card's own role=button, and a widget role marks its descendants presentational
// in the accessibility tree, so the trigger is queried by its explicit
// accessible label instead of a nested role lookup.
function fingerprintTrigger(scope: Locator, name: string) {
  return scope.locator(`button[aria-label="${name}"]`)
}

function readJob(page: Page, channelID: number, jobID: string) {
  return apiRequest<FingerprintJob>(
    page,
    `/api/channel/${channelID}/fingerprint/${jobID}`
  )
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
  for (let attempt = 0; attempt < 30; attempt++) {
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
    test.setTimeout(600_000)
    // Pin the local theme mode so the two display cases resolve exactly the
    // light and dark theme they emulate, instead of an administrator mode.
    await page.addInitScript(() => {
      window.localStorage.setItem('newapi:theme:v1:mode', 'system')
    })
    const provider = startProvider()
    let channelID: number | undefined
    let jobID: string | undefined
    const failures: unknown[] = []
    let jobTerminal = false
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
      // The route answers with the accepted job descriptor, not an invented
      // identifier. The service starts a run in `running`; a very fast local
      // provider can already have reached a terminal state by the time the
      // handler serialises it, so only the service's own state set is asserted
      // here and the accounting below is asserted on the job body itself. A
      // repeated recheck of an active pair returns that same job, never a new one.
      expect([
        'running',
        'completed',
        'failed',
        'inconclusive',
        'cancelled',
      ]).toContain(admitted.acceptedStatus)

      // Poll only the job admission actually created.
      await expect
        .poll(
          async () => {
            const job = await readJob(page, channelID!, jobID!)
            return job.data?.state ?? 'missing'
          },
          { timeout: 240_000, intervals: [1_000, 2_000, 5_000] }
        )
        .toMatch(TERMINAL_STATES)
      jobTerminal = true

      const job = await readJob(page, channelID, jobID)
      expect(job.data?.state).toBe('completed')
      // The run budget, the job's own accounting and the provider's real call
      // count all describe the same three probes. A task that recorded three
      // while the upstream received four must never pass as a measured run.
      expect(job.data?.request_budget).toBe(3)
      expect(job.data?.requests_used).toBe(3)
      expect(provider.state.calls).toBe(3)
      expect(provider.state.wires).toHaveLength(3)
      const probes = job.data?.probes ?? []
      expect(probes).toHaveLength(3)
      // Each probe completed on its first attempt: an unreported retry would make
      // the paid count and the reported evidence disagree.
      expect(probes.map((probe) => probe.state)).toEqual([
        'complete',
        'complete',
        'complete',
      ])
      expect(probes.map((probe) => probe.attempt)).toEqual([1, 1, 1])
      expect(probes.every((probe) => probe.prompt.trim().length > 0)).toBe(true)
      // The gateway really sent the challenge the job reports it sent, in order.
      for (const [index, probe] of probes.entries()) {
        expect(
          provider.state.wires[index].includes(probe.prompt),
          `paid request ${index + 1} must carry challenge ${probe.id}`
        ).toBe(true)
        expect(probe.prompt_tokens).toBe(10)
        expect(probe.output_tokens).toBe(5)
      }
      // Three independent bookings: one consume log per paid probe, each with
      // the fixture's 10 + 5 usage, not one aggregated row.
      await expect
        .poll(
          async () => {
            const listed = await apiRequest<{ items: ConsumeLog[] }>(
              page,
              '/api/log/',
              {
                params: {
                  channel: channelID!,
                  type: 2,
                  model_name: FIXTURE_MODEL,
                  match_mode: 'exact',
                  page_size: 100,
                },
              }
            )
            return (listed.data?.items ?? []).filter(
              (item) => item.type === 2 && item.channel === channelID
            ).length
          },
          { timeout: 60_000 }
        )
        .toBe(3)
      const consumeLogs = await apiRequest<{ items: ConsumeLog[] }>(
        page,
        '/api/log/',
        {
          params: {
            channel: channelID,
            type: 2,
            model_name: FIXTURE_MODEL,
            match_mode: 'exact',
            page_size: 100,
          },
        }
      )
      const charged = (consumeLogs.data?.items ?? []).filter(
        (item) => item.type === 2 && item.channel === channelID
      )
      expect(charged).toHaveLength(3)
      expect(
        charged.map((item) => [item.prompt_tokens, item.completion_tokens])
      ).toEqual([
        [10, 5],
        [10, 5],
        [10, 5],
      ])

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
      // The requested model is one candidate of a closed reference set, so its
      // calibrated probability is a softmax share: strictly inside [0, 1] but
      // legitimately tiny. Only the top candidate is guaranteed a visible
      // share, so no assertion here requires the requested one to be large.
      expect(probability).toBeGreaterThanOrEqual(0)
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
      const expectStoredPercent = (stored: unknown, value: number) => {
        if (typeof stored !== 'number') {
          throw new Error('The measured snapshot has no stored match percentage')
        }
        // Both columns round independently, to four and eight decimals.
        expect(Math.abs(stored - value * 100)).toBeLessThanOrEqual(0.0000505 + 1e-12)
      }
      expectStoredPercent(snapshot.requested_match_percent, probability)
      expectStoredPercent(snapshot.top_match_percent, topProbability)
      // The public endpoint reads the stored probability and rounds it once.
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
      // The projection publishes one aggregated row per model, so an exact model
      // filter on the only measured fixture model is exactly one row. A second
      // row would mean the filter widened; a repeated model would mean the
      // aggregate leaked a per-channel row.
      expect(items).toHaveLength(1)
      const item = items[0]
      expect(item.model_name).toBe(FIXTURE_MODEL)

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
      // The aggregate is the calibrated measurement, not a new number: the mean
      // of one weighted value continues the same probability, not a second one.
      expect(item.match_percent).toBe(requestedPublicPercent)
      expect(item.min).toBe(requestedPublicPercent)
      expect(item.max).toBe(requestedPublicPercent)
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
        expect(anonymousResponse.headers()['cache-control']).toContain('no-store')
        const anonymousBody =
          (await anonymousResponse.json()) as PublicFingerprintEnvelope
        expect(anonymousBody.success).toBe(true)
        expect(anonymousBody.data?.items).toEqual([item])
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

      // The plaza renders the real value at both acceptance widths and in both
      // themes from the same measured fixture, so no probe is repeated for a
      // display check.
      const shownPercent = new Intl.NumberFormat('en-US', {
        maximumFractionDigits: 2,
      }).format(item.match_percent)
      const indicatorName = `Group fingerprint match for ${FIXTURE_MODEL}: ${shownPercent}%`
      for (const viewport of VIEWPORTS) {
        for (const theme of THEMES) {
          await page.setViewportSize(viewport)
          await page.emulateMedia({ colorScheme: theme })
          await page.goto(PLAZA_PATH)
          await expect(page.locator('html')).toHaveClass(new RegExp(theme))
          const card = page.getByRole('button', {
            name: `Model details: ${FIXTURE_MODEL}`,
            exact: true,
          })
          await expect(card).toBeVisible({ timeout: 30_000 })
          const indicator = fingerprintTrigger(card, indicatorName)
          await expect(indicator).toBeVisible({ timeout: 30_000 })
          // Count only after the measured card is really on screen, so a page
          // that never rendered cannot pass the "no extra ring" check.
          await expect(
            card.locator('button[aria-label^="Group fingerprint match for "]')
          ).toHaveCount(1)
          // At 375px the header slot is the narrowest place the ring has to fit.
          // Assert the trigger is really painted inside its own card instead of
          // relying on a page-wide scroll width that unrelated content controls.
          const cardBox = await card.boundingBox()
          const ringBox = await indicator.boundingBox()
          if (!cardBox || !ringBox) {
            throw new Error(
              `the fingerprint trigger has no layout box at ${viewport.width}px`
            )
          }
          expect(ringBox.x).toBeGreaterThanOrEqual(cardBox.x - 1)
          expect(ringBox.y).toBeGreaterThanOrEqual(cardBox.y - 1)
          expect(ringBox.x + ringBox.width).toBeLessThanOrEqual(
            cardBox.x + cardBox.width + 1
          )
          expect(ringBox.y + ringBox.height).toBeLessThanOrEqual(
            cardBox.y + cardBox.height + 1
          )
          await testInfo.attach(
            `fingerprint-plaza-card-${viewport.width}-${theme}`,
            { body: await page.screenshot(), contentType: 'image/png' }
          )

          // The details view shows the same measurement with its explanation.
          // Click the model-name heading: its click bubbles to the card itself,
          // while a centre click could land on the ring's own trigger, which the
          // card deliberately treats as an interactive control.
          await card
            .locator('h3')
            .filter({ hasText: FIXTURE_MODEL })
            .first()
            .click()
          const drawer = page.getByRole('dialog').first()
          await expect(drawer).toBeVisible({ timeout: 15_000 })
          const section = drawer.getByRole('region', {
            name: 'Reference consistency',
            exact: true,
          })
          await expect(section).toBeVisible({ timeout: 15_000 })
          await expect(
            section.getByText('Group fingerprint match', { exact: true })
          ).toBeVisible()
          await expect(fingerprintTrigger(section, indicatorName)).toBeVisible()
          expect(
            await section.evaluate(
              (element) => element.scrollWidth <= element.clientWidth + 1
            )
          ).toBe(true)
          await testInfo.attach(
            `fingerprint-plaza-details-${viewport.width}-${theme}`,
            { body: await page.screenshot(), contentType: 'image/png' }
          )
          await page.keyboard.press('Escape')
          await expect(page.getByRole('dialog')).toHaveCount(0)
        }
      }

      // The tooltip contract, on the same measured fixture at desktop.
      await page.setViewportSize(VIEWPORTS[0])
      await page.emulateMedia({ colorScheme: 'light' })
      await page.goto(PLAZA_PATH)
      const desktopCard = page.getByRole('button', {
        name: `Model details: ${FIXTURE_MODEL}`,
        exact: true,
      })
      await expect(desktopCard).toBeVisible({ timeout: 30_000 })
      const desktopIndicator = fingerprintTrigger(desktopCard, indicatorName)
      await expect(desktopIndicator).toBeVisible({ timeout: 30_000 })
      await desktopIndicator.hover()
      await expect(page.getByText('Reference consistency', { exact: true })).toBeVisible()
      await expect(page.getByText(/^Range .+ · Checked .+$/)).toBeVisible()
    } catch (error) {
      failures.push(error)
    } finally {
      if (channelID && jobID && !jobTerminal) {
        try {
          const { data: active } = await readJob(page, channelID, jobID)
          if (!active) throw new Error('Missing fingerprint job during cleanup')
          if (!TERMINAL_STATES.test(active.state)) {
            const cancel = await page.request.post(
              `/api/channel/${channelID}/fingerprint/${jobID}/cancel`,
              {
                headers: { ...(await sessionHeaders(page)), Origin: new URL(page.url()).origin },
                data: { expected_revision: active.revision },
                maxRetries: 0,
              }
            )
            // A job can finish between the read and cancel. Verify the terminal
            // state on both paths before removing the channel.
            if (cancel.status() !== 409) {
              expect(cancel.ok()).toBe(true)
              expect((await cancel.json()).success).toBe(true)
            }
            await expect
              .poll(async () => (await readJob(page, channelID!, jobID!)).data?.state)
              .toMatch(TERMINAL_STATES)
          }
        } catch (error) {
          failures.push(error)
        }
      }
      try {
        if (channelID) {
          await apiRequest(page, `/api/channel/${channelID}`, { method: 'DELETE' })
          const afterDelete = await apiRequest<{ items: PublicFingerprintItem[] }>(
            page,
            '/api/model-fingerprints',
            { params: { group: FIXTURE_GROUP, model: FIXTURE_MODEL } }
          )
          expect(afterDelete.data?.items).toEqual([])
        }
      } catch (error) {
        failures.push(error)
      } finally {
        await closeProvider(provider.server)
      }
    }
    if (failures.length === 1) throw failures[0]
    if (failures.length) throw new AggregateError(failures, 'Fingerprint check and cleanup failed')
  })

  test('an unmeasured group returns an empty projection and an anonymous visitor still issues the public read', async ({
    page,
    browser,
    baseURL,
  }, testInfo) => {
    test.setTimeout(120_000)
    let channelID: number | undefined
    const failures: unknown[] = []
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
        await anonymous.goto(PLAZA_PATH)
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
        // An empty projection never renders an indicator, but only once the
        // measured model's card is really visible.
        const card = anonymous.getByRole('button', {
          name: `Model details: ${FIXTURE_MODEL}`,
          exact: true,
        })
        await expect(card).toBeVisible({ timeout: 30_000 })
        await expect(
          card.locator(
            `button[aria-label^="Group fingerprint match for ${FIXTURE_MODEL}:"]`
          )
        ).toHaveCount(0)
        await testInfo.attach('fingerprint-plaza-anonymous-empty', {
          body: await anonymous.screenshot(),
          contentType: 'image/png',
        })
      } finally {
        await context.close()
      }
    } catch (error) {
      failures.push(error)
    } finally {
      if (channelID) {
        try {
          await apiRequest(page, `/api/channel/${channelID}`, { method: 'DELETE' })
        } catch (error) {
          failures.push(error)
        }
      }
    }
    if (failures.length === 1) throw failures[0]
    if (failures.length) throw new AggregateError(failures, 'Empty projection check and cleanup failed')
  })
})
