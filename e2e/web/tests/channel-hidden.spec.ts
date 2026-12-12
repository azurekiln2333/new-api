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

  test(`${mobile ? 'card' : 'row'} status filters isolate hidden channels and Unhide restores their original status`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)
    const prefix = `visibility-${randomUUID().slice(0, 8)}`
    const ids: number[] = []
    try {
      for (const suffix of ['hide-enabled', 'hide-disabled', 'keep-enabled', 'keep-disabled']) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `${prefix}-${suffix}`,
              type: 1,
              key: `sk-${prefix}-${suffix}`,
              models: 'gpt-4o',
              group: 'default',
            },
          },
        })
        expect(created.data?.ids).toHaveLength(1)
        ids.push(created.data!.ids[0])
      }
      for (const id of [ids[1], ids[3]]) {
        await apiRequest(page, `/api/channel/${id}/status`, {
          method: 'POST',
          data: { status: 2 },
        })
      }
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, mobile ? 'card' : 'table')
      await page.goto(`/channels/?filter=${prefix}`)
      const rows = ids.map((id) => page.locator(`[data-sortable-id="channel:${id}"]`))
      for (const row of rows) await expect(row).toBeVisible()
      for (const row of rows.slice(0, 2)) {
        await row.getByRole('button', { name: 'Hide', exact: true }).click()
        await expect(row).toHaveCount(0)
      }
      await expect(rows[2]).toBeVisible()
      await expect(rows[3]).toBeVisible()

      const region = page.getByRole('region', { name: 'Channels', exact: true })
      const status = region.getByRole('button', { name: /^Status/ })
      for (const selection of [
        { label: 'Enabled', visible: [2] },
        { label: 'Disabled', visible: [3] },
        { label: 'All', visible: [2, 3] },
        { label: 'Hidden', visible: [0, 1] },
      ]) {
        await status.click()
        const popupId = await status.getAttribute('aria-controls')
        expect(popupId).toBeTruthy()
        const popup = page.locator(`[id="${popupId}"]`)
        for (const label of ['All', 'Enabled', 'Disabled', 'Hidden']) {
          await expect(popup.getByRole('option', { name: label, exact: true })).toBeVisible()
        }
        await expect(popup.getByRole('option', { name: 'Not hidden', exact: true })).toHaveCount(0)
        await popup.getByRole('option', { name: selection.label, exact: true }).click()
        await page.keyboard.press('Escape')
        for (const [index, row] of rows.entries()) {
          if (selection.visible.includes(index)) await expect(row).toBeVisible()
          else await expect(row).toHaveCount(0)
        }
      }
      await page.reload()
      for (const row of rows.slice(0, 2)) {
        await expect(row.getByText('Hidden', { exact: true })).toBeVisible()
      }
      for (const [index, expectedStatus] of [[0, 1], [1, 2]]) {
        const stored = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[index]}`)
        expect(stored.data?.hidden).toBe(true)
        expect(stored.data?.status).toBe(expectedStatus)
      }
      await rows[0].getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(rows[0]).toHaveCount(0)
      await expect(rows[1]).toBeVisible()
      await status.click()
      await page.getByRole('option', { name: 'Enabled', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(rows[0]).toBeVisible()
      await expect(rows[2]).toBeVisible()
      await expect(rows[1]).toHaveCount(0)
      await expect(rows[3]).toHaveCount(0)
      const unhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[0]}`)
      expect(unhidden.data?.hidden).toBe(false)
      expect(unhidden.data?.status).toBe(1)
      await status.click()
      await page.getByRole('option', { name: 'Hidden', exact: true }).click()
      await page.keyboard.press('Escape')
      await rows[1].getByRole('button', { name: 'Unhide', exact: true }).click()
      await expect(rows[1]).toHaveCount(0)
      await status.click()
      await page.getByRole('option', { name: 'Disabled', exact: true }).click()
      await page.keyboard.press('Escape')
      await expect(rows[1]).toBeVisible()
      await expect(rows[3]).toBeVisible()
      await expect(rows[0]).toHaveCount(0)
      await expect(rows[2]).toHaveCount(0)
      const disabledUnhidden = await apiRequest<{ hidden: boolean; status: number }>(page, `/api/channel/${ids[1]}`)
      expect(disabledUnhidden.data?.hidden).toBe(false)
      expect(disabledUnhidden.data?.status).toBe(2)
    } finally {
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}

