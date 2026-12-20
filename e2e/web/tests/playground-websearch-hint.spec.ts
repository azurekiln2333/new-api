import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const width of [1440, 375]) {
  test(`Playground shows the Web Search support notice before sending at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 844 })
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 8)
    const model = `web-search-hint-${suffix}`
    const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: `web-search-hint-${suffix}`,
          type: 1,
          status: 1,
          key: `sk-web-search-hint-${suffix}`,
          models: model,
          group: 'default',
          base_url: 'http://127.0.0.1:1',
        },
      },
    })
    const channelId = channel.data?.ids?.[0]
    if (!channelId) throw new Error('The Web Search hint channel was not created')

    let chatRequests = 0
    page.on('request', (request) => {
      if (
        request.method() === 'POST' &&
        new URL(request.url()).pathname === '/pg/chat/completions'
      ) {
        chatRequests += 1
      }
    })

    try {
      const self = await apiRequest<{ id: number }>(page, '/api/user/self')
      if (!self.data?.id) throw new Error('The signed-in account is required')
      await page.evaluate(({ userId, model }) => {
        localStorage.setItem(`playground_config:${userId}`, JSON.stringify({
          version: 1,
          data: { group: 'default', model, stream: false, web_search: false },
        }))
      }, { userId: self.data.id, model })
      await page.goto('/playground')
      const composer = page.getByPlaceholder('Ask anything', { exact: true })
      await expect(composer).toBeVisible()
      const inputArea = page.getByTestId('playground-input-area')
      await expect(inputArea).toHaveCount(1)
      const composerForm = page.locator('form').filter({ has: composer })
      await expect(composerForm).toHaveCount(1)

      const search = composerForm.getByRole('button', { name: 'Search', exact: true })
      await expect(search).toHaveCount(1)
      await expect(search).toHaveAttribute('aria-pressed', 'false')
      await expect(inputArea.getByRole('status')).toHaveCount(0)
      await search.click()
      await expect(search).toHaveAttribute('aria-pressed', 'true')
      const notice = inputArea.getByRole('status')
      await expect(notice).toContainText(
        `Native Web Search support has not been verified for ${model}.`
      )
      await expect(notice).toContainText(
        'The upstream may reject a request with Web Search enabled.'
      )
      await composer.fill('Keep this draft')
      await notice.getByRole('button', { name: 'Turn off Web Search', exact: true }).click()
      await expect(search).toHaveAttribute('aria-pressed', 'false')
      await expect(notice).toHaveCount(0)
      await expect(composer).toHaveValue('Keep this draft')
      expect(chatRequests).toBe(0)
    } finally {
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    }
  })
}
