import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, mode: 'table' },
  { name: 'mobile', width: 390, height: 650, mode: 'card' },
  { name: '320px', width: 320, height: 650, mode: 'card' },
  { name: '375px', width: 375, height: 650, mode: 'card' },
]) {
  test(`the ${viewport.name} channel test dialog sends the edited prompt and preserves defaults`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width: viewport.width, height: viewport.height })
    await loginAsRoot(page)
    await page.evaluate((mode) => {
      localStorage.setItem('channels:view-mode', mode)
      localStorage.setItem('enable-tag-mode', 'false')
      localStorage.setItem('channel-status-filter', 'all')
    }, viewport.mode)
    const channelName = `E2E test prompt ${viewport.name} ${randomUUID().slice(0, 8)}`
    const configuredModels = [
      'gpt-4o-mini',
      ...Array.from({ length: 30 }, (_, index) => `prompt-fixture-${String(index + 2).padStart(2, '0')}`),
    ]
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: 1,
          key: 'sk-e2e-channel-test-prompt-fixture',
          base_url: 'https://channel-test-prompt.invalid',
          models: configuredModels.join(','),
          group: 'default',
          status: 1,
          setting: '{"supported_endpoints":["chat"]}',
        },
      },
    })
    expect(created.data?.ids).toHaveLength(1)
    const channelId = created.data?.ids[0]
    if (!channelId) throw new Error('The created prompt fixture has no channel ID')
    const testPath = `/api/channel/test/${channelId}`
    const testRequests: URL[] = []
    const mutations: string[] = []
    let nextSuccess = true

    try {
      await page.route(`**${testPath}*`, async (route) => {
        const request = route.request()
        if (new URL(request.url()).pathname !== testPath || request.method() !== 'GET') {
          await route.continue()
          return
        }
        testRequests.push(new URL(request.url()))
        await route.fulfill({
          status: 200,
          json: {
            success: nextSuccess,
            message: nextSuccess ? '' : 'Prompt fixture refusal',
            time: 0.012,
            upstream_status: nextSuccess ? 200 : 403,
            response_body: nextSuccess ? '{"reply":"prompt received"}' : '{"error":"fixture refusal"}',
            response_body_truncated: false,
          },
        })
      })
      page.on('request', (request) => {
        const pathname = new URL(request.url()).pathname
        if (request.method() === 'GET' || !pathname.startsWith('/api/channel')) return
        if (request.method() === 'POST' && pathname === '/api/channel/multi_key/manage') {
          const body = request.postDataJSON() as { action?: string; channel_id?: number }
          // Diagnostics read the stable single-Key snapshot through this POST.
          if (body.action === 'get_key_status' && body.channel_id === channelId) return
        }
        mutations.push(request.method())
      })
      await page.goto(`/channels?filter=${encodeURIComponent(channelName)}`)
      const channels = page.getByRole('region', { name: 'Channels', exact: true })
      const channelRow = channels.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(channelRow).toHaveCount(1)
      await expect(channelRow.getByText(channelName, { exact: true })).toBeVisible()
      if (viewport.mode === 'table') {
        await expect(channelRow).toHaveJSProperty('tagName', 'TR')
      } else {
        await expect(channelRow.locator('[data-activates-channel-details]')).toBeVisible()
      }
      await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Test Connection', exact: true }).click()

      const dialog = page.getByRole('dialog', {
        name: `Test Channel Connection: ${channelName}`,
        exact: true,
      })
      await expect(dialog).toBeVisible()
      const prompt = dialog.getByRole('textbox', { name: 'Test prompt', exact: true })
      const models = dialog.getByRole('region', { name: 'Channel models', exact: true })
      const modelRow = models.getByRole('row').filter({ has: page.getByText('gpt-4o-mini', { exact: true }) })
      const testModel = modelRow.getByRole('button', { name: 'Test Connection', exact: true })
      const footer = dialog.locator('[data-slot="dialog-footer"]')
      await expect(prompt).toHaveValue('hi')
      await expect(dialog.getByRole('button', { name: 'Test all 31 models', exact: true })).toBeEnabled()
      expect(testRequests).toHaveLength(0)

      // Use the existing model pagination and settings, not a substitute list.
      await dialog.getByRole('button', { name: 'Go to next page', exact: true }).click()
      await expect(models.getByText('prompt-fixture-31', { exact: true })).toBeVisible()
      await dialog.getByRole('button', { name: 'Go to previous page', exact: true }).click()
      await expect(modelRow).toBeVisible()
      await dialog.getByRole('button', { name: 'Settings', exact: true }).click()
      await expect(page.getByRole('combobox', { name: 'Endpoint Type', exact: true })).toBeVisible()
      await expect(page.getByRole('switch', { name: 'Stream Mode', exact: true })).toBeChecked()
      await page.keyboard.press('Escape')

      for (const stage of ['default', 'multiline']) {
        if (stage === 'multiline') {
          await prompt.fill(Array.from({ length: 24 }, (_, index) => `Line ${index + 1} 测试 👋`).join('\n'))
        }
        await expect(footer.getByRole('button', { name: 'Close', exact: true })).toBeInViewport()
        await expect(prompt).toBeInViewport()
        const geometry = await dialog.evaluate((element) => {
          const field = element.querySelector<HTMLTextAreaElement>('textarea')
          const region = element.querySelector<HTMLElement>('[role="region"]')
          const scroller = region?.querySelector<HTMLElement>('.overflow-auto')
          const footerElement = element.querySelector<HTMLElement>('[data-slot="dialog-footer"]')
          if (!field || !region || !scroller || !footerElement) {
            throw new Error('Missing prompt, real model scroller, region or footer')
          }
          const rect = (node: Element) => {
            const box = node.getBoundingClientRect()
            return { x: box.x, y: box.y, right: box.right, bottom: box.bottom, width: box.width, height: box.height }
          }
          return {
            dialog: rect(element), prompt: rect(field), models: rect(region), footer: rect(footerElement),
            scroller: { ...rect(scroller), clientHeight: scroller.clientHeight, scrollHeight: scroller.scrollHeight },
            field: { clientHeight: field.clientHeight, scrollHeight: field.scrollHeight, overflowY: getComputedStyle(field).overflowY, resize: getComputedStyle(field).resize },
            dialogClientHeight: element.clientHeight,
            dialogScrollHeight: element.scrollHeight,
            viewportWidth: window.innerWidth,
            viewportHeight: window.innerHeight,
            pageWidth: document.documentElement.scrollWidth,
            scrollerContainsPrompt: scroller.contains(field),
            scrollerContainsFooter: scroller.contains(footerElement),
          }
        })
        expect(geometry.pageWidth).toBeLessThanOrEqual(geometry.viewportWidth + 1)
        expect(geometry.dialog.x).toBeGreaterThanOrEqual(0)
        expect(geometry.dialog.right).toBeLessThanOrEqual(geometry.viewportWidth + 1)
        expect(geometry.dialog.y).toBeGreaterThanOrEqual(0)
        expect(geometry.dialog.bottom).toBeLessThanOrEqual(geometry.viewportHeight + 1)
        expect(geometry.dialogScrollHeight).toBeLessThanOrEqual(geometry.dialogClientHeight + 1)
        expect(geometry.prompt.x).toBeGreaterThanOrEqual(geometry.dialog.x)
        expect(geometry.prompt.right).toBeLessThanOrEqual(geometry.dialog.right + 1)
        expect(geometry.prompt.height).toBeGreaterThan(0)
        expect(geometry.prompt.height).toBeLessThan(geometry.dialog.height / 3)
        expect(geometry.prompt.bottom).toBeLessThanOrEqual(geometry.models.y + 1)
        expect(geometry.scroller.clientHeight).toBeGreaterThan(0)
        expect(geometry.scroller.scrollHeight).toBeGreaterThan(geometry.scroller.clientHeight)
        expect(geometry.models.bottom).toBeLessThanOrEqual(geometry.footer.y + 1)
        expect(geometry.footer.bottom).toBeLessThanOrEqual(geometry.dialog.bottom + 1)
        expect(geometry.scrollerContainsPrompt).toBe(false)
        expect(geometry.scrollerContainsFooter).toBe(false)
        expect(geometry.field.resize).toBe('none')
        expect(geometry.field.overflowY).toBe('auto')
        if (stage === 'multiline') {
          expect(geometry.field.scrollHeight).toBeGreaterThan(geometry.field.clientHeight)
        }
        const screenshot = testInfo.outputPath(`channel-test-prompt-${viewport.name}-${stage}.png`)
        await page.screenshot({ path: screenshot, animations: 'disabled' })
        await testInfo.attach(`channel-test-prompt-${viewport.name}-${stage}`, { path: screenshot, contentType: 'image/png' })
        await testInfo.attach(`channel-test-prompt-${viewport.name}-${stage}-geometry`, {
          body: JSON.stringify(geometry, null, 2), contentType: 'application/json',
        })
      }

      await dialog.getByPlaceholder('Filter models...', { exact: true }).fill('gpt-4o-mini')
      for (const value of ['hi', '', ' \n hi \t ']) {
        await prompt.fill(value)
        const response = page.waitForResponse((current) =>
          new URL(current.url()).pathname === testPath && current.request().method() === 'GET'
        )
        await testModel.click()
        await response
        await expect(models.getByText('Success', { exact: true })).toBeVisible()
        await expect(prompt).toBeEnabled()
        expect(Object.fromEntries(testRequests.at(-1)!.searchParams)).toEqual({ model: 'gpt-4o-mini', stream: 'true' })
      }

      const customPrompt = 'Reply with "OK"\n测试 👋 + & = # ?'
      await prompt.fill(` \n ${customPrompt} \t `)
      await expect(models.getByText('Not tested', { exact: true })).toBeVisible()
      const editedRequest = page.waitForRequest((request) =>
        new URL(request.url()).pathname === testPath && request.method() === 'GET'
      )
      await testModel.click()
      expect(Object.fromEntries(new URL((await editedRequest).url()).searchParams)).toEqual({
        model: 'gpt-4o-mini', stream: 'true', prompt: customPrompt,
      })
      await expect(models.getByText('Success', { exact: true })).toBeVisible()
      await expect(prompt).toBeEnabled()
      await modelRow.getByRole('button', { name: 'Details', exact: true }).click()
      const details = page.getByRole('dialog', { name: 'Response details', exact: true })
      await expect(details.getByText('{"reply":"prompt received"}', { exact: true })).toBeVisible()
      await expect(details.getByRole('button', { name: 'Copy', exact: true })).toBeVisible()
      await details.locator('[data-slot="sheet-close"]').click()
      await expect(details).not.toBeVisible()

      const boundary = `${'a'.repeat(3999)}😀`
      await prompt.fill(`${boundary}🚀`)
      await expect(prompt).toHaveValue(boundary)
      await expect(dialog.getByText('4000/4000 characters', { exact: false })).toBeVisible()
      const boundaryRequest = page.waitForRequest((request) =>
        new URL(request.url()).pathname === testPath && request.method() === 'GET'
      )
      await testModel.click()
      expect(new URL((await boundaryRequest).url()).searchParams.get('prompt')).toBe(boundary)
      await expect(models.getByText('Success', { exact: true })).toBeVisible()
      await expect(prompt).toBeEnabled()
      await prompt.fill(customPrompt)
      await dialog.getByRole('button', { name: 'Test 1 matching models', exact: true }).click()
      await expect(models.getByText('Success', { exact: true })).toBeVisible()
      await expect(prompt).toBeEnabled()
      expect(Object.fromEntries(testRequests.at(-1)!.searchParams)).toEqual({
        model: 'gpt-4o-mini', stream: 'true', prompt: customPrompt,
      })
      await dialog.getByRole('button', { name: 'Select successful models (1)', exact: true }).click()
      await expect(dialog.getByRole('checkbox', { name: 'Select model gpt-4o-mini', exact: true })).toBeChecked()
      await expect(dialog.getByRole('button', { name: 'Copy selected models', exact: true })).toBeVisible()

      nextSuccess = false
      await testModel.click()
      await expect(models.getByText('Failed', { exact: true })).toBeVisible()
      await dialog.getByRole('button', { name: 'Delete failed models (1)', exact: true }).click()
      const confirmation = page.getByRole('alertdialog', { name: 'Delete failed models', exact: true })
      await expect(confirmation).toBeVisible()
      await confirmation.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(confirmation).not.toBeVisible()
      await expect(modelRow).toBeVisible()
      expect(testRequests).toHaveLength(7)
      expect(mutations).toEqual([])
      await footer.getByRole('button', { name: 'Close', exact: true }).click()
      await expect(dialog).not.toBeVisible()
      await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Test Connection', exact: true }).click()
      await expect(prompt).toHaveValue('hi')
      await expect(dialog.getByRole('button', { name: 'Test all 31 models', exact: true })).toBeEnabled()
      await expect(models.getByText('Success', { exact: true })).toHaveCount(0)
      await expect(models.getByText('Failed', { exact: true })).toHaveCount(0)
      expect(testRequests).toHaveLength(7)
      const stored = await apiRequest<{ models: string; setting: string }>(page, `/api/channel/${channelId}`)
      expect(stored.data?.models).toBe(configuredModels.join(','))
      expect(stored.data?.setting).toBe('{"supported_endpoints":["chat"]}')
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}
