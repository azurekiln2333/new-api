import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'

import { expect, test } from '@playwright/test'
import type { Page, Request, Response } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

async function verifyCPAAction(page: Page): Promise<void> {
  const dialog = page.getByRole('dialog', { name: 'Security verification', exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('Password', { exact: true }).fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
  await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
  await expect(dialog).toHaveCount(0)
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`CPA source settings proof usage and lockout at ${width} in ${theme}`, async ({ page }) => {
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => localStorage.setItem('theme', mode), theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      let revision = 'synthetic-cpa-revision-1'
      let configured = true
      let stopped = false
      let lists = 0
      let usages = 0
      let saves = 0
      let probes = 0
      let lastUpdate: Record<string, unknown> = {}
      const credential = { auth_index: 'synthetic-cpa-claude', name: 'Synthetic CPA Claude', provider: 'claude', status: 'active', disabled: false, unavailable: false, plan_type: 'pro', last_refresh: '2030-01-02T03:04:05Z', quota: { signals: {} }, success: 0, failed: 0 }
      // Only the external CPA source is mocked. Browser login and the scoped
      // one-use verification dialogs run through the actual application.
      await page.route('**/api/cpa/**', async (route) => {
        const request = route.request()
        const path = new URL(request.url()).pathname
        const current = () => ({ base_url: 'https://synthetic-cpa.invalid', key_configured: configured, auth_failed_at: stopped ? 100 : 0, revision })
        if (path === '/api/cpa/settings' && request.method() === 'GET') {
          await route.fulfill({ json: { success: true, data: current() } })
        } else if (path === '/api/cpa/settings' && request.method() === 'PUT') {
          expect(request.headers()['x-security-proof']).toBeTruthy()
          lastUpdate = request.postDataJSON() as Record<string, unknown>
          expect(lastUpdate.revision).toBe(revision)
          configured = lastUpdate.clear_key !== true
          revision = `synthetic-cpa-revision-${++saves + 1}`
          await route.fulfill({ json: { success: true, data: current() } })
        } else if (path === '/api/cpa/credentials') {
          lists++
          await route.fulfill({ json: { success: true, data: { items: [credential], fetched_at: 100 } } })
        } else if (path.endsWith('/usage')) {
          usages++
          if (stopped) await route.fulfill({ status: 503, json: { success: false, code: 'CPA_OUTCOME_UNKNOWN', error_class: 'uncertain', message: 'Please try again later.' } })
          else await route.fulfill({ json: { success: true, data: { auth_index: credential.auth_index, usage: { fetched_at: 101, five_hour: { utilization: 0, resets_at: '2030-01-02T03:04:05Z' }, seven_day: { utilization: 73 } } } } })
        } else if (path === '/api/cpa/test') {
          expect(request.headers()['x-security-proof']).toBeTruthy()
          expect(request.postDataJSON()).toEqual({ revision })
          probes++
          stopped = false
          await route.fulfill({ json: { success: true, data: { items: [credential], fetched_at: 102 } } })
        } else await route.abort()
      })
      await page.goto('/accounts')
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      const row = page.getByRole(width === 375 ? 'group' : 'row', { name: /Synthetic CPA Claude/ })
      await expect(row).toBeVisible()
      await expect(row.getByText('Usage has not been fetched', { exact: true })).toBeVisible()
      await expect(page.getByRole('button', { name: 'Create account', exact: true })).toHaveCount(0)
      await row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true }).click()
      await expect(row.getByRole('progressbar', { name: '5h', exact: true })).toHaveAttribute('aria-valuenow', '0')
      await expect(row.getByText('0%', { exact: true })).toBeVisible()
      await expect(row.getByRole('progressbar', { name: '7d Opus', exact: true })).toHaveCount(0)
      await page.getByRole('button', { name: 'CPA settings', exact: true }).click()
      let settings = page.getByRole('dialog', { name: 'CPA settings', exact: true })
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveValue('')
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveAttribute('placeholder', 'Configured')
      await settings.getByLabel('Management key', { exact: true }).fill('synthetic-cpa-ui-replacement')
      await settings.getByRole('button', { name: 'Save changes', exact: true }).click()
      await verifyCPAAction(page)
      await expect(settings).toHaveCount(0)
      expect(saves).toBe(1)
      expect(lastUpdate.management_key).toBe('synthetic-cpa-ui-replacement')
      await page.getByRole('button', { name: 'CPA settings', exact: true }).click()
      settings = page.getByRole('dialog', { name: 'CPA settings', exact: true })
      await expect(settings.getByLabel('Management key', { exact: true })).toHaveValue('')
      await settings.getByRole('button', { name: 'Cancel', exact: true }).click()
      stopped = true
      await row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('CPA request outcome is unknown. Test the connection to resume.')
      await expect(row.getByRole('button', { name: 'Refresh usage for Synthetic CPA Claude', exact: true })).toBeDisabled()
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeDisabled()
      const before = { lists, usages }
      await page.getByRole('tab', { name: 'new-api accounts', exact: true }).click()
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText('CPA request outcome is unknown.')
      expect({ lists, usages }).toEqual(before)
      await page.getByRole('button', { name: 'Test CPA connection', exact: true }).click()
      await verifyCPAAction(page)
      await expect(page.getByRole('alert')).toHaveCount(0)
      expect(probes).toBe(1)
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeEnabled()
      expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      expect(await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage }))).not.toContain('synthetic-cpa-ui-replacement')
    })
  }
}

