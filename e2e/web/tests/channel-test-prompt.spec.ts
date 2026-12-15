import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000 },
  { name: 'mobile', width: 390, height: 650 },
]) {
  test(`the ${viewport.name} channel test dialog sends the edited prompt and preserves defaults`, async ({ page }, testInfo) => {
    await page.setViewportSize(viewport)
    await loginAsRoot(page)
    const channelName = `E2E test prompt ${viewport.name} ${testInfo.retry}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: 1,
          key: 'sk-e2e-channel-test-prompt-fixture',
          base_url: 'https://channel-test-prompt.invalid',
          models: 'gpt-4o-mini',
          group: 'default',
          status: 1,
          setting: '{"supported_endpoints":["chat"]}',
        },
      },
    })
    expect(created.data?.ids).toHaveLength(1)
    const channelId = created.data!.ids[0]!
    expect(channelId).toBeGreaterThan(0)
    const testPath = `/api/channel/test/${channelId}`
    const testRequests: URL[] = []

    try {
      await page.route(`**${testPath}*`, async (route) => {
        testRequests.push(new URL(route.request().url()))
        await route.fulfill({
          status: 200,
          json: {
            success: true,
            message: '',
            time: 0.012,
            upstream_status: 200,
            response_body: '{"reply":"prompt received"}',
            response_body_truncated: false,
          },
        })
      })
      await page.goto(`/channels?filter=${encodeURIComponent(channelName)}`)
      const channels = page.getByRole('region', { name: 'Channels', exact: true })
      await expect(channels.getByText(channelName, { exact: true })).toBeVisible()
      await channels.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Test Connection', exact: true }).click()

      const dialog = page.getByRole('dialog', {
        name: `Test Channel Connection: ${channelName}`,
      })
      await expect(dialog).toBeVisible()
      const prompt = dialog.getByRole('textbox', { name: 'Test prompt', exact: true })
      const models = dialog.getByRole('region', { name: 'Channel models', exact: true })
      const testModel = models.getByRole('button', { name: 'Test Connection', exact: true })
      await expect(prompt).toHaveValue('hi')
      await expect(dialog.getByRole('button', { name: 'Test all 1 models', exact: true })).toBeEnabled()

      for (const value of ['hi', '', ' \n hi \t ']) {
        await prompt.fill(value)
        const response = page.waitForResponse((current) =>
          new URL(current.url()).pathname === testPath && current.request().method() === 'GET'
        )
        await testModel.click()
        await response
        await expect(models.getByText('Success', { exact: true })).toBeVisible()
        await expect(prompt).toBeEnabled()
        const query = testRequests.at(-1)!.searchParams
        expect(Object.fromEntries(query)).toEqual({ model: 'gpt-4o-mini', stream: 'true' })
      }

      const customPrompt = 'Reply with "OK"\n测试 👋 + & = # ?'
      await prompt.fill(` \n ${customPrompt} \t `)
      await expect(models.getByText('Not tested', { exact: true })).toBeVisible()
      const editedRequest = page.waitForRequest((request) =>
        new URL(request.url()).pathname === testPath && request.method() === 'GET'
      )
      await testModel.click()
      const request = await editedRequest
      expect(Object.fromEntries(new URL(request.url()).searchParams)).toEqual({
        model: 'gpt-4o-mini',
        stream: 'true',
        prompt: customPrompt,
      })
      await expect(models.getByText('Success', { exact: true })).toBeVisible()
      await expect(prompt).toBeEnabled()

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
      await expect(dialog.getByRole('button', { name: 'Close', exact: true }).last()).toBeInViewport()
      expect(testRequests).toHaveLength(5)

      await dialog.getByRole('button', { name: 'Close', exact: true }).last().click()
      await expect(dialog).not.toBeVisible()
      await channels.getByRole('button', { name: 'Open menu', exact: true }).click()
      await page.getByRole('menuitem', { name: 'Test Connection', exact: true }).click()
      await expect(prompt).toHaveValue('hi')
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}
