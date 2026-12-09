import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const mobile of [false, true]) {
  test(`${mobile ? 'card' : 'row'} optional channel models create empty, save, clear and reopen without wildcard routes`, async ({ page }, testInfo) => {
    await page.setViewportSize(mobile
      ? { width: 390, height: 844 }
      : { width: 1440, height: 1000 })
    await loginAsRoot(page)
    const prefix = `optional-models-${randomUUID().slice(0, 8)}`
    const model = `${prefix}-model`
    const name = `${prefix}-channel`
    const ids: number[] = []
    try {
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, mobile ? 'card' : 'table')
      await page.goto(`/channels/?filter=${prefix}`)
      await page.getByRole('button', {
        name: mobile ? 'Create' : 'Create Channel', exact: true,
      }).click()
      const create = page.getByRole('dialog', { name: 'Create Channel', exact: true })
      await create.getByRole('option', { name: 'OpenAI Built-in #1', exact: true }).click()
      await create.getByRole('textbox', { name: 'Name *', exact: true }).fill(name)
      await create.getByRole('textbox', { name: 'API Key *', exact: true }).fill(`sk-${prefix}`)
      const models = create.getByRole('group', { name: 'Models', exact: true })
      await expect(models.getByRole('combobox', { name: 'Select models or add custom ones', exact: true })).toHaveValue('')
      const createResponse = page.waitForResponse((response) =>
        /^\/api\/channel\/?$/.test(new URL(response.url()).pathname) &&
        response.request().method() === 'POST' &&
        (response.status() < 300 || response.status() >= 400)
      )
      await create.getByRole('button', { name: 'Create Channel', exact: true }).click()
      const created = await createResponse
      const createdBody = await created.json() as { success: boolean; data?: { ids?: number[] } }
      if (createdBody.data?.ids) ids.push(...createdBody.data.ids)
      expect(created.ok()).toBe(true)
      expect(createdBody.success).toBe(true)
      expect(ids).toHaveLength(1)
      const id = ids[0]
      expect(created.request().postDataJSON().channel.models).toBe('')
      await expect(create).toHaveCount(0)
      const row = page.locator(`[data-sortable-id="channel:${id}"]`)
      await expect(row).toBeVisible()
      const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
      for (const phase of ['empty create', 'configured', 'cleared', 'omitted after clear'] as const) {
        if (phase === 'omitted after clear') {
          await apiRequest(page, '/api/channel/', {
            method: 'PUT', data: { id, name },
          })
          await page.reload()
        }
        if (mobile) {
          await row.getByRole('button', { name: 'Open menu', exact: true }).click()
          await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
        } else {
          await row.getByRole('button', { name: 'Edit', exact: true }).click()
        }
        await expect(editor.getByRole('textbox', { name: 'Name *', exact: true })).toHaveValue(name)
        const group = editor.getByRole('group', { name: 'Models', exact: true })
        const picker = group.getByRole('combobox', { name: 'Select models or add custom ones', exact: true })
        if (phase === 'configured') {
          await expect(group.getByRole('button', { name: model, exact: true })).toBeVisible()
          await editor.getByRole('button', { name: 'Clear All', exact: true }).click()
          await expect(group.getByRole('button', { name: model, exact: true })).toHaveCount(0)
        } else {
          await expect(picker).toHaveValue('')
          await expect(group.locator('[data-slot="combobox-chip"]')).toHaveCount(0)
          await expect(editor.getByRole('button', { name: 'Clear All', exact: true })).toBeDisabled()
          if (phase === 'empty create') {
            // A current catalog suggestion must never be selected implicitly;
            // adding an explicit name still saves through the same form.
            await picker.fill(`${model},`)
            if (await picker.getAttribute('aria-expanded') === 'true') {
              await page.keyboard.press('Escape')
            }
            await expect(group.getByRole('button', { name: model, exact: true })).toBeVisible()
          } else {
            if (mobile) {
              await picker.scrollIntoViewIfNeeded()
              await expect(picker).toBeInViewport()
            }
            await page.screenshot({
              path: testInfo.outputPath(`optional-models-${mobile ? 'mobile' : 'desktop'}-${phase}.png`),
              animations: 'disabled',
              fullPage: true,
            })
            await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
            await expect(editor).toHaveCount(0)
            continue
          }
        }
        const savedResponse = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/channel/' &&
          response.request().method() === 'PUT'
        )
        await editor.getByRole('button', { name: 'Update Channel', exact: true }).click()
        const saved = await savedResponse
        expect(saved.ok()).toBe(true)
        expect((await saved.json() as { success: boolean }).success).toBe(true)
        expect(saved.request().postDataJSON().models).toBe(phase === 'empty create' ? model : '')
        await expect(editor).toHaveCount(0)
        const stored = await apiRequest<{ models: string }>(page, `/api/channel/${id}`)
        expect(stored.data?.models).toBe(phase === 'empty create' ? model : '')
        if (phase === 'empty create') {
          await apiRequest(page, '/api/channel/', { method: 'PUT', data: { id, name } })
          const omitted = await apiRequest<{ models: string }>(page, `/api/channel/${id}`)
          expect(omitted.data?.models).toBe(model)
        }
        await page.reload()
      }
      const catalog = await apiRequest<Array<{ model: string }>>(
        page, '/api/channel/model_priority/models'
      )
      expect(catalog.data).toBeDefined()
      expect(catalog.data?.some((entry) => entry.model === model)).toBe(false)
      await page.goto('/models/routing')
      if (catalog.data?.length) {
        await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(prefix)
      } else {
        await expect(page.getByText('No models available', { exact: true })).toBeVisible()
      }
      await expect(page.getByRole('article', { name: model, exact: true })).toHaveCount(0)
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })

  test(`${mobile ? 'card' : 'row'} visibility persists and filters without disabling the channel`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)
    const prefix = `visibility-${randomUUID().slice(0, 8)}`
    const ids: number[] = []
    try {
      for (const suffix of ['hide', 'keep']) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `${prefix}-${suffix}`, type: 1, key: `sk-${prefix}-${suffix}`,
              models: 'gpt-4o', group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        ids.push(created.data!.ids[0])
      }
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
      }, mobile ? 'card' : 'table')
      await page.goto(`/channels/?filter=${prefix}`)
      const hiddenRow = page.locator(`[data-sortable-id="channel:${ids[0]}"]`)
      const visibleRow = page.locator(`[data-sortable-id="channel:${ids[1]}"]`)
      await expect(hiddenRow).toBeVisible()
      await expect(visibleRow).toBeVisible()
      await hiddenRow.getByRole('button', { name: 'Hide', exact: true }).click()
      await expect(hiddenRow.getByText('Hidden', { exact: true })).toBeVisible()
      await expect(hiddenRow.getByRole('button', { name: 'Disable', exact: true })).toBeVisible()

      const region = page.getByRole('region', { name: 'Channels', exact: true })
      await region.getByRole('button', { name: /^Status/ }).click()
      await page.getByRole('option', { name: 'Not hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(hiddenRow).toHaveCount(0)
      await expect(visibleRow).toBeVisible()
      await region.getByRole('button', { name: /^Status/ }).click()
      await page.getByRole('option', { name: 'Hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(hiddenRow).toBeVisible()
      await expect(visibleRow).toHaveCount(0)
      await page.reload()
      await expect(hiddenRow.getByText('Hidden', { exact: true })).toBeVisible()
      await expect(visibleRow).toHaveCount(0)
      const stored = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(stored.data?.hidden).toBe(true)
      expect(stored.data?.status).toBe(1)
      await hiddenRow.getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(hiddenRow).toHaveCount(0)
      const unhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(unhidden.data?.hidden).toBe(false)
      expect(unhidden.data?.status).toBe(1)
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}
