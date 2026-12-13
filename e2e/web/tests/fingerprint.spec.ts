import { createServer } from 'node:http'
import { writeFile } from 'node:fs/promises'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type Preview = {
  preview_id: string
  channel_id: number
  model: string
  count: number
  probes: { id: string; prompt: string; expected_count: number }[]
}

type Job = {
  id: string
  revision: number
  state: string
  requests_used: number
  tokens_used: number
  probes: { id: string; prompt: string; output?: string; state: string; source?: string; attempt: number }[]
  analysis?: {
    Prediction: string
    PredictionName: string
    Results: { Model: string; DisplayName: string; Score: number; Probability: number | null }[]
  }
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile', width: 375, height: 844, touch: true },
]) {
  test.describe(`fingerprint page R37 ${viewport.name}`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('retains its title and controls without the top advisory or polling explanation', async ({ page }, testInfo) => {
      await loginAsRoot(page)
      let paidStarts = 0
      page.on('request', (request) => {
        if (
          request.method() === 'POST' &&
          /^\/api\/channel\/\d+\/fingerprint(?:\/[^/]+\/retry)?$/.test(
            new URL(request.url()).pathname
          )
        ) {
          paidStarts += 1
        }
      })
      await page.goto('/service-status/fingerprint')

      await expect(
        page.getByRole('heading', { name: 'Channel fingerprint', exact: true })
      ).toBeVisible()
      await expect(page.getByText('Run a check', { exact: true })).toBeVisible()
      await expect(
        page.getByRole('combobox', { name: 'Channel', exact: true })
      ).toBeEnabled()
      await expect(
        page.getByRole('combobox', { name: 'Model', exact: true })
      ).toBeDisabled()
      await expect(
        page.getByRole('region', { name: /^Challenge [123]$/ })
      ).toHaveCount(3)
      await expect(
        page.getByRole('button', { name: 'Start check', exact: true })
      ).toBeDisabled()
      await expect.soft(
        page.getByText(
          'A fingerprint check sends paid requests to the selected channel. A match is a ranking against a reference bank and does not prove model identity, quality, or authenticity.',
          { exact: true }
        )
      ).toHaveCount(0)
      await expect.soft(
        page.getByText(/Replies are not streamed\./)
      ).toHaveCount(0)
      await expect.soft(page.getByText(/^Polling(?:\s*·)?$/)).toHaveCount(0)
      expect(paidStarts).toBe(0)
      await page.screenshot({
        path: testInfo.outputPath(`fingerprint-r37-${viewport.width}.png`),
        fullPage: true,
      })
    })
  })
}

function replyText(count: number, round: number): string {
  return Array.from({ length: count }, (_, index) =>
    index % 2 === 0 ? 300 - (index + round) % 30 : 5 + (index + round) % 20
  ).join(' ')
}

async function createChannel(page: Page, name: string, baseUrl: string): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'single', channel: {
      name, type: 1, key: 'e2e-fingerprint-fixture', base_url: baseUrl,
      models: 'gpt-4.1', group: 'default', status: 1,
      setting: '{"supported_endpoints":["chat"]}',
    } },
  })
  const id = created.data?.ids[0]
  if (!id) throw new Error('Fingerprint fixture channel was not created')
  return id
}

async function selectChannel(page: Page, id: number, name: string): Promise<Preview> {
  await page.goto('/service-status/fingerprint')
  const previewResponse = page.waitForResponse((response) =>
    new URL(response.url()).pathname === `/api/channel/${id}/fingerprint/preview` &&
    response.request().method() === 'POST'
  )
  const channel = page.getByRole('combobox', { name: 'Channel', exact: true })
  await channel.click()
  await channel.fill(name)
  await page.getByRole('option', { name: `#${id} ${name}`, exact: true }).click()
  const response = await previewResponse
  expect(response.ok()).toBe(true)
  const body = await response.json() as { success: boolean; data: Preview }
  expect(body.success).toBe(true)
  expect(body.data.probes).toHaveLength(3)
  return body.data
}

