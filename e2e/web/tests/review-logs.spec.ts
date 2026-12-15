import { createServer } from 'node:http'
import { randomUUID } from 'node:crypto'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

const rootPassword = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'
const AUDIT_BASE = '/api/security-audit'

type Option = { key: string; value: string }
type PluginInstance = {
  id: string
  name: string
  plugin: string
  enabled: boolean
  global: boolean
  groups: string[]
  models: string[]
  config: Record<string, unknown>
  review_key_configured?: boolean
}
type UsageRow = {
  id: number
  request_id: string
  model_name: string
  other: string
}
type ReviewStep = {
  instance: string
  action?: string
  review?: { model: string; verdict?: string; failure?: string }
}
type Interception = {
  request_id: string
  kind: string
  outcome: string
  review_status: 'passed' | 'flagged' | 'failed'
}

async function saveReviewConfig(
  page: Page,
  instances: PluginInstance[],
  reviewInstanceId: string
) {
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      method: 'password',
      password: rootPassword,
      scope: 'request_plugin.review.update',
      context: { instance_ids: [reviewInstanceId] },
    },
  })
  if (!proof.data?.proof_token) throw new Error('Review configuration requires step-up proof')
  await apiRequest(page, '/api/request_plugin/instances', {
    method: 'PUT',
    data: { instances },
    headers: { 'X-Security-Proof': proof.data.proof_token },
  })
}

async function requestWithReviewMarker(
  page: Page,
  origin: string,
  token: string,
  model: string,
  content: string
) {
  const response = await page.request.post(`${origin}/v1/chat/completions`, {
    headers: {
      ...(await sessionHeaders(page)),
      Authorization: `Bearer ${token}`,
      Origin: origin,
    },
    data: { model, messages: [{ role: 'user', content }], stream: false },
    maxRedirects: 0,
    maxRetries: 0,
    timeout: 60_000,
  })
  const status = response.status()
  const requestId = response.headers()['x-oneapi-request-id'] ?? ''
  const body = await response.text()
  await response.dispose()
  return { status, requestId, body }
}

async function setTheme(page: Page, theme: 'light' | 'dark') {
  await page.getByRole('button', { name: 'Open theme settings', exact: true }).click()
  const dialog = page.getByRole('dialog', { name: 'Theme Settings', exact: true })
  await dialog.getByRole('radio', { name: `Select ${theme}`, exact: true }).click()
  await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
  await page.keyboard.press('Escape')
  await expect(dialog).toHaveCount(0)
}