type CPAImportSettings = { base_url: string; key_configured: boolean; auth_failed_at: number; revision: string }
type CPAImportResult = { created: number; failed: number; items: { index: number; source: string; success: boolean; account_id?: number; message?: string }[] }

async function cpaFixtureProof(page: Page, scope: string, context: Record<string, unknown>): Promise<string> {
  const response = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: { method: 'password', password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!', scope, context },
  })
  if (!response.data?.proof_token) throw new Error('CPA fixture verification did not return a proof')
  return response.data.proof_token
}

async function withCPAImportFixture(page: Page, run: (fixture: {
  revision: string
  name: string
  secret: string
  calls: { lists: number; downloads: string[]; invalidHeaders: boolean }
  setMode: (mode: 'normal' | 'refused' | 'unknown' | 'held') => void
  downloadStarted: () => Promise<void>
  downloadClosed: () => Promise<void>
  releaseDownload: () => void
}) => Promise<void>): Promise<void> {
  const suffix = randomUUID().slice(0, 8)
  const managementKey = `synthetic-cpa-management-${suffix}`
  const secret = `synthetic-cpa-provider-${suffix}`
  const name = `CPA Alpha ${'Long'.repeat(36)}.json`
  const raw = JSON.stringify({ type: 'cpa-e2e', api_key: secret, nested: { enabled: false } })
  const second = JSON.stringify({ type: 'cpa-e2e', api_key: `synthetic-cpa-second-${suffix}` })
  const invalid = '{"type":"claude"}'
  const files = [
    { auth_index: 'z-index', name: 'second.json', provider: 'cpa-e2e', source: 'file', runtime_only: false, size: Buffer.byteLength(second) },
    { auth_index: 'a-index', name, provider: 'cpa-e2e', source: 'file', runtime_only: false, size: Buffer.byteLength(raw) },
    { auth_index: 'alias-index', name, provider: 'cpa-e2e', source: 'file', runtime_only: false, size: Buffer.byteLength(raw) },
    { auth_index: 'bad-record', name: 'invalid.json', label: 'CPA Invalid', provider: 'claude', source: 'file', runtime_only: false, size: Buffer.byteLength(invalid) },
    { auth_index: 'runtime-index', name: 'memory.json', label: 'CPA Runtime', provider: 'claude', source: 'memory', runtime_only: true, size: 20 },
  ].map((file) => ({ ...file, status: 'active', disabled: false, unavailable: false, quota: { signals: {} }, success: 0, failed: 0 }))
  // A shared remote basename deliberately has two runtime indexes. Results
  // describe unique imported files, not a positional join to selected rows.
  const calls = { lists: 0, downloads: [] as string[], invalidHeaders: false }
  let mode: 'normal' | 'refused' | 'unknown' | 'held' = 'normal'
  let started!: () => void
  let release!: () => void
  let closed!: () => void
  const downloadStarted = new Promise<void>((resolve) => { started = resolve })
  const downloadClosed = new Promise<void>((resolve) => { closed = resolve })
  const releaseDownload = new Promise<void>((resolve) => { release = resolve })
  const provider = createServer(async (request, response) => {
    request.resume()
    calls.invalidHeaders ||= request.headers.authorization !== `Bearer ${managementKey}` || Boolean(request.headers.cookie || request.headers['x-security-proof'])
    const url = new URL(request.url ?? '/', 'http://127.0.0.1')
    if (request.method !== 'GET') { response.writeHead(405).end(); return }
    if (url.pathname === '/v0/management/auth-files') {
      calls.lists++
      response.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ files }))
      return
    }
    if (url.pathname !== '/v0/management/auth-files/download') { response.writeHead(404).end(); return }
    const filename = url.searchParams.get('name') ?? ''
    calls.downloads.push(filename)
    response.once('close', closed)
    started()
    if (mode === 'held') await releaseDownload
    if (response.destroyed) return
    if (mode === 'refused') { response.writeHead(401).end('synthetic-private-upstream-refusal'); return }
    if (mode === 'unknown') { response.destroy(); return }
    let contents = raw
    if (filename === 'invalid.json') contents = invalid
    if (filename === 'second.json') contents = second
    // The Alpha and Alias rows resolve to the same full remote basename.
    response.writeHead(200, { 'Content-Type': 'application/json', 'Content-Disposition': `attachment; filename="${filename}"` }).end(contents)
  })
  await new Promise<void>((resolve, reject) => { provider.once('error', reject); provider.listen(0, '127.0.0.1', resolve) })
  const address = provider.address()
  if (!address || typeof address === 'string') throw new Error('CPA fixture needs a loopback port')
  let configured = false
  const ids = new Set<number>()
  const pendingResults: Promise<void>[] = []
  const collectResult = (response: Response) => {
    if (new URL(response.url()).pathname !== '/api/cpa/credentials/import' || !response.ok()) return
    pendingResults.push(response.json().then((payload: { success: boolean; data?: CPAImportResult }) => {
      payload.data?.items.forEach((item) => { if (item.success && item.account_id) ids.add(item.account_id) })
    }).catch(() => undefined))
  }
  page.on('response', collectResult)
  try {
    const previous = (await apiRequest<CPAImportSettings>(page, '/api/cpa/settings')).data
    if (!previous || previous.key_configured) throw new Error('CPA import E2E requires the isolated unconfigured application database')
    const baseURL = `http://127.0.0.1:${address.port}`
    const proof = await cpaFixtureProof(page, 'cpa.settings.update', { base_url: baseURL, revision: previous.revision, key_action: 'replace' })
    const saved = await apiRequest<CPAImportSettings>(page, '/api/cpa/settings', { method: 'PUT', headers: { 'X-Security-Proof': proof }, data: { base_url: baseURL, management_key: managementKey, revision: previous.revision } })
    if (!saved.data) throw new Error('CPA fixture settings were not saved')
    configured = true
    await run({ revision: saved.data.revision, name, secret, calls, setMode: (value) => { mode = value }, downloadStarted: () => downloadStarted, downloadClosed: () => downloadClosed, releaseDownload: release })
    expect(calls.invalidHeaders).toBe(false)
  } finally {
    release()
    page.off('response', collectResult)
    await Promise.all(pendingResults)
    try {
      if (configured) {
        const current = (await apiRequest<CPAImportSettings>(page, '/api/cpa/settings')).data
        if (!current) throw new Error('CPA fixture cleanup requires its current revision')
        const proof = await cpaFixtureProof(page, 'cpa.settings.update', { base_url: '', revision: current.revision, key_action: 'clear' })
        await apiRequest(page, '/api/cpa/settings', { method: 'PUT', headers: { 'X-Security-Proof': proof }, data: { base_url: '', clear_key: true, revision: current.revision } })
      }
      if (ids.size > 0) {
        const selected = [...ids].sort((left, right) => left - right)
        const proof = await cpaFixtureProof(page, 'admin.account.manage', { action: 'delete', ids: selected })
        await apiRequest(page, '/api/account/batch/delete', { method: 'POST', headers: { 'X-Security-Proof': proof }, data: { ids: selected } })
      }
    } finally {
      provider.closeAllConnections()
      await new Promise<void>((resolve, reject) => provider.close((error) => { if (error) reject(error); else resolve() }))
    }
  }
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`real CPA server import single batch alias and partial results at ${width} in ${theme}`, async ({ page }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((value) => localStorage.setItem('theme', value), theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await withCPAImportFixture(page, async (fixture) => {
        const browserSecrets: string[] = []
        const observedBodies: Promise<void>[] = []
        const browserDownloads: string[] = []
        page.on('console', (message) => { browserSecrets.push(message.text()) })
        page.on('download', (download) => { browserDownloads.push(download.suggestedFilename()) })
        const browserRequests: string[] = []
        page.on('request', (request) => { browserRequests.push(new URL(request.url()).pathname) })
        page.on('response', (response) => {
          if (!new URL(response.url()).pathname.startsWith('/api/cpa/')) return
          observedBodies.push(response.text().then((body) => { browserSecrets.push(body) }).catch(() => undefined))
        })
        await page.goto('/accounts')
        await page.getByRole('tab', { name: 'CPA', exact: true }).click()
        const row = page.getByRole(width === 375 ? 'group' : 'row', { name: fixture.name, exact: true }).first()
        await expect(row).toBeVisible()
        const action = page.getByRole('button', { name: 'Import to Local Accounts', exact: true })
        for (const indexes of [['a-index'], ['a-index', 'alias-index', 'z-index'], ['a-index', 'bad-record']]) {
          const targets = [row]
          if (indexes.includes('alias-index')) targets.push(page.getByRole(width === 375 ? 'group' : 'row', { name: fixture.name, exact: true }).nth(1))
          if (indexes.includes('z-index')) targets.push(page.getByRole(width === 375 ? 'group' : 'row', { name: 'second.json', exact: true }))
          if (indexes.includes('bad-record')) targets.push(page.getByRole(width === 375 ? 'group' : 'row', { name: 'invalid.json', exact: true }))
          const clear = page.getByRole('button', { name: 'Clear selection', exact: true })
          if (await clear.count()) await clear.click()
          for (const target of targets) await target.getByRole('checkbox').check()
          const sent: Request[] = []
          const record = (request: Request) => { if (new URL(request.url()).pathname === '/api/cpa/credentials/import') sent.push(request) }
          page.on('request', record)
          if (indexes.length === 1) {
            // Verification cancellation is a genuine no-send path; the selected
            // rows can authorize a new independent attempt afterwards.
            await action.click()
            await page.getByRole('dialog', { name: 'Security verification', exact: true }).getByRole('button', { name: 'Cancel', exact: true }).click()
            expect(sent).toHaveLength(0)
          }
          await action.dblclick()
          const verificationRequest = page.waitForRequest((request) => new URL(request.url()).pathname === '/api/verify' && request.method() === 'POST')
          const resultResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/cpa/credentials/import')
          await verifyCPAAction(page)
          const proofRequest = await verificationRequest
          expect(proofRequest.postDataJSON()).toMatchObject({ scope: 'cpa.credentials.import', context: { revision: fixture.revision, auth_indexes: indexes } })
          const response = await resultResponse
          const payload = await response.json() as { success: boolean; data: CPAImportResult }
          expect(payload.success).toBe(true)
          const partial = indexes.includes('bad-record')
          const expectedCreated = indexes.includes('alias-index') ? 2 : 1
          expect(payload.data.created).toBe(expectedCreated)
          expect(payload.data.failed).toBe(partial ? 1 : 0)
          const result = page.getByRole('dialog', { name: 'CPA import results', exact: true })
          await expect(result.getByRole('status')).toContainText(`Imported ${expectedCreated} credentials; ${partial ? 1 : 0} failed`)
          for (const item of payload.data.items) {
            if (!item.success) await expect(result).toContainText(`Credential ${item.index + 1}: Invalid credential file`)
            else {
              await expect(result).toContainText(`Credential ${item.index + 1}: Local account #${item.account_id}`)
              const local = await apiRequest<{ id: number; credentials_masked: Record<string, string> }>(page, `/api/account/${item.account_id}`)
              expect(local.data?.id).toBe(item.account_id)
              expect(local.data?.credentials_masked.api_key).toBe('set')
              expect(JSON.stringify(local)).not.toContain(fixture.secret)
            }
          }
          expect(sent).toHaveLength(1)
          expect(sent[0].postDataJSON()).toEqual(proofRequest.postDataJSON().context)
          expect(sent[0].headers()['x-security-proof']).toBeTruthy()
          expect(sent[0].postData()).not.toContain(fixture.name)
          if (indexes.length === 1) {
            const before = fixture.calls.downloads.length
            const origin = new URL(page.url()).origin
            const replay = await page.request.post(`${origin}/api/cpa/credentials/import`, { headers: { ...(await sessionHeaders(page)), Origin: origin, 'X-Security-Proof': sent[0].headers()['x-security-proof'] }, data: sent[0].postDataJSON(), maxRetries: 0, maxRedirects: 0 })
            try { expect((await replay.json()).code).toBe('SECURITY_PROOF_CONSUMED') } finally { await replay.dispose() }
            expect(fixture.calls.downloads).toHaveLength(before)
          }
          expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
          await page.screenshot({ path: testInfo.outputPath(`cpa-import-${width}-${theme}-${indexes.length}.png`) })
          await result.getByRole('button', { name: 'Close', exact: true }).click()
          page.off('request', record)
        }
        // Runtime-only source rows are not filtered by a guessed frontend
        // portability rule. The real server rejects before any raw download.
        await page.getByRole('button', { name: 'Clear selection', exact: true }).click()
        await page.getByRole(width === 375 ? 'group' : 'row', { name: 'memory.json', exact: true }).getByRole('checkbox').check()
        const rejectedResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/cpa/credentials/import')
        await action.click()
        await verifyCPAAction(page)
        const rejected = await rejectedResponse
        expect((await rejected.json()).code).toBe('CPA_CREDENTIAL_FILE_INVALID')
        const rejectedDialog = page.getByRole('dialog', { name: 'CPA import results', exact: true })
        await expect(rejectedDialog.getByRole('alert')).toHaveText('Invalid credential file')
        await rejectedDialog.getByRole('button', { name: 'Close', exact: true }).click()
        await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeEnabled()
        expect(fixture.calls.downloads).toHaveLength(5)
        expect(await page.getByRole('tab', { name: 'CPA', exact: true }).getAttribute('aria-selected')).toBe('true')
        await Promise.all(observedBodies)
        browserSecrets.push(await page.locator('body').innerText(), await page.evaluate(() => JSON.stringify({ ...localStorage, ...sessionStorage })))
        expect(browserSecrets.join('\n')).not.toContain(fixture.secret)
        expect(browserSecrets.join('\n')).not.toContain('synthetic-cpa-management-')
        expect(browserRequests.some((path) => path.startsWith('/v0/management') || path.includes('/auth-files/download'))).toBe(false)
        expect(browserDownloads).toHaveLength(0)
      })
    })
  }
}