test('R38 failed sample Retry survives an active sibling, refusal and reload without repeating paid Start', async ({ page }, testInfo) => {
  let providerCalls = 0
  let releaseSibling: (() => void) | undefined
  let preview: Preview | undefined
  const wires: string[] = []
  const provider = createServer(async (request, response) => {
    const chunks: Buffer[] = []
    for await (const chunk of request) chunks.push(Buffer.from(chunk))
    const body = JSON.parse(Buffer.concat(chunks).toString()) as { messages: { content: string }[] }
    wires.push(body.messages[0].content)
    const attempt = ++providerCalls
    if (attempt === 1) {
      response.writeHead(503, { 'Content-Type': 'application/json' })
      response.end('{"error":{"message":"fixture refusal"}}')
      return
    }
    if (attempt === 2) {
      await new Promise<void>((resolve) => {
        releaseSibling = resolve
        response.once('close', resolve)
      })
    }
    const sample = preview?.probes.find((probe) => probe.prompt === body.messages[0].content)
    response.writeHead(200, { 'Content-Type': 'application/json' })
    response.end(JSON.stringify({ id: 'fingerprint-fixture', object: 'chat.completion', model: 'gpt-4.1',
      choices: [{ index: 0, message: { role: 'assistant', content: replyText(sample?.expected_count ?? 300, attempt) }, finish_reason: 'stop' }],
      usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 },
    }))
  })
  await new Promise<void>((resolve, reject) => {
    provider.once('error', reject)
    provider.listen(0, '127.0.0.1', resolve)
  })
  const address = provider.address()
  if (!address || typeof address === 'string') throw new Error('Fingerprint provider has no port')
  let channelId: number | undefined
  let starts = 0
  let acceptedJob: Job | undefined
  page.on('request', (request) => {
    if (request.method() === 'POST' && new URL(request.url()).pathname === `/api/channel/${channelId}/fingerprint`) starts++
  })
  try {
    await loginAsRoot(page)
    const name = `e2e-fingerprint-retry-${testInfo.retry}`
    channelId = await createChannel(page, name, `http://127.0.0.1:${address.port}`)
    preview = await selectChannel(page, channelId, name)
    const startResponse = page.waitForResponse((response) =>
      response.request().method() === 'POST' && new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint`
    )
    await page.getByRole('button', { name: 'Start check', exact: true }).click()
    const started = await (await startResponse).json() as { success: boolean; data: Job }
    expect(started.success).toBe(true)
    acceptedJob = started.data
    const failed = page.getByRole('region', { name: 'Challenge 1', exact: true })
    await expect(failed.getByText('Failed', { exact: true })).toBeVisible()
    await expect.poll(() => providerCalls).toBe(2)
    await expect(failed.getByRole('button', { name: 'Retry sample', exact: true })).toBeEnabled()
    const refused = page.waitForResponse((response) =>
      new URL(response.url()).pathname.endsWith('/retry') && response.request().method() === 'POST'
    )
    await failed.getByRole('button', { name: 'Retry sample', exact: true }).click()
    expect((await (await refused).json() as { success: boolean }).success).toBe(false)
    await expect(failed.getByText('fingerprint sample cannot be retried', { exact: true })).toBeVisible()
    await expect(failed.getByRole('button', { name: 'Retry sample', exact: true })).toBeVisible()
    expect(providerCalls).toBe(2)
    releaseSibling?.()
    await expect(page.getByRole('button', { name: 'Cancel', exact: true })).toHaveCount(0)
    await page.reload()
    await expect(failed.getByRole('button', { name: 'Retry sample', exact: true })).toBeEnabled()
    await failed.getByRole('button', { name: 'Retry sample', exact: true }).click()
    await expect(failed.getByText('Complete', { exact: true })).toBeVisible()
    expect(providerCalls).toBe(4)
    expect(wires).toEqual([preview.probes[0].prompt, preview.probes[1].prompt, preview.probes[2].prompt, preview.probes[0].prompt])
    expect(starts).toBe(1)
    await testInfo.attach('R38-retry-after-reload', { body: await page.screenshot(), contentType: 'image/png' })
  } finally {
    releaseSibling?.()
    if (channelId && acceptedJob) {
      await apiRequest(page, `/api/channel/${channelId}/fingerprint/${acceptedJob.id}/cancel`, {
        method: 'POST', data: { expected_revision: acceptedJob.revision },
      }).catch(() => undefined)
    }
    provider.closeAllConnections()
    await new Promise<void>((resolve) => provider.close(() => resolve()))
    if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
  }
})

test('R38 off-page Key recovery exposes the failed read and retries without new prompts or paid work', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await page.setViewportSize({ width: 375, height: 900 })
  await loginAsRoot(page)
  const name = `e2e-fingerprint-key-recovery-${testInfo.retry}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'multi_to_single', multi_key_mode: 'random', channel: {
      name, type: 1, key: Array.from({ length: 51 }, (_, index) => `e2e-fingerprint-recovery-key-${index}`).join('\n'),
      base_url: 'http://127.0.0.1:1', models: 'gpt-4.1', group: 'default', status: 1,
      setting: '{"supported_endpoints":["chat"]}',
    } },
  })
  const channelId = created.data?.ids[0]
  if (!channelId) throw new Error('The recovery fixture channel was not created')
  let paidRequests = 0
  let previews = 0
  let replies = 0
  let failKeyPage = true
  const optionsPattern = `**/api/channel/${channelId}/fingerprint/options?*`
  page.on('request', (request) => {
    if (request.method() !== 'POST') return
    const path = new URL(request.url()).pathname
    if (path === `/api/channel/${channelId}/fingerprint` || path.endsWith('/retry')) paidRequests++
    if (path === `/api/channel/${channelId}/fingerprint/preview`) previews++
    if (path === `/api/channel/${channelId}/fingerprint/reply`) replies++
  })
  try {
    await selectChannel(page, channelId, name)
    await page.getByRole('button', { name: 'Load more', exact: true }).click()
    const key = page.getByRole('combobox', { name: 'Tested key', exact: true })
    await expect(key).toBeEnabled()
    await key.click()
    const selectedPreviewResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/preview` &&
      response.request().method() === 'POST' && response.request().postDataJSON().key_index === 50
    )
    await page.getByRole('option', { name: /^51 ·/ }).click()
    const selectedPreview = await (await selectedPreviewResponse).json() as { success: boolean; data: Preview }
    expect(selectedPreview.success).toBe(true)
    const sample = selectedPreview.data.probes[0]
    const text = replyText(sample.expected_count, 0)
    const region = page.getByRole('region', { name: 'Challenge 1', exact: true })
    await region.getByRole('button', { name: 'Paste reply', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
    await dialog.getByRole('textbox', { name: 'Reply', exact: true }).fill(text)
    const manualResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/reply` && response.request().method() === 'POST'
    )
    await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
    const manual = await (await manualResponse).json() as { success: boolean; data: Job }
    expect(manual.success).toBe(true)
    await expect(dialog).toHaveCount(0)
    await expect(region.getByText('Manually entered', { exact: true })).toBeVisible()
    const previewCount = previews
    await page.route(optionsPattern, async (route) => {
      if (new URL(route.request().url()).searchParams.get('p') !== '2' || !failKeyPage) {
        await route.continue()
        return
      }
      // Only fail the read boundary. Seeding, recovery, scorer and retry use
      // the real application and its existing authorization and saved state.
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: false, message: 'Fingerprint Key page unavailable' }) })
    })
    await page.reload()
    await expect(page.getByText('Fingerprint Key page unavailable', { exact: true })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Start check', exact: true })).toBeDisabled()
    await expect(page.getByText(text, { exact: true })).toHaveCount(0)
    failKeyPage = false
    await page.getByRole('button', { name: 'Retry', exact: true }).last().click()
    await expect(region.getByText('Manually entered', { exact: true })).toBeVisible()
    await expect(region.getByText(text, { exact: true })).toBeVisible()
    await expect(key).toHaveValue(/^51 ·/)
    await expect(page.getByText('Fingerprint Key page unavailable', { exact: true })).toHaveCount(0)
    expect(previews).toBe(previewCount)
    expect(replies).toBe(1)
    expect(paidRequests).toBe(0)
    const retained = await apiRequest<Job>(page, `/api/channel/${channelId}/fingerprint/${manual.data.id}`)
    expect(retained.data).toEqual(manual.data)
    await testInfo.attach('R38-off-page-Key-recovery', { body: await page.screenshot(), contentType: 'image/png' })
  } finally {
    await page.unroute(optionsPattern)
    await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
  }
})

