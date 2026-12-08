import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const mobile of [false, true]) {
  test(`Model routing ${mobile ? 'mobile' : 'desktop'} saves weighted peers in All Groups and redirects priority links`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await loginAsRoot(page)
    const model = `e2e-routing-${randomUUID()}`
    const ids: number[] = []
    try {
      for (const channel of [
        { name: 'Primary', priority: 30, weight: 1 },
        { name: 'Backup', priority: 10, weight: 3 },
      ]) {
        const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              type: 1,
              name: `${model}-${channel.name}`,
              key: `sk-e2e-routing-${channel.name}`,
              base_url: 'https://routing-fixture.invalid',
              models: model,
              group: 'default',
              status: 1,
              priority: channel.priority,
              weight: channel.weight,
            },
          },
        })
        expect(created.data?.id).toBeGreaterThan(0)
        ids.push(created.data!.id)
      }

      await page.goto('/models/')
      const routing = page.getByRole('tab', { name: 'Model routing', exact: true })
      await expect(routing).toHaveAttribute('aria-selected', 'true')
      await expect(page.getByRole('tab', { name: 'Model priority', exact: true })).toHaveCount(0)
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      const group = page.getByRole('combobox', { name: 'Group', exact: true })
      await group.click()
      await page.getByRole('option', { name: 'All Groups', exact: true }).click()
      await expect(group).toHaveText('All Groups')
      await expect(page.getByText('All Groups is a configuration scope', { exact: true })).toBeVisible()
      const card = page.getByRole('article', { name: model, exact: true })
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      const priorities = card.getByRole('region', { name: 'Model priority', exact: true })
      const source = priorities.getByRole('button', { name: `Reorder channel ${ids[1]}`, exact: true })
      const targetCard = priorities.locator(`[data-sortable-id="channel:${ids[0]}"]`)
      await expect(source).toBeEnabled()
      await source.scrollIntoViewIfNeeded()
      const start = await source.boundingBox()
      expect(start).not.toBeNull()
      const saved = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.origin === new URL(page.url()).origin &&
          url.pathname === '/api/channel/model_priority/reorder' &&
          response.request().method() === 'POST' &&
          response.request().postDataJSON().preview !== true
      })
      await page.mouse.move(start!.x + start!.width / 2, start!.y + start!.height / 2)
      await page.mouse.down()
      // Freeze drag geometry after revealing the target. On a phone the two
      // channel cards need not fit in the viewport at the same time.
      await targetCard.scrollIntoViewIfNeeded()
      const target = await targetCard.boundingBox()
      expect(target).not.toBeNull()
      await page.mouse.move(target!.x + target!.width / 2, target!.y + target!.height / 2, { steps: 8 })
      await expect(page.getByText('Release to join priority 30', { exact: true })).toBeVisible()
      await page.mouse.up()
      const response = await saved
      expect(response.request().postDataJSON()).toMatchObject({
        model, group: '', id: ids[1], target_id: ids[0], position: 'same',
      })
      expect(response.ok()).toBe(true)
      expect((await response.json()).success).toBe(true)
      await expect(priorities.getByText('Weighted peers', { exact: true })).toBeVisible()
      await expect(card.getByText('Model priority override', { exact: true })).toBeVisible()

      await page.reload()
      await expect(routing).toHaveAttribute('aria-selected', 'true')
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      await group.click()
      await page.getByRole('option', { name: 'All Groups', exact: true }).click()
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      await expect(priorities.getByText('Weighted peers', { exact: true })).toBeVisible()
      for (const id of ids) {
        await expect(priorities.locator(`[data-sortable-id="channel:${id}"] [data-column-id="priority"]`)).toHaveText('30')
      }
      await expect(card.getByText('Equal-priority channels are weighted peers, not a serial order', { exact: true })).toBeVisible()
      await expect(card.getByText('Model priority override', { exact: true })).toBeVisible()

      for (const url of ['/models/?section=priority', '/models/priority']) {
        await page.goto(url)
        await expect(page).toHaveURL(/\/models\/routing(?:[?#]|$)/)
        expect(new URL(page.url()).searchParams.has('section')).toBe(false)
        await expect(routing).toHaveAttribute('aria-selected', 'true')
        await expect(page.getByRole('tab', { name: 'Model priority', exact: true })).toHaveCount(0)
      }
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}