for (const changed of ['source', 'cancel'] as const) {
  test(`real CPA import aborts a held server download on ${changed} and rejects late local results`, async ({ page }) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    await withCPAImportFixture(page, async (fixture) => {
      await page.goto('/accounts')
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      await page.getByRole('row', { name: fixture.name, exact: true }).first().getByRole('checkbox').check()
      fixture.setMode('held')
      const pending: Request[] = []
      page.on('request', (request) => { if (new URL(request.url()).pathname === '/api/cpa/credentials/import') pending.push(request) })
      await page.getByRole('button', { name: 'Import to Local Accounts', exact: true }).click()
      await verifyCPAAction(page)
      await fixture.downloadStarted()
      expect(pending).toHaveLength(1)
      const aborted = page.waitForEvent('requestfailed', { predicate: (request) => request === pending[0] })
      const dialog = page.getByRole('dialog', { name: 'CPA import results', exact: true })
      if (changed === 'cancel') {
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
      } else {
        // A keyboard-accessible same-origin navigation unmounts the source;
        // the modal remains the owner until that navigation actually occurs.
        await page.goto('/accounts?filter=cpa-disposed')
      }
      await aborted
      await fixture.downloadClosed()
      fixture.releaseDownload()
      await expect(page.getByRole('dialog', { name: 'CPA import results', exact: true })).toHaveCount(0)
      expect(fixture.calls.downloads).toHaveLength(1)
      await expect(page.locator('body')).not.toContainText(fixture.secret)
    })
  })
}