for (const viewport of [{ width: 1440, height: 1000 }, { width: 375, height: 900 }]) {
test(`R38 SPA return revalidates cached terminal evidence and manual actions at ${viewport.width}x${viewport.height}`, async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await page.setViewportSize(viewport)
  await loginAsRoot(page)
  const name = `e2e-fingerprint-cache-recovery-${viewport.width}-${testInfo.retry}`
  const channelId = await createChannel(page, name, 'http://127.0.0.1:1')
  let paidRequests = 0
  let previews = 0
  let replies = 0
  let failRecovery = true
  let recoveryReads = 0
  let recoveryPattern = ''
  let releaseRecoveryRead: (() => void) | undefined
  page.on('request', (request) => {
    if (request.method() !== 'POST') return
    const path = new URL(request.url()).pathname
    if (path === `/api/channel/${channelId}/fingerprint` || path.endsWith('/retry')) paidRequests++
    if (path === `/api/channel/${channelId}/fingerprint/preview`) previews++
    if (path === `/api/channel/${channelId}/fingerprint/reply`) replies++
  })
  try {
    const preview = await selectChannel(page, channelId, name)
    const sample = preview.probes[0]
    const region = page.getByRole('region', { name: 'Challenge 1', exact: true })
    let job: Job | undefined
    for (const round of [0, 1]) {
      await region.getByRole('button', { name: 'Paste reply', exact: true }).click()
      const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
      const text = replyText(sample.expected_count, round)
      await dialog.getByRole('textbox', { name: 'Reply', exact: true }).fill(text)
      const submitted = page.waitForResponse((response) =>
        new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/reply` && response.request().method() === 'POST'
      )
      await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
      const body = await (await submitted).json() as { success: boolean; data: Job }
      expect(body.success).toBe(true)
      job = body.data
      expect(job.revision).toBe(round + 1)
      await expect(dialog).toHaveCount(0)
      await expect(region.getByText(text, { exact: true })).toBeVisible()
      if (round === 0) {
        // Preserve both the generated-preview cache and the first recovered
        // snapshot in the same QueryClient before advancing the saved revision.
        const overviewLink = page.locator('a[href="/dashboard/overview"]').first()
        if (await overviewLink.count() === 0 || !(await overviewLink.isVisible())) {
          await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
          await page.getByRole('link', { name: 'Overview', exact: true }).click()
        } else {
          await overviewLink.click()
        }
        await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
        await page.goBack()
        await expect(region.getByText(text, { exact: true })).toBeVisible()
      }
    }
    if (!job) throw new Error('Manual evidence was not saved')
    const previewCount = previews
    recoveryPattern = `**/api/channel/${channelId}/fingerprint/preview/${preview.preview_id}`
    await page.route(recoveryPattern, async (route) => {
      recoveryReads++
      if (!failRecovery) {
        await route.continue()
        return
      }
      await new Promise<void>((resolve) => { releaseRecoveryRead = resolve })
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: false, message: 'Current fingerprint recovery read failed' }) })
    })
    // Exercise client-side navigation: the app and its QueryClient remain alive.
    const overviewLink = page.locator('a[href="/dashboard/overview"]').first()
    if (await overviewLink.count() === 0 || !(await overviewLink.isVisible())) {
      await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
      await page.getByRole('link', { name: 'Overview', exact: true }).click()
    } else {
      await overviewLink.click()
    }
    await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
    await page.goBack()
    await expect(page.getByRole('heading', { name: 'Channel fingerprint', exact: true })).toBeVisible()
    await expect.poll(() => recoveryReads).toBe(1)
    await expect(page.getByText(sample.prompt, { exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Paste reply', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Score reply', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Start check', exact: true })).toBeDisabled()
    expect(replies).toBe(2)
    await testInfo.attach(`R38-cached-manual-pending-${viewport.width}`, { body: await page.screenshot(), contentType: 'image/png' })
    releaseRecoveryRead?.()
    await expect(page.getByText('Current fingerprint recovery read failed', { exact: true })).toBeVisible()
    await expect(page.getByText(sample.prompt, { exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Paste reply', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Score reply', exact: true })).toHaveCount(0)
    await expect(page.getByRole('button', { name: 'Start check', exact: true })).toBeDisabled()
    await expect(page.getByText(replyText(sample.expected_count, 0), { exact: true })).toHaveCount(0)
    await expect(page.getByText(replyText(sample.expected_count, 1), { exact: true })).toHaveCount(0)
    failRecovery = false
    await page.getByRole('button', { name: 'Retry', exact: true }).click()
    await expect(region.getByText(replyText(sample.expected_count, 1), { exact: true })).toBeVisible()
    await expect(region.getByText('Manually entered', { exact: true })).toBeVisible()
    await expect(page.getByText('Current fingerprint recovery read failed', { exact: true })).toHaveCount(0)
    const retained = await apiRequest<Job>(page, `/api/channel/${channelId}/fingerprint/${job.id}`)
    expect(retained.data).toEqual(job)
    expect(recoveryReads).toBe(2)
    expect(previews).toBe(previewCount)
    expect(replies).toBe(2)
    expect(paidRequests).toBe(0)
    await region.getByRole('button', { name: 'Paste reply', exact: true }).click()
    const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
    const replacement = replyText(sample.expected_count, 3)
    await dialog.getByRole('textbox', { name: 'Reply', exact: true }).fill(replacement)
    const submitted = page.waitForResponse((response) =>
      new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/reply` && response.request().method() === 'POST'
    )
    await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
    const response = await submitted
    const body = await response.json() as { success: boolean; data: Job }
    expect(body.success).toBe(true)
    expect(response.request().postDataJSON().expected_revision).toBe(2)
    expect(body.data.revision).toBe(3)
    expect(body.data.requests_used).toBe(0)
    expect(body.data.tokens_used).toBe(0)
    await expect(dialog).toHaveCount(0)
    await expect(region.getByText(replacement, { exact: true })).toBeVisible()
    expect(previews).toBe(previewCount)
    expect(replies).toBe(3)
    expect(paidRequests).toBe(0)
    await testInfo.attach(`R38-cached-manual-recovered-${viewport.width}`, { body: await page.screenshot(), contentType: 'image/png' })
  } finally {
    releaseRecoveryRead?.()
    if (recoveryPattern) await page.unroute(recoveryPattern)
    await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
  }
})
}