test('R67 filters review results server-side and marks the shared audit/request viewer', async ({ page }, testInfo) => {
  test.setTimeout(240_000)
  await loginAsRoot(page)
  const origin = new URL(page.url()).origin
  const suffix = randomUUID().replaceAll('-', '').slice(0, 12)
  const model = `r67-review-${suffix}`
  const instanceId = `rp_r67_${suffix}`
  const keyword = `review-marker-${suffix}`
  const markers = {
    passed: `${keyword}-passed`,
    flagged: `${keyword}-flagged`,
    failed: `${keyword}-failed`,
  }
  const optionKeys = [
    'ThemeSettings',
    'log_setting.request_content_enabled',
    'log_setting.request_content_max_bytes',
    'log_setting.request_content_capacity_bytes',
  ]
  const originalOptions = await apiRequest<Option[]>(page, '/api/option/')
  const restoreOptions = (originalOptions.data ?? []).filter((option) => optionKeys.includes(option.key))
  expect(restoreOptions).toHaveLength(optionKeys.length)
  const originalPlugins = await apiRequest<{ instances: PluginInstance[] }>(page, '/api/request_plugin/instances')
  const savedPlugins = originalPlugins.data?.instances
  if (!savedPlugins) throw new Error('Request plugin settings are unavailable')

  const cleanup: (() => Promise<void>)[] = []
  let tokenId: number | undefined
  let channelId: number | undefined
  let configuredReview = false
  const providerCounts = { original: 0, review: 0 }
  const provider = createServer((request, response) => {
    const chunks: Buffer[] = []
    request.on('data', (chunk: Buffer) => chunks.push(chunk))
    request.on('end', () => {
      let body: { messages?: { role?: string; content?: string }[] } = {}
      try {
        body = JSON.parse(Buffer.concat(chunks).toString('utf8')) as typeof body
      } catch {
        response.writeHead(400).end()
        return
      }
      const isReview = body.messages?.[0]?.role === 'system'
      response.writeHead(200, { 'Content-Type': 'application/json' })
      if (isReview) {
        providerCounts.review++
        const selected = body.messages?.[1]?.content ?? ''
        let verdict = '{"verdict":"allowed","category":"none"}'
        if (selected.includes(markers.flagged)) {
          verdict = '{"verdict":"violates","category":"malware"}'
        } else if (selected.includes(markers.failed)) {
          verdict = 'I cannot review this request'
        }
        response.end(JSON.stringify({
          id: `review-${suffix}-${providerCounts.review}`,
          object: 'chat.completion',
          model,
          choices: [{ index: 0, message: { role: 'assistant', content: verdict }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 8, completion_tokens: 4, total_tokens: 12 },
        }))
        return
      }
      providerCounts.original++
      response.end(JSON.stringify({
        id: `original-${suffix}-${providerCounts.original}`,
        object: 'chat.completion',
        model,
        choices: [{ index: 0, message: { role: 'assistant', content: 'Original request passed review' }, finish_reason: 'stop' }],
        usage: { prompt_tokens: 3, completion_tokens: 2, total_tokens: 5 },
      }))
    })
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  cleanup.push(() => new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve())))

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [
        { key: 'ThemeSettings', value: JSON.stringify({ mode: 'light' }) },
        { key: 'log_setting.request_content_enabled', value: 'true' },
        { key: 'log_setting.request_content_max_bytes', value: '16384' },
      ] },
    })

    await apiRequest(page, '/api/token/', {
      method: 'POST',
      data: {
        name: `r67-review-token-${suffix}`,
        expired_time: -1,
        unlimited_quota: true,
        model_limits_enabled: false,
        group: 'default',
      },
    })
    const tokens = await apiRequest<{ items: { id: number; name: string }[] }>(page, '/api/token/', { params: { p: 1, size: 100 } })
    tokenId = tokens.data?.items.find((token) => token.name === `r67-review-token-${suffix}`)?.id
    if (!tokenId) throw new Error('The review test token was not created')
    const revealed = await apiRequest<{ key: string }>(page, `/api/token/${tokenId}/key`, { method: 'POST' })
    if (!revealed.data?.key) throw new Error('The review test token cannot be revealed')
    const token = `sk-${revealed.data.key}`

    const providerAddress = provider.address()
    if (!providerAddress || typeof providerAddress === 'string') throw new Error('The review upstream needs a loopback port')
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: { mode: 'single', channel: {
        name: `r67-review-channel-${suffix}`,
        type: 1,
        status: 1,
        key: 'synthetic-r67-upstream-key',
        models: model,
        group: 'default',
        base_url: `http://127.0.0.1:${providerAddress.port}`,
      } },
    })
    channelId = created.data?.ids[0]
    if (!channelId) throw new Error('The review test channel was not created')

    await saveReviewConfig(page, [...savedPlugins, {
      id: instanceId,
      name: `R67 review ${suffix}`,
      plugin: 'request-filter',
      enabled: true,
      global: false,
      groups: [],
      models: [model],
      config: {
        rules: [],
        keywords: keyword,
        hitAction: 'reject',
        scope: 'user',
        replies: false,
        reviewEnabled: true,
        reviewApiKey: token,
        reviewModel: model,
        reviewFailurePolicy: 'reject',
        reviewInvalidVerdictPolicy: 'reject',
        reviewTrigger: 'user_text',
        reviewText: 'last_user',
      },
    }], instanceId)
    configuredReview = true
    await apiRequest(page, `/api/channel/${channelId}`, {
      method: 'PUT',
      data: { setting: JSON.stringify({ request_plugins: [instanceId] }) },
    })

    const startTime = Math.floor(Date.now() / 1000) - 5
    const outcomes: { status: string; requestId: string }[] = []
    for (const [reviewStatus, content] of Object.entries(markers)) {
      const result = await requestWithReviewMarker(page, origin, token, model, `${keyword} ${content}`)
      expect(result.requestId).not.toBe('')
      if (reviewStatus === 'passed') {
        expect(result.status).toBe(200)
        expect(result.body).toContain('Original request passed review')
      } else {
        expect(result.status).toBe(400)
      }
      outcomes.push({ status: reviewStatus, requestId: result.requestId })
    }
    expect(providerCounts).toEqual({ original: 1, review: 3 })

    const logRows: UsageRow[] = []
    await expect.poll(async () => {
      const result = await apiRequest<{ items: UsageRow[] }>(page, '/api/log/', {
        params: { start_timestamp: startTime, request_id: outcomes[0].requestId, p: 1, page_size: 20 },
      })
      logRows.splice(0, logRows.length, ...(result.data?.items ?? []))
      // The three distinct real requests are collected below by request ID.
      return logRows.length
    }).toBeGreaterThan(0)
    const byRequest = new Map<string, UsageRow>()
    for (const outcome of outcomes) {
      await expect.poll(async () => {
        const result = await apiRequest<{ items: UsageRow[] }>(page, '/api/log/', {
          params: { request_id: outcome.requestId, p: 1, page_size: 20 },
        })
        const row = result.data?.items.find((item) => item.request_id === outcome.requestId)
        if (row) byRequest.set(outcome.requestId, row)
        return row?.request_id ?? ''
      }, { timeout: 30_000 }).toBe(outcome.requestId)
    }
    const reviewRows = [...byRequest.values()]
    expect(reviewRows).toHaveLength(3)
    const statusByRequest = new Map(outcomes.map((item) => [item.requestId, item.status]))
    for (const row of reviewRows) {
      const pluginSteps = (JSON.parse(row.other) as { admin_info?: { request_plugins?: ReviewStep[] } }).admin_info?.request_plugins ?? []
      const review = pluginSteps.find((step) => step.instance === instanceId)?.review
      expect(review?.model).toBe(model)
      const status = statusByRequest.get(row.request_id)
      if (status === 'passed') expect(review?.verdict).toBe('allowed')
      if (status === 'flagged') expect(review?.verdict).toBe('violates')
      if (status === 'failed') expect(review?.failure).toBe('invalid_verdict')
    }

    const reviewed = await apiRequest<{ items: UsageRow[]; total: number }>(page, '/api/log/', {
      params: { review: 'reviewed', start_timestamp: startTime, p: 1, page_size: 50 },
    })
    expect(reviewed.data?.total).toBe(3)
    expect(reviewed.data?.items.map((row) => row.request_id).sort()).toEqual(outcomes.map((item) => item.requestId).sort())
    const flagged = await apiRequest<{ items: UsageRow[]; total: number }>(page, '/api/log/', {
      params: { review: 'flagged', start_timestamp: startTime, p: 1, page_size: 50 },
    })
    expect(flagged.data?.total).toBe(2)
    expect(flagged.data?.items.map((row) => row.request_id).sort()).toEqual(
      outcomes.filter((item) => item.status !== 'passed').map((item) => item.requestId).sort()
    )

    const exportResponse = await page.request.get(`${origin}/api/log/export`, {
      params: { review: 'flagged', start_timestamp: startTime, p: 1, page_size: 50 },
      headers: { ...(await sessionHeaders(page)), Origin: origin },
      maxRedirects: 0,
      maxRetries: 0,
    })
    expect(exportResponse.ok()).toBe(true)
    const exported = await exportResponse.text()
    await exportResponse.dispose()
    expect(exported).toContain(outcomes.find((item) => item.status === 'flagged')!.requestId)
    expect(exported).toContain(outcomes.find((item) => item.status === 'failed')!.requestId)
    expect(exported).not.toContain(outcomes.find((item) => item.status === 'passed')!.requestId)

    const interceptions = await apiRequest<{ items: Interception[]; total: number }>(page, `${AUDIT_BASE}/interceptions`, {
      params: { review: 'reviewed', start_timestamp: startTime, p: 1, page_size: 50 },
    })
    expect(interceptions.data?.total).toBe(3)
    expect(interceptions.data?.items.map((item) => [item.request_id, item.review_status])).toEqual(expect.arrayContaining(
      outcomes.map((item) => [item.requestId, item.status])
    ))
    const flaggedInterceptions = await apiRequest<{ items: Interception[]; total: number }>(page, `${AUDIT_BASE}/interceptions`, {
      params: { review: 'flagged', start_timestamp: startTime, p: 1, page_size: 50 },
    })
    expect(flaggedInterceptions.data?.total).toBe(2)

    const allowed = byRequest.get(outcomes[0].requestId)
    if (!allowed) throw new Error('The passed request was not logged')
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
      await page.goto(`/usage-logs/common?review=reviewed&requestId=${encodeURIComponent(allowed.request_id)}`)
      const row = page.getByRole(width === 375 ? 'group' : 'row').filter({ hasText: model })
      await expect(row.getByText('Model reviewed', { exact: true })).toBeVisible()
      await expect(row.getByText('Passed', { exact: true })).toBeVisible()
      await row.focus()
      await row.press('Enter')
      const details = page.getByRole('dialog', { name: /^Log Details/ })
      await expect(details.getByText('Review model', { exact: true }).locator('..')).toContainText(model)
      const rawRequest = details.getByRole('button', { name: /^Original Request/ })
      await expect(rawRequest).toBeVisible()
      await rawRequest.click()
      const viewer = page.getByRole('dialog', { name: 'Original Request', exact: true })
      await expect(viewer.getByRole('button', { name: /^Original Request/ })).toBeVisible()
      await page.keyboard.press('Escape')
      await page.keyboard.press('Escape')
      await expect(details).toHaveCount(0)

      await page.goto('/security-audit')
      await page.getByRole('tab', { name: 'Interception log', exact: true }).click()
      await page.getByRole('combobox', { name: 'Review status', exact: true }).click()
      await page.getByRole('option', { name: 'Model reviewed', exact: true }).click()
      const auditRow = page.getByRole('listitem').filter({ hasText: allowed.request_id })
      await expect(auditRow.getByText('Model reviewed', { exact: true })).toBeVisible()
      await expect(auditRow.getByText('Passed', { exact: true })).toBeVisible()
      await auditRow.getByRole('button', { name: `Original Request: ${allowed.request_id}`, exact: true }).click()
      await expect(page.getByRole('dialog', { name: 'Original Request', exact: true })).toBeVisible()
      await page.keyboard.press('Escape')
      await page.screenshot({ path: testInfo.outputPath(`r67-review-${width}.png`), fullPage: true })
    }
  } finally {
    for (const action of cleanup.reverse()) await action()
    if (configuredReview) {
      const current = await apiRequest<{ instances: PluginInstance[] }>(page, '/api/request_plugin/instances')
      const instance = current.data?.instances.find((item) => item.id === instanceId)
      let proofHeader: Record<string, string> | undefined
      if (instance?.review_key_configured) {
        const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST',
          data: { method: 'password', password: rootPassword, scope: 'request_plugin.review.update', context: { instance_ids: [instanceId] } },
        })
        if (!proof.data?.proof_token) throw new Error('Cleanup requires review-key removal proof')
        proofHeader = { 'X-Security-Proof': proof.data.proof_token }
      }
      await apiRequest(page, '/api/request_plugin/instances', {
        method: 'PUT',
        data: { instances: savedPlugins },
        headers: proofHeader,
      })
    }
    if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    if (tokenId) await apiRequest(page, `/api/token/${tokenId}`, { method: 'DELETE' })
    await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: restoreOptions } })
  }
})