for (const width of [1440, 375]) {
  test(`deleted channel groups warn without changing saved routing at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const name = `r43-warning-${randomUUID().slice(0, 8)}`
    const group = `${name}-group`
    const model = `${name}-model`
    const options = await apiRequest<Array<{ key: string; value: string }>>(page, '/api/option/')
    const originalGroups = options.data?.find((option) => option.key === 'GroupRatio')?.value
    if (originalGroups === undefined) throw new Error('The configured groups were not returned')
    const configured = JSON.parse(originalGroups) as Record<string, number>
    const ids: number[] = []
    type RouteOrder = { revision: string; custom: boolean; items: Array<{ entry_id: string }> }
    try {
      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: JSON.stringify({ ...configured, [group]: 0 }) },
      })
      for (const [index, groups] of [`default,${group}`, 'default'].entries()) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST', data: { mode: 'single', channel: {
            name: `${name}-${index}`, type: 1, key: `r43-warning-fixture-${index}`,
            status: 1, group: groups, models: model, priority: index === 0 ? 100 : 10,
          } },
        })
        const id = created.data?.ids[0]
        if (!id) throw new Error('The group-warning fixture channel was not created')
        ids.push(id)
      }
      const inherited = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      if (!inherited.data) throw new Error('The route fixture was not returned')
      const route = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', {
        method: 'POST', data: {
          model, group: 'default', revision: inherited.data.revision,
          entry_ids: inherited.data.items.map((item) => item.entry_id).reverse(),
        },
      })
      expect(route.data?.custom).toBe(true)
      const priority = await apiRequest(page, '/api/channel/model_priority/order', { params: { model, group: 'default' } })
      const snapshots = await Promise.all(ids.map((id) => apiRequest(page, `/api/channel/${id}`)))
      const cardMode = width === 375
      await page.evaluate((mode) => {
        localStorage.setItem('channels:view-mode', mode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, cardMode ? 'card' : 'table')
      const initialGroupRead = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/group/' && response.request().method() === 'GET')
      await page.goto(`/channels/?filter=${name}`)
      const initialGroupResponse = await initialGroupRead
      expect(initialGroupResponse.ok()).toBe(true)
      expect((await initialGroupResponse.json()).data).toContain(group)
      const rows = ids.map((id) => page.locator(`[data-sortable-id="channel:${id}"]`))
      for (const row of rows) await expect(row).toBeVisible()
      await expect(page.getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: originalGroups },
      })
      const region = page.getByRole('region', { name: 'Channels', exact: true })
      const refresh = region.getByRole('button', { name: 'Refresh', exact: true })
      let routeWrites = 0
      page.on('request', (request) => {
        if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/channel/model_key_route/order') routeWrites++
      })
      const groupRead = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/group/' && response.request().method() === 'GET')
      await refresh.click()
      expect((await groupRead).ok()).toBe(true)
      if (cardMode) {
        await expect(rows[0].getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
        await expect(rows[1].getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
        await rows[0].getByRole('button', { name: `${name}-0`, exact: true }).click()
        const drawer = page.getByRole('dialog', { name: `${name}-0`, exact: true })
        const warning = drawer.getByRole('note', { name: 'Group no longer exists', exact: true })
        await expect(warning.getByText('Group no longer exists', { exact: true })).toBeVisible()
        await expect(warning.getByText(group, { exact: true })).toBeVisible()
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        await warning.scrollIntoViewIfNeeded()
        await page.screenshot({ path: testInfo.outputPath(`deleted-channel-group-${width}.png`), fullPage: true })
        await page.keyboard.press('Escape')
        await expect(drawer).toHaveCount(0)
        await rows[1].getByRole('button', { name: `${name}-1`, exact: true }).click()
        const healthyDrawer = page.getByRole('dialog', { name: `${name}-1`, exact: true })
        await expect(healthyDrawer.getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
        await page.keyboard.press('Escape')
        await expect(healthyDrawer).toHaveCount(0)
      } else {
        const warning = rows[0].getByRole('note', { name: 'Group no longer exists', exact: true })
        await expect(warning.getByText('Group no longer exists', { exact: true })).toBeVisible()
        await expect(warning.getByText(group, { exact: true })).toBeVisible()
        await expect(rows[1].getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        await warning.scrollIntoViewIfNeeded()
        await page.screenshot({ path: testInfo.outputPath(`deleted-channel-group-${width}.png`), fullPage: true })
      }
      const retained = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      expect(retained.data).toEqual(route.data)
      expect((await apiRequest(page, '/api/channel/model_priority/order', { params: { model, group: 'default' } })).data).toEqual(priority.data)
      for (const [index, id] of ids.entries()) {
        expect((await apiRequest(page, `/api/channel/${id}`)).data).toEqual(snapshots[index].data)
      }
      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: JSON.stringify({ ...configured, [group]: 0 }) },
      })
      const recreated = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/group/' && response.request().method() === 'GET')
      await refresh.click()
      expect((await recreated).ok()).toBe(true)
      if (cardMode) {
        await rows[0].getByRole('button', { name: `${name}-0`, exact: true }).click()
        const drawer = page.getByRole('dialog', { name: `${name}-0`, exact: true })
        await expect(drawer.getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
        await page.keyboard.press('Escape')
        await expect(drawer).toHaveCount(0)
      } else {
        await expect(rows[0].getByRole('note', { name: 'Group no longer exists', exact: true })).toHaveCount(0)
      }
      for (const row of rows) await expect(row).toBeVisible()
      expect((await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })).data).toEqual(route.data)
      expect(routeWrites).toBe(0)
    } finally {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: { key: 'GroupRatio', value: originalGroups } })
      for (const id of ids) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })
}

test('channel details share equal group model lists and keep long labels inside narrow drawers', async ({ page }, testInfo) => {
  await loginAsRoot(page)
  const name = `group-models-${randomUUID().slice(0, 8)}`
  const groups = ['default', '分组'.repeat(10), 'g'.repeat(20)]
  // Creation accepts at most255 UTF-8 bytes per model; unit coverage also
  // exercises255 Chinese code points from an existing saved channel snapshot.
  const models = ['m'.repeat(255), '模'.repeat(85)]
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: { mode: 'single', channel: { name, type: 1, key: 'group-models-fixture-key',
      models: models.join(','), group: groups.join(','), status: 1 } },
  })
  const id = created.data?.ids[0]
  expect(id).toBeGreaterThan(0)
  try {
    await page.evaluate(() => {
      localStorage.setItem('channels:view-mode', 'table')
      localStorage.setItem('channel-status-filter', 'all')
    })
    for (const mode of ['same', 'partial', 'different'] as const) {
      const groupModels = {
        [groups[1]]: mode === 'same' ? [models[1], models[0], models[1]] : [models[0]],
        [groups[2]]: mode === 'different' ? ['retired-model'] : models,
      }
      const settings = JSON.stringify({ group_models: groupModels })
      await apiRequest(page, '/api/channel/', { method: 'PUT', data: { id, settings } })
      for (const width of [1280, 320, 375]) {
        await page.setViewportSize({ width, height: 900 })
        await page.goto(`/channels/?filter=${name}`)
        const row = page.locator(`[data-sortable-id="channel:${id}"]`)
        await row.getByRole('button', { name, exact: true }).click()
        const drawer = page.getByRole('dialog', { name, exact: true })
        const section = drawer.getByRole('region', { name: 'Groups', exact: true })
        const labels = section.getByRole('term')
        const definitions = section.getByRole('definition')
        let count = 3
        if (mode === 'same') count = 1
        else if (mode === 'partial') count = 2
        await expect(labels).toHaveCount(count)
        await expect(definitions).toHaveCount(count)
        if (mode === 'same') {
          await expect(labels.first()).toHaveText('All')
        } else {
          await expect(labels.first()).toContainText(groups[0])
          await expect(labels.nth(1)).toHaveText(groups[1])
          await expect(labels.nth(mode === 'partial' ? 0 : 2)).toContainText(groups[2])
        }
        await expect(definitions.first().getByRole('listitem')).toHaveText(models)
        if (mode !== 'same') {
          await expect(definitions.nth(1).getByRole('listitem')).toHaveText([models[0]])
        }
        if (mode === 'different') {
          await expect(definitions.nth(2)).toHaveText('-')
        }
        await section.scrollIntoViewIfNeeded()
        expect(await section.evaluate((element) => {
          const bounds = element.getBoundingClientRect()
          return element.scrollWidth <= element.clientWidth && Array.from(element.querySelectorAll('dt,dd,li')).every((child) => {
            const rect = child.getBoundingClientRect()
            return rect.left >= bounds.left - 1 && rect.right <= bounds.right + 1
          })
        })).toBe(true)
        if (mode === 'partial') {
          await drawer.screenshot({ path: testInfo.outputPath(`group-models-${width}.png`) })
        }
        await page.keyboard.press('Escape')
        await expect(drawer).toHaveCount(0)
      }
      const stored = await apiRequest<{ settings: string; models: string; group: string }>(page, `/api/channel/${id}`)
      expect(JSON.parse(stored.data!.settings).group_models).toEqual(groupModels)
      expect(stored.data!.models).toBe(models.join(','))
      expect(stored.data!.group).toBe(groups.join(','))
    }
  } finally {
    await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
  }
})