for (const viewport of [{ width: 1440, height: 1000 }, { width: 375, height: 900 }]) {
  for (const outcome of ['complete sibling', 'cancel round']) {
    test(`R39 dialog Cancel reconciles a saved reply before ${outcome} at ${viewport.width}x${viewport.height}`, async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await page.setViewportSize(viewport)
      let providerCalls = 0
      let releaseSibling: (() => void) | undefined
      let releaseReply: (() => void) | undefined
      let preview: Preview | undefined
      let saved: Job | undefined
      let channelId: number | undefined
      let paidRequests = 0
      let replies = 0
      const provider = createServer(async (request, response) => {
        const chunks: Buffer[] = []
        for await (const chunk of request) chunks.push(Buffer.from(chunk))
        const body = JSON.parse(Buffer.concat(chunks).toString()) as { messages: { content: string }[] }
        const attempt = ++providerCalls
        if (attempt === 1) {
          response.writeHead(503, { 'Content-Type': 'application/json' })
          response.end('{"error":{"message":"fixture refusal"}}')
          return
        }
        if (attempt === 2) {
          await new Promise<void>((resolve) => {
            releaseSibling = resolve
            response.once('close', resolve)
          })
        }
        const sample = preview?.probes.find((entry) => entry.prompt === body.messages[0].content)
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end(JSON.stringify({ id: 'fingerprint-cancel-fixture', object: 'chat.completion', model: 'gpt-4.1',
          choices: [{ index: 0, message: { role: 'assistant', content: replyText(sample?.expected_count ?? 300, attempt) }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 10, completion_tokens: 5, total_tokens: 15 },
        }))
      })
      await new Promise<void>((resolve, reject) => {
        provider.once('error', reject)
        provider.listen(0, '127.0.0.1', resolve)
      })
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('Fingerprint provider has no port')
      page.on('request', (request) => {
        if (request.method() !== 'POST') return
        const path = new URL(request.url()).pathname
        if (path === `/api/channel/${channelId}/fingerprint` || path.endsWith('/retry')) paidRequests++
        if (path === `/api/channel/${channelId}/fingerprint/reply`) replies++
      })
      const replyPattern = '**/api/channel/*/fingerprint/reply'
      try {
        await loginAsRoot(page)
        const name = `e2e-fingerprint-cancel-${viewport.width}-${outcome}-${testInfo.retry}`
        channelId = await createChannel(page, name, `http://127.0.0.1:${address.port}`)
        preview = await selectChannel(page, channelId, name)
        await page.getByRole('button', { name: 'Start check', exact: true }).click()
        const failed = page.getByRole('region', { name: 'Challenge 1', exact: true })
        await expect(failed.getByText('Failed', { exact: true })).toBeVisible()
        await expect.poll(() => providerCalls).toBe(2)
        await page.route(replyPattern, async (route) => {
          // The application really saves revision 2; only delivery to its
          // browser is held while the operator cancels the dialog.
          const response = await route.fetch({ maxRetries: 0 })
          const body = await response.json() as { success: boolean; data: Job }
          expect(body.success).toBe(true)
          saved = body.data
          await new Promise<void>((resolve) => { releaseReply = resolve })
          await route.fulfill({ response }).catch(() => undefined)
        })
        await failed.getByRole('button', { name: 'Paste reply', exact: true }).click()
        const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
        const text = replyText(preview.probes[0].expected_count, 4)
        await dialog.getByRole('textbox', { name: 'Reply', exact: true }).fill(text)
        await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
        await expect.poll(() => saved?.revision).toBe(2)
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(dialog).toHaveCount(0)
        releaseReply?.()
        await expect(failed.getByText('Manually entered', { exact: true })).toBeVisible()
        await expect(failed.getByText(text, { exact: true })).toBeVisible()
        if (outcome === 'cancel round') {
          const cancelled = page.waitForResponse((response) =>
            response.request().method() === 'POST' && new URL(response.url()).pathname.endsWith('/cancel')
          )
          await page.getByRole('button', { name: 'Cancel', exact: true }).click()
          const response = await cancelled
          expect(response.request().postDataJSON().expected_revision).toBe(2)
          expect((await response.json() as { success: boolean }).success).toBe(true)
        }
        releaseSibling?.()
        await expect(page.getByRole('button', { name: 'Cancel', exact: true })).toHaveCount(0)
        const retained = await apiRequest<Job>(page, `/api/channel/${channelId}/fingerprint/${saved?.id}`)
        expect(retained.data?.revision).toBe(2)
        expect(retained.data?.state).not.toBe('running')
        expect(retained.data?.probes[0].source).toBe('manual')
        expect(retained.data?.probes[0].output).toBe(text)
        expect(paidRequests).toBe(1)
        expect(replies).toBe(1)
        expect(providerCalls).toBe(outcome === 'cancel round' ? 2 : 3)
        await testInfo.attach(`R39-cancel-saved-${outcome}-${viewport.width}`, { body: await page.screenshot(), contentType: 'image/png' })
      } finally {
        releaseReply?.()
        releaseSibling?.()
        await page.unroute(replyPattern)
        provider.closeAllConnections()
        await new Promise<void>((resolve) => provider.close(() => resolve()))
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      }
    })
  }

  test(`R39 recovers a lost successful manual response on the same page at ${viewport.width}x${viewport.height}`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize(viewport)
    await loginAsRoot(page)
    const name = `e2e-fingerprint-lost-ack-${viewport.width}-${testInfo.retry}`
    const channelId = await createChannel(page, name, 'http://127.0.0.1:1')
    const replyPattern = `**/api/channel/${channelId}/fingerprint/reply`
    let paidRequests = 0
    let previews = 0
    let replies = 0
    let recoveryReads = 0
    let loseResponse = true
    let saved: Job | undefined
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname
      if (request.method() === 'GET' && path.includes(`/api/channel/${channelId}/fingerprint/preview/`)) recoveryReads++
      if (request.method() !== 'POST') return
      if (path === `/api/channel/${channelId}/fingerprint` || path.endsWith('/retry')) paidRequests++
      if (path === `/api/channel/${channelId}/fingerprint/preview`) previews++
      if (path === `/api/channel/${channelId}/fingerprint/reply`) replies++
    })
    try {
      const preview = await selectChannel(page, channelId, name)
      const previewCount = previews
      await page.route(replyPattern, async (route) => {
        if (!loseResponse) {
          await route.continue()
          return
        }
        loseResponse = false
        // The real owner-bound POST saves and scores first. Only its return
        // transport fails; no response or server mutation is fabricated.
        const response = await route.fetch({ maxRetries: 0 })
        const body = await response.json() as { success: boolean; data: Job }
        expect(body.success).toBe(true)
        saved = body.data
        await route.abort('failed')
      })
      for (const index of [0, 1]) {
        loseResponse = true
        const sample = preview.probes[index]
        const region = page.getByRole('region', { name: `Challenge ${index + 1}`, exact: true, includeHidden: true })
        await region.getByRole('button', { name: 'Paste reply', exact: true }).click()
        const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
        const input = dialog.getByRole('textbox', { name: 'Reply', exact: true })
        const text = replyText(sample.expected_count, index)
        await input.fill(text)
        await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
        await expect(region.getByText('Manually entered', { exact: true })).toBeVisible()
        await expect(region.getByText(text, { exact: true })).toBeVisible()
        await expect(input).toHaveValue(text)
        await expect(input).toBeEnabled()
        expect(saved?.revision).toBe(index * 2 + 1)
        const replacement = replyText(sample.expected_count, index + 3)
        await input.fill(replacement)
        const submitted = page.waitForResponse((response) =>
          new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/reply` && response.request().method() === 'POST'
        )
        await dialog.getByRole('button', { name: 'Score reply', exact: true }).click()
        const response = await submitted
        const body = await response.json() as { success: boolean; data: Job }
        expect(body.success).toBe(true)
        expect(response.request().postDataJSON().expected_revision).toBe(index * 2 + 1)
        expect(body.data.revision).toBe(index * 2 + 2)
        expect(body.data.requests_used).toBe(0)
        expect(body.data.tokens_used).toBe(0)
        await expect(dialog).toHaveCount(0)
        await expect(region.getByText(replacement, { exact: true })).toBeVisible()
        const retained = await apiRequest<Job>(page, `/api/channel/${channelId}/fingerprint/${body.data.id}`)
        expect(retained.data).toEqual(body.data)
      }
      expect(recoveryReads).toBe(2)
      expect(previews).toBe(previewCount)
      expect(replies).toBe(4)
      expect(paidRequests).toBe(0)
      await testInfo.attach(`R39-lost-ack-recovered-${viewport.width}`, { body: await page.screenshot(), contentType: 'image/png' })
    } finally {
      await page.unroute(replyPattern)
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })

  test(`R39 offline manual replies and R40 reference result proportions at ${viewport.width}x${viewport.height}`, async ({ page, browser }, testInfo) => {
    test.setTimeout(180_000)
    await page.setViewportSize(viewport)
    await loginAsRoot(page)
    const name = `e2e-fingerprint-manual-${viewport.width}-${testInfo.retry}`
    const channelId = await createChannel(page, name, 'http://127.0.0.1:1')
    let paidRequests = 0
    let job: Job | undefined
    page.on('request', (request) => {
      const path = new URL(request.url()).pathname
      if (request.method() === 'POST' && (path === `/api/channel/${channelId}/fingerprint` || path.endsWith('/retry'))) paidRequests++
    })
    try {
      const preview = await selectChannel(page, channelId, name)
      for (const [index, sample] of preview.probes.entries()) {
        const region = page.getByRole('region', { name: `Challenge ${index + 1}`, exact: true })
        await region.getByRole('button', { name: 'Paste reply', exact: true }).click()
        const dialog = page.getByRole('dialog', { name: 'Paste reply', exact: true })
        await expect(dialog.getByText(sample.prompt, { exact: true })).toBeVisible()
        const input = dialog.getByRole('textbox', { name: 'Reply', exact: true })
        const score = dialog.getByRole('button', { name: 'Score reply', exact: true })
        await input.fill('   ')
        await expect(score).toBeDisabled()
        const text = replyText(sample.expected_count, index)
        await input.fill(text)
        const submitted = page.waitForResponse((response) =>
          new URL(response.url()).pathname === `/api/channel/${channelId}/fingerprint/reply` && response.request().method() === 'POST'
        )
        await score.click()
        const response = await submitted
        const body = await response.json() as { success: boolean; data: Job }
        expect(body.success).toBe(true)
        job = body.data
        expect(response.request().postDataJSON()).toEqual({ preview_id: preview.preview_id,
          model: preview.model, count: 3, probe_id: sample.id, text, expected_revision: index })
        await expect(dialog).toHaveCount(0)
        await expect(region.getByText('Manually entered', { exact: true })).toBeVisible()
        await expect(region.getByText(text, { exact: true })).toBeVisible()
        expect(job.requests_used).toBe(0)
        expect(job.tokens_used).toBe(0)
      }
      if (!job?.analysis?.Results.length) throw new Error('The real offline scorer did not return candidates')
      const beforeReload = job
      await page.reload()
      const result = page.getByRole('region', { name: 'Result', exact: true })
      const summary = result.getByRole('group', { name: 'Top match', exact: true })
      const title = summary.getByRole('heading', { name: job.analysis.PredictionName, exact: true })
      await expect(title).toBeVisible()
      await expect(title).toHaveCSS('font-weight', '700')
      await expect(summary.getByRole('img', { name: job.analysis.PredictionName, exact: true }).locator('svg')).toBeVisible()
      const candidates = result.getByRole('list', { name: 'Closest matches', exact: true })
      const rows = candidates.getByRole('listitem')
      await expect(rows).toHaveCount(Math.min(8, job.analysis.Results.length))
      if (job.analysis.Results.length > 8) {
        await result.getByRole('button', { name: `Show all ${job.analysis.Results.length} matches`, exact: true }).click()
        await expect(rows).toHaveCount(job.analysis.Results.length)
      }
      for (const [index, candidate] of job.analysis.Results.entries()) {
        await expect(rows.nth(index).getByText(candidate.DisplayName || candidate.Model, { exact: true })).toBeVisible()
        await expect(rows.nth(index).getByText(String(index + 1), { exact: true })).toBeVisible()
      }
      if (job.analysis.Results.length > 8) {
        await result.getByRole('button', { name: 'Show fewer matches', exact: true }).click()
        await expect(rows).toHaveCount(8)
      }
      await expect.poll(() => result.evaluate((element) => element.scrollWidth <= element.clientWidth + 1)).toBe(true)
      const strip = page.getByRole('group', { name: 'Samples', exact: true })
      const stripBox = await strip.boundingBox()
      const summaryBox = await summary.boundingBox()
      const candidateBox = await candidates.boundingBox()
      if (!stripBox || !summaryBox || !candidateBox) throw new Error('Result layout bounds are missing')
      expect(stripBox.y + stripBox.height).toBeLessThanOrEqual(summaryBox.y)
      expect(summaryBox.y + summaryBox.height).toBeLessThanOrEqual(candidateBox.y)
      const columns = await summary.evaluate((element) => getComputedStyle(element).gridTemplateColumns.split(' ').length)
      expect(columns).toBe(2)
      await expect(rows.first()).toHaveCSS('min-height', '48px')
      await strip.scrollIntoViewIfNeeded()
      const localOverview = await page.screenshot()
      await testInfo.attach(`new-api-result-${viewport.width}`, { body: localOverview, contentType: 'image/png' })
      const sampleToggle = strip.getByRole('button', { name: 'Challenge 2', exact: true })
      await expect(sampleToggle).toHaveAttribute('aria-expanded', 'false')
      await sampleToggle.click()
      await expect(sampleToggle).toHaveAttribute('aria-expanded', 'true')
      const detail = page.getByRole('region', { name: 'Challenge 2', exact: true })
      await detail.scrollIntoViewIfNeeded()
      await detail.getByRole('button', { name: 'Expand', exact: true }).click()
      const localSample = await page.screenshot()
      await testInfo.attach(`new-api-sample-${viewport.width}`, { body: localSample, contentType: 'image/png' })
      const saved = await apiRequest<Job>(page, `/api/channel/${channelId}/fingerprint/${job.id}`)
      expect(saved.data).toEqual(beforeReload)
      expect(saved.data?.probes.every((sample) => sample.source === 'manual')).toBe(true)
      expect(paidRequests).toBe(0)

      // Read-only reference capture: actual public client/manual scorer, no API
      // credentials, provider requests, DOM replacement or synthetic screenshots.
      const referenceContext = await browser.newContext({ viewport, locale: 'en-US', reducedMotion: 'reduce' })
      try {
        const reference = await referenceContext.newPage()
        await reference.goto('https://lm.ikale.io/?mode=manual')
        const disclaimer = reference.getByRole('button', {
          name: 'I understand',
          exact: true,
        })
        await expect(disclaimer).toBeVisible()
        await disclaimer.click()
        await expect(disclaimer).toBeHidden()
        const replies = reference.locator('textarea.fp-reply')
        await expect(replies).toHaveCount(3)
        for (const [index, sample] of preview.probes.entries()) {
          await replies.nth(index).fill(replyText(sample.expected_count, index))
        }
        const verify = reference.locator('.fp-actionbar button').last()
        await expect(verify).toBeEnabled({ timeout: 90_000 })
        await verify.click()
        await expect(reference.locator('.fp-result-summary')).toBeVisible({ timeout: 90_000 })
        await reference.locator('.fp-result-summary').evaluate((element) => element.closest('section')?.scrollIntoView({ block: 'start' }))
        const referenceOverview = await reference.screenshot()
        await testInfo.attach(`lm-ikale-result-${viewport.width}`, { body: referenceOverview, contentType: 'image/png' })
        await reference.locator('#sample-trigger-1').click()
        const referenceSamplePanel = reference.locator('#sample-panel-1')
        await expect(referenceSamplePanel).toBeVisible()
        await referenceSamplePanel.scrollIntoViewIfNeeded()
        const referenceSample = await reference.screenshot()
        await testInfo.attach(`lm-ikale-sample-${viewport.width}`, { body: referenceSample, contentType: 'image/png' })
        const comparisonPath = testInfo.outputPath(`fingerprint-side-by-side-${viewport.width}.html`)
        await writeFile(comparisonPath, `<!doctype html><meta charset="utf-8"><title>Fingerprint result visual comparison ${viewport.width}x${viewport.height}</title><style>body{margin:0;font:16px system-ui}main{display:flex;gap:16px}figure{margin:0}img{display:block;width:${viewport.width}px}figcaption{padding:12px}</style><main><figure><figcaption>new-api · ${viewport.width}x${viewport.height}</figcaption><img src="data:image/png;base64,${localOverview.toString('base64')}"></figure><figure><figcaption>lm.ikale.io · ${viewport.width}x${viewport.height}</figcaption><img src="data:image/png;base64,${referenceOverview.toString('base64')}"></figure></main>`)
        await testInfo.attach(`side-by-side-${viewport.width}`, { path: comparisonPath, contentType: 'text/html' })
        const sampleComparisonPath = testInfo.outputPath(`fingerprint-samples-side-by-side-${viewport.width}.html`)
        await writeFile(sampleComparisonPath, `<!doctype html><meta charset="utf-8"><title>Fingerprint sample visual comparison ${viewport.width}x${viewport.height}</title><style>body{margin:0;font:16px system-ui}main{display:flex;gap:16px}figure{margin:0}img{display:block;width:${viewport.width}px}figcaption{padding:12px}</style><main><figure><figcaption>new-api sample · ${viewport.width}x${viewport.height}</figcaption><img src="data:image/png;base64,${localSample.toString('base64')}"></figure><figure><figcaption>lm.ikale.io sample · ${viewport.width}x${viewport.height}</figcaption><img src="data:image/png;base64,${referenceSample.toString('base64')}"></figure></main>`)
        await testInfo.attach(`samples-side-by-side-${viewport.width}`, { path: sampleComparisonPath, contentType: 'text/html' })
      } finally {
        await referenceContext.close()
      }
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}