for (const failure of ['refused', 'unknown'] as const) {
  test(`real CPA import ${failure} keeps the stop gate across source switches and resumes only with an explicit probe`, async ({ page }) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    await withCPAImportFixture(page, async (fixture) => {
      await page.goto('/accounts')
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      await page.getByRole('row', { name: fixture.name, exact: true }).first().getByRole('checkbox').check()
      fixture.setMode(failure)
      await page.getByRole('button', { name: 'Import to Local Accounts', exact: true }).click()
      await verifyCPAAction(page)
      const result = page.getByRole('dialog', { name: 'CPA import results', exact: true })
      await expect(result.getByRole('alert')).toBeVisible()
      await expect(result).not.toContainText('synthetic-private-upstream-refusal')
      await result.getByRole('button', { name: 'Close', exact: true }).click()
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeDisabled()
      await expect(page.getByRole('button', { name: 'Import to Local Accounts', exact: true })).toBeDisabled()
      const before = { lists: fixture.calls.lists, downloads: fixture.calls.downloads.length }
      await page.getByRole('tab', { name: 'new-api accounts', exact: true }).click()
      await page.getByRole('tab', { name: 'CPA', exact: true }).click()
      await expect(page.getByRole('alert')).toContainText(failure === 'refused' ? 'CPA rejected the management key' : 'CPA request outcome is unknown.')
      expect({ lists: fixture.calls.lists, downloads: fixture.calls.downloads.length }).toEqual(before)
      fixture.setMode('normal')
      await page.getByRole('button', { name: 'Test CPA connection', exact: true }).click()
      await verifyCPAAction(page)
      await expect(page.getByRole('alert')).toHaveCount(0)
      await expect(page.getByRole('button', { name: 'Refresh CPA credentials', exact: true })).toBeEnabled()
      expect(fixture.calls.downloads).toHaveLength(1)
    })
  })
}
