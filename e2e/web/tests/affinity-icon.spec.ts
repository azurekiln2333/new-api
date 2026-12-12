import { expect, test } from '@playwright/test'
import { randomUUID } from 'node:crypto'
import { createServer } from 'node:http'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

type KeySnapshot = { id: string; rev: number }
type AffinityLog = { id: number; request_id: string; channel: number; other: string }
type AffinityMetadata = {
  admin_info?: {
    key_name?: string
    key_remark?: string
    channel_affinity?: { rule_name?: string; using_group?: string; key_fp?: string }
  }
}

for (const viewport of [
  { width: 1440, height: 1000, touch: false },
  { width: 375, height: 844, touch: true },
]) {
  test.describe(`R47 affinity icon ${viewport.width}px`, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('keeps affinity before long Key names and preserves full-value inspection and its cache action', async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      const credential = 'r47fictionalloopbackupstreamkey'
      let upstreamCalls = 0
      const provider = createServer((request, response) => {
        request.resume()
        request.on('end', () => {
          if (request.method !== 'POST' || request.url !== '/v1/chat/completions' || request.headers.authorization !== `Bearer ${credential}`) {
            response.writeHead(404).end()
            return
          }
          upstreamCalls += 1
          response.writeHead(200, { 'Content-Type': 'application/json' })
          response.end(JSON.stringify({
            id: `r47-completion-${upstreamCalls}`,
            object: 'chat.completion',
            created: 1_780_000_000,
            model: 'gpt-4o-mini',
            choices: [{ index: 0, message: { role: 'assistant', content: 'r47 loopback reply' }, finish_reason: 'stop' }],
            usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17, prompt_tokens_details: { cached_tokens: 4 } },
          }))
        })
      })
      await new Promise<void>((resolve, reject) => {
        provider.once('error', reject)
        provider.listen(0, '127.0.0.1', resolve)
      })
      let channelId: number | undefined
      let restorePolicy: Record<string, string> | undefined
      try {
        await loginAsRoot(page)
        await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
        const address = provider.address()
        if (!address || typeof address === 'string') throw new Error('The fixture upstream needs a loopback port')
        const suffix = randomUUID().slice(0, 8)
        const channelName = `r47-affinity-${suffix}`
        const ruleName = `R47 browser ${suffix}`
        const policy = await apiRequest<{ options: Record<string, string> }>(page, '/api/option/request_policy')
        const original = policy.data?.options
        if (!original || typeof original['channel_affinity_setting.rules'] !== 'string' || typeof original['channel_affinity_setting.enabled'] !== 'string') {
          throw new Error('The real request policy must expose its saved affinity options')
        }
        const rules: unknown = JSON.parse(original['channel_affinity_setting.rules'])
        if (!Array.isArray(rules)) throw new Error('The saved affinity rules must be an array')
        restorePolicy = {
          'channel_affinity_setting.enabled': original['channel_affinity_setting.enabled'],
          'channel_affinity_setting.rules': original['channel_affinity_setting.rules'],
        }
        await apiRequest(page, '/api/option/request_policy', {
          method: 'PATCH',
          data: { options: {
            'channel_affinity_setting.enabled': 'true',
            'channel_affinity_setting.rules': JSON.stringify([{
              name: ruleName, model_regex: ['^gpt-4o-mini$'], path_regex: ['^/pg/chat/completions$'],
              key_sources: [{ type: 'request_header', key: 'X-R47-Session' }],
              value_regex: '', ttl_seconds: 300, session_mode: 'prefer', skip_retry_on_failure: false,
              include_using_group: true, include_model_name: true, include_rule_name: true,
            }, ...rules]),
          } },
        })
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: { mode: 'multi_to_single', multi_key_mode: 'random', channel: {
            name: channelName, type: 1, status: 1, key: credential, models: 'gpt-4o-mini', group: 'default', priority: 32760,
            base_url: `http://127.0.0.1:${address.port}`,
            setting: JSON.stringify({ supported_endpoints: ['chat'], no_health_probes: true }),
          } },
        })
        channelId = created.data?.ids[0]
        if (!channelId) throw new Error('The R47 channel fixture was not created')
        const initial = await apiRequest<{ keys: KeySnapshot[] }>(page, '/api/channel/multi_key/manage', {
          method: 'POST', data: { channel_id: channelId, action: 'get_key_status' },
        })
        const selected = initial.data?.keys[0]
        if (!selected) throw new Error('The fixture needs a stable Key identity')
        let revision = selected.rev
        const snapshots: Array<{ log: AffinityLog; label: string; fingerprint: string }> = []
        for (const fixture of [
          { name: '界'.repeat(255), remark: 'Name wins over this independent note', label: '界'.repeat(255) },
          { name: '', remark: 'X'.repeat(255), label: 'X'.repeat(255) },
        ]) {
          const named = await apiRequest<{ rev: number }>(page, '/api/channel/multi_key/manage', {
            method: 'POST', data: { channel_id: channelId, action: 'set_key_name', key_entry_id: selected.id, expected_rev: revision, name: fixture.name },
          })
          if (!named.data) throw new Error('The Key name write must return its committed revision')
          const remarked = await apiRequest<{ rev: number }>(page, '/api/channel/multi_key/manage', {
            method: 'POST', data: { channel_id: channelId, action: 'set_key_remark', key_entry_id: selected.id, expected_rev: named.data.rev, remark: fixture.remark },
          })
          if (!remarked.data) throw new Error('The Key remark write must return its committed revision')
          revision = remarked.data.rev
          // The first request establishes the binding; the second genuinely
          // uses it. Both go through the real session-authenticated gateway.
          for (let attempt = 0; attempt < 2; attempt += 1) {
            const origin = new URL(page.url()).origin
            const response = await page.request.post(`${origin}/pg/chat/completions`, {
              headers: { ...(await sessionHeaders(page)), Origin: origin, 'X-R47-Session': `r47-${suffix}` },
              data: { model: 'gpt-4o-mini', group: 'default', stream: false, messages: [{ role: 'user', content: 'R47 browser fixture' }] },
              maxRetries: 0, maxRedirects: 0,
            })
            try {
              expect(response.ok()).toBe(true)
              expect(await response.json()).toMatchObject({ choices: [{ message: { content: 'r47 loopback reply' } }] })
            } finally {
              await response.dispose()
            }
          }
          const listed = await apiRequest<{ items: AffinityLog[] }>(page, '/api/log/', {
            params: { channel: channelId, type: 2, page_size: 100 },
          })
          const record = listed.data?.items.find((item) => {
            const metadata = JSON.parse(item.other) as AffinityMetadata
            return metadata.admin_info?.key_name === fixture.name && metadata.admin_info?.key_remark === fixture.remark && metadata.admin_info?.channel_affinity?.rule_name === ruleName
          })
          if (!record) throw new Error('The admitted request must produce a real affinity consume log')
          expect(record.channel).toBe(channelId)
          const affinity = (JSON.parse(record.other) as AffinityMetadata).admin_info?.channel_affinity
          if (!affinity?.key_fp) throw new Error('The real affinity log must retain its statistics fingerprint')
          snapshots.push({ log: record, label: fixture.label, fingerprint: affinity.key_fp })
        }
        expect(upstreamCalls).toBe(4)
        await page.addInitScript(() => {
          localStorage.setItem('usage-logs:mobile-view-mode', 'card')
          localStorage.setItem('usage-logs:common:root:column-visibility', '{}')
        })
        const target = `/usage-logs/common?${new URLSearchParams({ channel: String(channelId), type: '2', match: 'exact' })}`
        await page.goto(target)
        const amber = await page.evaluate(() => {
          const token = getComputedStyle(document.documentElement).getPropertyValue('--color-amber-500').trim()
          if (!token) throw new Error('The page must expose its original amber color token')
          const reference = document.createElement('span')
          reference.style.color = token
          document.body.append(reference)
          const color = getComputedStyle(reference).color
          reference.remove()
          return color
        })
        for (const [index, snapshot] of snapshots.entries()) {
          const row = page.getByRole(viewport.touch ? 'group' : 'row', { name: `Log Details #${snapshot.log.id}`, exact: true })
          await expect(row).toBeVisible()
          let display = row
          if (viewport.touch) {
            await row.getByRole('button', { name: /^Channel:/ }).click()
            display = page.getByRole('dialog', { name: 'Channel', exact: true })
            await expect(display).toBeVisible()
            await expect.poll(() => display.evaluate((element) => element.getAnimations().every((animation) => animation.playState === 'finished'))).toBe(true)
            expect(await display.textContent()).toContain(snapshot.label)
          }
          const key = display.getByLabel(`Key ${snapshot.label}`, { exact: true })
          const indicator = display.locator('button').filter({ has: page.locator('svg.lucide-sparkles') })
          await expect(indicator).toBeVisible()
          await expect(key).toBeVisible()
          const iconBounds = await indicator.boundingBox()
          const keyBounds = await key.boundingBox()
          if (!iconBounds || !keyBounds) throw new Error('Affinity and Key label need visible bounds')
          expect(iconBounds.width).toBeGreaterThanOrEqual(12)
          expect(iconBounds.x + iconBounds.width).toBeLessThanOrEqual(keyBounds.x + 1)
          expect(Math.abs(iconBounds.y + iconBounds.height / 2 - keyBounds.y - keyBounds.height / 2)).toBeLessThanOrEqual(2)
          await expect(indicator).toHaveAccessibleName('Channel Affinity')
          await expect(key.locator('span').first()).toHaveCSS('text-overflow', 'ellipsis')
          await expect(key).toHaveAttribute('title', snapshot.label)
          await expect.poll(() => display.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
          const sparkles = indicator.locator('svg.lucide-sparkles')
          await page.mouse.move(0, 0)
          await expect.poll(() => indicator.evaluate((element) => !element.matches(':hover') && element.getAnimations().every((animation) => animation.playState === 'finished'))).toBe(true)
          await expect(sparkles).toHaveCSS('color', amber)
          await expect(sparkles).toHaveCSS('fill', amber)
          await indicator.hover()
          await expect.poll(() => indicator.evaluate((element) => element.matches(':hover') && element.getAnimations().every((animation) => animation.playState === 'finished'))).toBe(true)
          await expect(sparkles).toHaveCSS('color', amber)
          await expect(sparkles).toHaveCSS('fill', amber)
          await page.screenshot({ path: testInfo.outputPath(`r47-affinity-${viewport.width}-${index}.png`), fullPage: true })
          if (!viewport.touch) {
            await key.locator('xpath=ancestor::*[@data-slot="tooltip-trigger"][1]').focus()
            const tooltip = page.locator('[data-slot="tooltip-content"]').filter({ hasText: `${channelName} #${channelId}` }).filter({ hasText: snapshot.label })
            await expect(tooltip).toBeVisible()
            expect(await tooltip.textContent()).toContain(snapshot.label)
            await page.keyboard.press('Escape')
            await expect(tooltip).toHaveCount(0)
          }
          const statsResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/log/channel_affinity_usage_cache')
          await indicator.click()
          const stats = page.getByRole('dialog', { name: 'Channel Affinity: Upstream Cache Hit', exact: true })
          await expect(stats).toBeVisible()
          const request = new URL((await statsResponse).url())
          expect(request.searchParams.get('rule_name')).toBe(ruleName)
          expect(request.searchParams.get('using_group')).toBe('default')
          expect(request.searchParams.get('key_fp')).toBe(snapshot.fingerprint)
          await expect(stats.getByText(ruleName, { exact: true })).toBeVisible()
          await expect(page.getByRole('dialog', { name: /^Log Details/ })).toHaveCount(0)
          await page.keyboard.press('Escape')
          await expect(stats).toHaveCount(0)
          if (viewport.touch) {
            await expect(display).toBeVisible()
            const closeChannel = display.getByRole('button', { name: 'Close', exact: true })
            await closeChannel.focus()
            await expect(closeChannel).toBeFocused()
            await page.keyboard.press('Escape')
            await expect(display).toHaveCount(0)
          }
        }
        await page.reload()
        const first = snapshots[0]
        const retainedRow = page.getByRole(viewport.touch ? 'group' : 'row', { name: `Log Details #${first.log.id}`, exact: true })
        await expect(retainedRow.getByLabel(`Key ${first.label}`, { exact: true })).toBeVisible()
        await page.mouse.move(0, 0)
        await page.keyboard.press('Escape')
        await expect(page.locator('[data-slot="tooltip-content"]')).toHaveCount(0)
        await page.getByRole('button', { name: 'Hide', exact: true }).click()
        expect(await retainedRow.evaluate((element) => element.outerHTML)).not.toContain(first.label)
        await page.getByRole('button', { name: 'Show', exact: true }).click()
        await expect(retainedRow.getByLabel(`Key ${first.label}`, { exact: true })).toBeVisible()
        const retained = await apiRequest<{ items: AffinityLog[] }>(page, '/api/log/', { params: { channel: channelId, type: 2, page_size: 100 } })
        for (const snapshot of snapshots) {
          expect(retained.data?.items.find((item) => item.id === snapshot.log.id)?.other).toBe(snapshot.log.other)
        }
      } finally {
        const cleanupErrors: unknown[] = []
        try {
          if (restorePolicy) await apiRequest(page, '/api/option/request_policy', { method: 'PATCH', data: { options: restorePolicy } })
        } catch (error) { cleanupErrors.push(error) }
        try {
          if (channelId !== undefined) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
        } catch (error) { cleanupErrors.push(error) }
        try {
          await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
        } catch (error) { cleanupErrors.push(error) }
        if (cleanupErrors.length) throw new AggregateError(cleanupErrors, 'Failed to clean up the R47 policy, channel and upstream fixture')
      }
    })
  })
}
