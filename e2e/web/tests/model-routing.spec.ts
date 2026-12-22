/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const width of [1440, 375]) {
  test(`disabled-Key visibility keeps the full saved route when dragging at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(120_000)
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const model = `r49-routing-${randomUUID().slice(0, 8)}`
    const channels: number[] = []
    type RouteOrder = {
      model: string
      group: string
      custom: boolean
      revision: string
      items: Array<{ entry_id: string; key_name: string; key_status: number; channel_status: number; effective_priority: number }>
    }
    try {
      const primary = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'multi_to_single', multi_key_mode: 'random',
          channel: {
            type: 1, name: `${model}-primary`, status: 1, group: 'default', models: model, priority: 100,
            key: 'r49-h0\nr49-a\nr49-h1\nr49-b\nr49-c',
            channel_info: { multi_key_status_list: { '0': 2, '2': 3 } },
          },
        },
      })
      const primaryID = primary.data?.ids[0]
      if (!primaryID) throw new Error('The R49 primary channel was not created')
      channels.push(primaryID)
      const secondary = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: { mode: 'single', channel: {
          type: 1, name: `${model}-disabled`, status: 2, group: 'default', models: model, priority: 10, key: 'r49-h2',
        } },
      })
      const secondaryID = secondary.data?.ids[0]
      if (!secondaryID) throw new Error('The R49 disabled channel was not created')
      channels.push(secondaryID)
      for (const [channelID, names] of [[primaryID, ['H0', 'A', 'H1', 'B', 'C']], [secondaryID, ['H2']]] as const) {
        const keys = await apiRequest<{ keys: Array<{ id: string; rev: number }> }>(page, '/api/channel/multi_key/manage', {
          method: 'POST', data: { channel_id: channelID, action: 'get_key_status', page_size: 100 },
        })
        expect(keys.data?.keys).toHaveLength(names.length)
        if (!keys.data) throw new Error('The R49 stable allocations were not returned')
        for (const [index, key] of keys.data.keys.entries()) {
          await apiRequest(page, '/api/channel/multi_key/manage', {
            method: 'POST', data: { channel_id: channelID, action: 'set_key_name', key_entry_id: key.id, expected_rev: key.rev, name: names[index] },
          })
        }
      }
      const initial = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      if (!initial.data) throw new Error('The R49 route was not returned')
      expect(initial.data.items.map((item) => item.key_name)).toEqual(['H0', 'A', 'H1', 'B', 'C', 'H2'])
      expect(initial.data.items.map((item) => [item.channel_status, item.key_status]))
        .toEqual([[1, 2], [1, 1], [1, 3], [1, 1], [1, 1], [2, 1]])
      const allIDs = initial.data.items.map((item) => item.entry_id)
      const [h0, a, h1, b, c, h2] = allIDs
      const saved = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', {
        method: 'POST', data: { model, group: 'default', revision: initial.data.revision, entry_ids: allIDs },
      })
      if (!saved.data) throw new Error('The R49 custom route was not saved')
      let routeWrites = 0
      page.on('request', (request) => {
        if (new URL(request.url()).pathname === '/api/channel/model_key_route/order' && request.method() === 'POST') routeWrites++
      })
      await page.goto('/models/routing')
      const visibility = page.getByRole('switch', { name: 'Show disabled Keys', exact: true })
      await expect(visibility).not.toBeChecked()
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      const card = page.getByRole('article', { name: model, exact: true })
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      const list = card.getByRole('list', { name: `Keys for ${model}`, exact: true })
      await expect(list.getByRole('listitem')).toHaveCount(3)
      expect(await list.getByRole('listitem').evaluateAll((items) => items.map((item) => item.getAttribute('data-route-entry-id'))))
        .toEqual([a, b, c])
      await visibility.click()
      await expect(list.getByRole('listitem')).toHaveCount(6)
      for (const [id, reason] of [[h0, 'Key disabled (manual)'], [h1, 'Key auto-disabled'], [h2, 'Channel disabled']]) {
        const disabled = list.locator(`[data-route-entry-id="${id}"]`)
        await expect(disabled.getByText(reason, { exact: true })).toBeVisible()
        const enabled = list.locator(`[data-route-entry-id="${a}"]`)
        expect(await disabled.evaluate((element) => getComputedStyle(element).backgroundColor))
          .not.toBe(await enabled.evaluate((element) => getComputedStyle(element).backgroundColor))
      }
      expect(await list.getByRole('listitem').evaluateAll((items) => items.map((item) => item.getAttribute('data-route-entry-id')))).toEqual(allIDs)
      const unchanged = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      expect(unchanged.data).toEqual(saved.data)
      expect(routeWrites).toBe(0)
      await page.reload()
      await expect(visibility).toBeChecked()
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      await expect(list.getByRole('listitem')).toHaveCount(6)
      await visibility.click()
      await expect(list.getByRole('listitem')).toHaveCount(3)
      const source = list.getByRole('button', { name: 'Reorder Key A', exact: true })
      const target = list.locator(`[data-route-entry-id="${c}"]`)
      await source.scrollIntoViewIfNeeded()
      const from = await source.boundingBox()
      if (!from) throw new Error('The R49 drag handle has no geometry')
      const saveResponse = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/channel/model_key_route/order' && response.request().method() === 'POST')
      await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
      await page.mouse.down()
      await target.scrollIntoViewIfNeeded()
      const to = await target.boundingBox()
      if (!to) throw new Error('The R49 drop target has no geometry')
      await page.mouse.move(to.x + to.width * 0.75, to.y + to.height / 2, { steps: 8 })
      await page.mouse.up()
      const response = await saveResponse
      expect(response.ok()).toBe(true)
      // [H0,A,H1,B,C,H2] -> [H0,H1,B,C,A,H2], not visible-slot swapping.
      const expected = [h0, h1, b, c, a, h2]
      // The moving Key stays inside the shared zero tier and lands between two
      // of its members, so the drop splits that tier: the Keys above the slot
      // take p+2, A takes p+1 and the Key below it keeps p.
      expect(response.request().postDataJSON()).toEqual({
        model,
        group: 'default',
        revision: saved.data.revision,
        entry_ids: expected,
        priority_changes: [
          { entry_id: h0, priority: 2 },
          { entry_id: a, priority: 1 },
          { entry_id: h1, priority: 2 },
          { entry_id: b, priority: 2 },
          { entry_id: c, priority: 2 },
        ],
      })
      const result = await response.json() as { success: boolean; data: RouteOrder }
      expect(result.success).toBe(true)
      expect(result.data.items.map((item) => item.entry_id)).toEqual(expected)
      expect(expected.filter((id) => id !== a)).toEqual(allIDs.filter((id) => id !== a))
      await expect(source).toBeEnabled()
      const returnSource = card.getByRole('button', { name: 'Reorder Key B', exact: true })
      const returnTarget = list.locator(`[data-route-entry-id="${a}"]`)
      await returnSource.scrollIntoViewIfNeeded()
      const returnOrigin = await returnSource.boundingBox()
      const returnTargetBounds = await returnTarget.boundingBox()
      if (!returnOrigin || !returnTargetBounds) throw new Error('The R49 return-to-origin drag geometry is unavailable')
      await page.mouse.move(returnOrigin.x + returnOrigin.width / 2, returnOrigin.y + returnOrigin.height / 2)
      await page.mouse.down()
      await page.mouse.move(returnTargetBounds.x + returnTargetBounds.width * 0.75, returnTargetBounds.y + returnTargetBounds.height / 2, { steps: 8 })
      await page.mouse.move(returnOrigin.x + returnOrigin.width / 2, returnOrigin.y + returnOrigin.height / 2, { steps: 8 })
      await page.mouse.up()
      await expect.poll(() => routeWrites).toBe(1)
      const afterReturnToOrigin = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      expect(afterReturnToOrigin.data?.items.map((item) => item.entry_id)).toEqual(expected)
      const headSource = card.getByRole('button', { name: 'Reorder Key C', exact: true })
      const headTarget = list.locator(`[data-route-entry-id="${b}"]`)
      await headSource.scrollIntoViewIfNeeded()
      const headSourceBounds = await headSource.boundingBox()
      const headTargetBounds = await headTarget.boundingBox()
      if (!headSourceBounds || !headTargetBounds) throw new Error('The R49 first-item drag geometry is unavailable')
      const headSaveResponse = page.waitForResponse((candidate) => new URL(candidate.url()).pathname === '/api/channel/model_key_route/order' && candidate.request().method() === 'POST')
      await page.mouse.move(headSourceBounds.x + headSourceBounds.width / 2, headSourceBounds.y + headSourceBounds.height / 2)
      await page.mouse.down()
      await page.mouse.move(headTargetBounds.x + headTargetBounds.width * 0.25, headTargetBounds.y + headTargetBounds.height / 2, { steps: 8 })
      await page.mouse.up()
      const headResponse = await headSaveResponse
      expect(headResponse.ok()).toBe(true)
      const headExpected = [h0, h1, c, b, a, h2]
      // The first drag's save advanced the route revision; the third POST must
      // carry that returned revision, not the pre-UI saved.data.revision.
      // C joins the tier it was dropped into, so that tier splits again.
      expect(headResponse.request().postDataJSON()).toEqual({
        model,
        group: 'default',
        revision: result.data.revision,
        entry_ids: headExpected,
        priority_changes: [
          { entry_id: h0, priority: 4 },
          { entry_id: h1, priority: 4 },
          { entry_id: c, priority: 3 },
        ],
      })
      expect((await headResponse.json() as { data: RouteOrder }).data.items.map((item) => item.entry_id)).toEqual(headExpected)
      expect(headExpected.filter((id) => id !== c)).toEqual(expected.filter((id) => id !== c))
      await expect.poll(() => routeWrites).toBe(2)
      await visibility.click()
      await expect(list.getByRole('listitem')).toHaveCount(6)
      expect(await list.getByRole('listitem').evaluateAll((items) => items.map((item) => item.getAttribute('data-route-entry-id')))).toEqual(headExpected)
      const retained = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      expect(retained.data?.items.map((item) => item.entry_id)).toEqual(headExpected)
      expect(retained.data?.custom).toBe(true)
      await expect(card.getByText('Custom order', { exact: true })).toBeVisible()
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await page.screenshot({ path: testInfo.outputPath(`disabled-keys-route-${width}.png`), fullPage: true })
      expect(routeWrites).toBe(2)
      // The first split left the Keys above A at 2; the second split lifted the
      // head Keys to 4 and put C in its own tier at 3.
      expect(retained.data?.items.map((item) => item.effective_priority)).toEqual([4, 4, 3, 2, 1, 0])
      const promoted = page.waitForResponse((candidate) => new URL(candidate.url()).pathname === '/api/channel/model_key_route/order' && candidate.request().method() === 'POST')
      await card.getByRole('button', { name: 'Reorder Key H1', exact: true }).press('ArrowUp')
      const promotion = await promoted
      // The head tier is 4, so crossing above it steps ten past that value.
      expect(promotion.request().postDataJSON()).toMatchObject({ priority_changes: [{ entry_id: h1, priority: 14 }] })
      const reloaded = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      expect(reloaded.data?.items.map((item) => item.entry_id)).toEqual([h1, h0, c, b, a, h2])
      expect(reloaded.data?.items.map((item) => item.effective_priority)).toEqual([14, 4, 3, 2, 1, 0])
      expect(routeWrites).toBe(3)
      await card.getByRole('button', { name: 'Apply to global', exact: true }).click()
      const dialog = page.getByRole('alertdialog', { name: 'Apply to global?' })
      const applied = page.waitForResponse((candidate) =>
        new URL(candidate.url()).pathname === '/api/channel/model_key_route/apply_global' && candidate.request().method() === 'POST')
      await dialog.getByRole('button', { name: 'Apply to global', exact: true }).click()
      expect(await (await applied).json()).toMatchObject({ success: true, data: { custom_scope: 'all' } })
      await expect(dialog).toBeHidden()
      const shared = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: '' } })
      expect(shared.data?.items.map((item) => item.entry_id)).toEqual([h1, h0, c, b, a, h2])
      expect(shared.data?.items.map((item) => item.effective_priority)).toEqual([14, 4, 3, 2, 1, 0])
      await expect(card.getByText('Custom order', { exact: true })).toBeVisible()
    } finally {
      for (const id of channels) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })
}

for (const width of [1440, 375]) {
  test(`routing removes deleted configured groups from its API and selectors at ${width}px without rewriting saved routes`, async ({ page }, testInfo) => {
    await page.setViewportSize({ width, height: 1000 })
    await loginAsRoot(page)
    const suffix = randomUUID().slice(0, 8)
    const groupName = `r43-${suffix}`
    const modelName = `r43-model-${suffix}`
    const initialOptions = await apiRequest<Array<{ key: string; value: string }>>(page, '/api/option/')
    const originalGroups = initialOptions.data?.find((option) => option.key === 'GroupRatio')?.value
    if (originalGroups === undefined) throw new Error('The configured group list was not returned')
    const configured = JSON.parse(originalGroups) as Record<string, number>
    const ids: number[] = []
    try {
      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: JSON.stringify({ ...configured, [groupName]: 0 }) },
      })
      for (const priority of [100, 10]) {
        const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name: `${modelName}-${priority}`, type: 1, key: `r43-fixture-${priority}`,
              models: modelName, group: `default,${groupName}`, status: 1, priority,
            },
          },
        })
        const id = created.data?.ids[0]
        if (!id) throw new Error('The R43 routing channel was not created')
        ids.push(id)
      }
      const priorityOrder = await apiRequest<{ revision: string }>(page, '/api/channel/model_priority/order', {
        params: { model: modelName, group: groupName },
      })
      await apiRequest(page, '/api/channel/model_priority/reorder', {
        method: 'POST',
        data: {
          model: modelName, group: groupName, revision: priorityOrder.data?.revision,
          id: ids[1], target_id: ids[0], position: 'before',
        },
      })
      const before = await apiRequest<{ revision: string; items: Array<{ entry_id: string }> }>(page, '/api/channel/model_key_route/order', {
        params: { model: modelName, group: groupName },
      })
      if (!before.data) throw new Error('The R43 Key route fixture was not returned')
      const saved = await apiRequest<{
        custom: boolean
        revision: string
        items: Array<{ entry_id: string }>
      }>(page, '/api/channel/model_key_route/order', {
        method: 'POST',
        data: {
          model: modelName, group: groupName, revision: before.data.revision,
          entry_ids: before.data.items.map((item) => item.entry_id).reverse(),
        },
      })
      await page.goto('/models/routing')
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(modelName)
      const group = page.getByRole('combobox', { name: 'Group', exact: true })
      await group.click()
      await page.getByRole('option', { name: groupName, exact: true }).click()
      await expect(group).toHaveText(groupName)

      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: originalGroups },
      })
      // Channels still hold the deleted group. The list is a projection, not a migration.
      for (const id of ids) {
        const channel = await apiRequest<{ group: string }>(page, `/api/channel/${id}`)
        expect(channel.data?.group).toBe(`default,${groupName}`)
      }
      await page.reload()
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(modelName)
      await group.click()
      await expect(page.getByRole('option', { name: groupName, exact: true })).toHaveCount(0)
      await expect(page.getByRole('option', { name: 'default', exact: true })).toBeVisible()
      await page.getByRole('option', { name: 'All Groups', exact: true }).click()
      const card = page.getByRole('article', { name: modelName, exact: true })
      await card.getByRole('button', { name: `Expand Keys for ${modelName}`, exact: true }).click()
      const scope = card.getByRole('combobox', { name: 'Scope', exact: true })
      await scope.click()
      await expect(page.getByRole('option', { name: groupName, exact: true })).toHaveCount(0)
      await page.getByRole('option', { name: 'default', exact: true }).click()
      const catalog = await apiRequest<Array<{ model: string; groups: string[]; override_scopes: string[] }>>(page, '/api/channel/model_priority/models')
      const listed = catalog.data?.find((item) => item.model === modelName)
      expect(listed?.groups).toEqual(['default'])
      expect(listed?.override_scopes).not.toContain(groupName)
      const retained = await apiRequest<{
        custom: boolean
        revision: string
        items: Array<{ entry_id: string }>
      }>(page, '/api/channel/model_key_route/order', {
        params: { model: modelName, group: groupName },
      })
      expect(retained.data?.custom).toBe(true)
      expect(retained.data?.revision).toBe(saved.data?.revision)
      expect(retained.data?.items.map((item) => item.entry_id))
        .toEqual(saved.data?.items.map((item) => item.entry_id))
      expect(retained.data).toEqual(saved.data)
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      await page.screenshot({ path: testInfo.outputPath(`configured-routing-groups-${width}.png`), fullPage: true })
    } finally {
      await apiRequest(page, '/api/option/', {
        method: 'PUT', data: { key: 'GroupRatio', value: originalGroups },
      })
      for (const id of ids) {
        await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      }
    }
  })
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000, touch: false },
  { name: 'mobile', width: 390, height: 844, touch: true },
]) {
  test.describe(viewport.name, () => {
    test.use({
      viewport: { width: viewport.width, height: viewport.height },
      isMobile: viewport.touch,
      hasTouch: viewport.touch,
    })

    test('the Models sidebar link opens Model routing by default', async ({ page }) => {
      await loginAsRoot(page)
      await page.goto('/dashboard/overview')
      if (viewport.touch) {
        await page.getByRole('button', { name: 'Toggle Sidebar', exact: true }).click()
      }
      await page.getByRole('link', { name: 'Models', exact: true }).click()
      await expect(page).toHaveURL(/\/models\/routing(?:[?#]|$)/)
      await expect(page.getByRole('tab', { name: 'Model routing', exact: true }))
        .toHaveAttribute('aria-selected', 'true')
    })

    test('routing supplier options follow the group model list and Other filters unassigned models', async ({ page }) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      const prefix = `r30-${randomUUID()}`
      const primaryGroup = `${prefix}-primary`
      const otherGroup = `${prefix}-other`
      const initialOptions = await apiRequest<Array<{ key: string; value: string }>>(page, '/api/option/')
      const originalGroups = initialOptions.data?.find((option) => option.key === 'GroupRatio')?.value
      if (originalGroups === undefined) throw new Error('The configured group list was not returned')
      const configuredGroups = JSON.parse(originalGroups) as Record<string, number>
      const supplierRoute = '**/api/vendors/**'
      const vendorIds: number[] = []
      const modelIds: number[] = []
      const channelIds: number[] = []
      const modelNames = [
        `${prefix}-assigned-zulu`,
        `${prefix}-assigned-acme`,
        `${prefix}-unassigned`,
        `${prefix}-without-metadata`,
      ]
      try {
        await apiRequest(page, '/api/option/', {
          method: 'PUT',
          data: { key: 'GroupRatio', value: JSON.stringify({ ...configuredGroups, [primaryGroup]: 1, [otherGroup]: 1 }) },
        })
        for (const name of ['Zulu', 'Acme', 'unused']) {
          const created = await apiRequest<{ id: number }>(page, '/api/vendors/', {
            method: 'POST',
            data: { name: `${prefix} ${name}` },
          })
          if (!created.data?.id) throw new Error('Supplier fixture was not created')
          vendorIds.push(created.data.id)
        }
        // Unknown saved vendor IDs are rejected by Model.Insert. The unit
        // regression covers stale catalog IDs; this browser uses valid writes
        // and a genuinely metadata-free model instead of an invalid fixture.
        for (const [index, model] of modelNames.slice(0, 3).entries()) {
          const created = await apiRequest<{ id: number }>(page, '/api/models/', {
            method: 'POST',
            data: {
              model_name: model,
              name_rule: 0,
              vendor_id: index < 2 ? vendorIds[index] : 0,
              status: 1,
              sync_official: 0,
            },
          })
          if (!created.data?.id) throw new Error('Model fixture was not created')
          modelIds.push(created.data.id)
        }
        for (const group of [primaryGroup, otherGroup]) {
          const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
            method: 'POST',
            data: {
              mode: 'single',
              channel: {
                name: `${group} channel`,
                type: 1,
                status: 1,
                key: `${prefix}-key`,
                base_url: 'https://routing-fixture.invalid',
                models: (group === primaryGroup ? modelNames : modelNames.slice(2)).join(','),
                group,
              },
            },
          })
          if (!created.data?.id) throw new Error('Channel fixture was not created')
          channelIds.push(created.data.id)
        }

        await page.goto('/models/routing')
        const group = page.getByRole('combobox', { name: 'Group', exact: true })
        await group.click()
        await page.getByRole('option', { name: primaryGroup, exact: true }).click()
        for (const model of modelNames) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
        }
        const supplier = page.getByRole('combobox', { name: 'Supplier', exact: true })
        await expect(supplier).toBeEnabled()
        await supplier.click()
        await expect(page.getByRole('option')).toHaveText([
          'All',
          `${prefix} Acme`,
          `${prefix} Zulu`,
          'Other',
        ])
        await expect(page.getByRole('option', { name: `${prefix} unused`, exact: true })).toHaveCount(0)
        await page.getByRole('option', { name: 'Other', exact: true }).click()
        for (const model of modelNames.slice(2)) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
        }
        for (const model of modelNames.slice(0, 2)) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toHaveCount(0)
        }

        await supplier.click()
        await page.getByRole('option', { name: `${prefix} Acme`, exact: true }).click()
        await expect(page.getByRole('heading', { name: modelNames[1], exact: true })).toBeVisible()
        await group.click()
        await page.getByRole('option', { name: otherGroup, exact: true }).click()
        await expect(supplier).toHaveText('All')
        for (const model of modelNames.slice(2)) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
        }
        await supplier.click()
        await expect(page.getByRole('option')).toHaveText(['All', 'Other'])
        await page.getByRole('option', { name: 'Other', exact: true }).click()
        await group.click()
        await page.getByRole('option', { name: primaryGroup, exact: true }).click()
        await expect(supplier).toHaveText('Other')
        for (const model of modelNames.slice(2)) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
        }
        for (const model of modelNames.slice(0, 2)) {
          await expect(page.getByRole('heading', { name: model, exact: true })).toHaveCount(0)
        }

        await test.step('a supplier invalidated during a cached refresh failure stays All after returning to its group', async () => {
          await supplier.click()
          await page.getByRole('option', { name: `${prefix} Acme`, exact: true }).click()
          await expect(page.getByRole('heading', { name: modelNames[1], exact: true })).toBeVisible()
          await expect(page.getByRole('heading', { name: modelNames[0], exact: true })).toHaveCount(0)
          // Keep real setup, pagination and model reads. Only the later supplier
          // refresh fails; the initial complete catalog is already cached.
          await page.route(supplierRoute, async (route) => {
            if (route.request().method() !== 'GET' ||
              new URL(route.request().url()).pathname !== '/api/vendors/') {
              await route.continue()
              return
            }
            await route.fulfill({
              status: 503,
              contentType: 'application/json',
              body: JSON.stringify({ success: false, message: 'Supplier refresh failed' }),
            })
          })
          await page.clock.install()
          await page.clock.fastForward(5 * 60 * 1000 + 1)
          const failedRefresh = page.waitForResponse((response) =>
            new URL(response.url()).pathname === '/api/vendors/' &&
            response.request().method() === 'GET' && response.status() === 503
          )
          await page.context().setOffline(true)
          await expect.poll(() => page.evaluate(() => navigator.onLine)).toBe(false)
          await page.context().setOffline(false)
          await expect.poll(() => page.evaluate(() => navigator.onLine)).toBe(true)
          await failedRefresh
          await expect(page.getByText('Supplier refresh failed', { exact: true })).toBeVisible({ timeout: 30_000 })
          await expect(supplier).toBeDisabled()
          await expect(supplier).toHaveText(`${prefix} Acme`)
          await expect(group).toHaveText(primaryGroup)
          await group.click()
          await page.getByRole('option', { name: otherGroup, exact: true }).click()
          await expect(supplier).toHaveText('All')
          for (const model of modelNames.slice(2)) {
            await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
          }
          await group.click()
          await page.getByRole('option', { name: primaryGroup, exact: true }).click()
          await expect(supplier).toHaveText('All')
          await expect(supplier).toBeDisabled()
          for (const model of modelNames) {
            await expect(page.getByRole('heading', { name: model, exact: true })).toBeVisible()
          }
          await page.unroute(supplierRoute)
          await page.getByRole('button', { name: 'Retry', exact: true }).click()
          await expect(supplier).toBeEnabled()
          await expect(supplier).toHaveText('All')
          await expect(page.getByText('Supplier refresh failed', { exact: true })).toHaveCount(0)
          await supplier.click()
          await expect(page.getByRole('option')).toHaveText([
            'All', `${prefix} Acme`, `${prefix} Zulu`, 'Other',
          ])
          await page.getByRole('option', { name: `${prefix} Acme`, exact: true }).click()
          await expect(page.getByRole('heading', { name: modelNames[1], exact: true })).toBeVisible()
          for (const model of [modelNames[0], ...modelNames.slice(2)]) {
            await expect(page.getByRole('heading', { name: model, exact: true })).toHaveCount(0)
          }
        })
      } finally {
        await page.unroute(supplierRoute)
        await apiRequest(page, '/api/option/', {
          method: 'PUT', data: { key: 'GroupRatio', value: originalGroups },
        })
        for (const id of channelIds) {
          await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
        }
        for (const id of modelIds) {
          await apiRequest(page, `/api/models/${id}`, { method: 'DELETE' })
        }
        for (const id of vendorIds) {
          await apiRequest(page, `/api/vendors/${id}`, { method: 'DELETE' })
        }
      }
    })

    test('routing includes a supplier from page two and its prefix models, while retaining exact overrides', async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      const prefix = `pr53-supplier-${viewport.name}-${testInfo.retry}`
      const assigned = await apiRequest<{ id: number }>(page, '/api/vendors/', {
        method: 'POST',
        data: { name: `${prefix} assigned` },
      })
      const vendorId = assigned.data?.id
      expect(vendorId).toBeGreaterThan(0)
      if (vendorId === undefined) throw new Error('Supplier fixture was not created')
      // One hundred newer records put this supplier beyond the real endpoint cap.
      for (let index = 0; index < 100; index += 1) {
        await apiRequest(page, '/api/vendors/', {
          method: 'POST',
          data: { name: `${prefix} newer ${index + 1}` },
        })
      }
      const matchedModel = `${prefix}-matched`
      const exactModel = `${prefix}-exact`
      await apiRequest(page, '/api/models/', {
        method: 'POST',
        data: {
          model_name: `${prefix}-`,
          name_rule: 1,
          vendor_id: vendorId,
          status: 1,
          sync_official: 0,
        },
      })
      await apiRequest(page, '/api/models/', {
        method: 'POST',
        data: {
          model_name: exactModel,
          name_rule: 0,
          vendor_id: 0,
          status: 1,
          sync_official: 0,
        },
      })
      await apiRequest(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'multi_to_single',
          multi_key_mode: 'random',
          channel: {
            name: `${prefix} channel`,
            type: 1,
            status: 1,
            key: 'pr53-fixture-one\npr53-fixture-two',
            models: `${matchedModel},${exactModel}`,
            group: 'default',
          },
        },
      })
      const before = await apiRequest<{
        revision: string
        items: Array<{ entry_id: string }>
      }>(page, '/api/channel/model_key_route/order', {
        params: { model: matchedModel, group: 'default' },
      })
      expect(before.data?.items).toHaveLength(2)
      if (!before.data) throw new Error('Key order fixture was not returned')
      const expectedIds = before.data.items.map((item) => item.entry_id).reverse()

      await page.goto('/models/routing')
      const supplier = page.getByRole('combobox', { name: 'Supplier', exact: true })
      await expect(supplier).toBeEnabled()
      if (viewport.touch) await supplier.tap()
      else await supplier.click()
      await page.getByRole('option', { name: `${prefix} assigned`, exact: true }).click()
      const article = page.getByRole('article', { name: matchedModel, exact: true })
      await expect(article).toBeVisible()
      await expect(page.getByRole('heading', { name: exactModel, exact: true })).toHaveCount(0)
      const expand = article.getByRole('button', {
        name: `Expand Keys for ${matchedModel}`,
        exact: true,
      })
      if (viewport.touch) await expand.tap()
      else await expand.click()
      const reorder = article.getByRole('button', { name: 'Reorder Key Key #2', exact: true })
      if (viewport.touch) await reorder.tap()
      else await reorder.click()
      await expect(page.getByRole('dialog', { name: 'Edit Channel', exact: true })).toHaveCount(0)
      const saved = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.pathname === '/api/channel/model_key_route/order' &&
          response.request().method() === 'POST'
      })
      await reorder.press('ArrowLeft')
      const savedResponse = await saved
      expect(savedResponse.ok()).toBe(true)
      expect((await savedResponse.json()).success).toBe(true)
      await expect(article.getByText('Custom order', { exact: true })).toBeVisible()
      await page.reload()
      await page.getByRole('article', { name: matchedModel, exact: true })
        .getByRole('button', { name: `Expand Keys for ${matchedModel}`, exact: true }).click()
      const reloaded = page.getByRole('list', { name: `Keys for ${matchedModel}`, exact: true })
      await expect(reloaded.getByRole('listitem')).toHaveCount(2)
      expect(await reloaded.getByRole('listitem').evaluateAll((items) =>
        items.map((item) => item.getAttribute('data-route-entry-id'))
      )).toEqual(expectedIds)
    })

    test('routing opens the existing multi-account plugin editor and account manager without crashing', async ({ page }, testInfo) => {
      await loginAsRoot(page)
      const model = `pr53-plugin-editor-${viewport.name}-${testInfo.retry}`
      const pluginKey = `pr53-login-${viewport.name}-${testInfo.retry}`
      const channelName = `PR53 account channel ${viewport.name} ${testInfo.retry}`
      const accountNames = [`${pluginKey} account one`, `${pluginKey} account two`]
      const pageErrors: string[] = []
      page.on('pageerror', (error) => pageErrors.push(error.message))
      // Only the external provider is a fixture. Install it through the real
      // admin API, then let the host create both fictional account credentials.
      // No application detail, options, routing or credential API is intercepted.
      await apiRequest(page, '/api/plugin/task', {
        method: 'POST',
        data: {
          source: `
export const meta = {
  apiVersion: 1,
  key: ${JSON.stringify(pluginKey)},
  name: "PR53 Login",
  version: "1.0.0",
  author: {name: "E2E"},
  models: [${JSON.stringify(model)}],
  relay: [{incoming_path: "/v1/chat/completions", upstream_path: "/chat"}],
};
export function login(ctx, input) {
  if (input === null) {
    return {type: "fields", fields: [{name: "account", label: {en: "Fixture account"}, required: true}]};
  }
  return {type: "done", credential: {fixture: true}, accountId: input.fields.account, label: input.fields.account};
}
`,
        },
      })
      const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'multi_to_single',
          multi_key_mode: 'random',
          channel: {
            name: channelName,
            type: 61,
            status: 1,
            key: 'pr53-account-fixture-one\npr53-account-fixture-two',
            models: model,
            group: 'default',
            base_url: 'https://pr53-provider.example.test',
            setting: JSON.stringify({ task_plugin_key: pluginKey }),
          },
        },
      })
      const id = created.data?.id
      expect(id).toBeGreaterThan(0)
      if (id === undefined) throw new Error('Channel fixture was not created')
      for (const [index, account] of accountNames.entries()) {
        const started = await apiRequest<{ flow: string; step: { type: string } }>(
          page, `/api/channel/${id}/plugin_login`, {
            method: 'POST',
            data: { key_index: index },
          }
        )
        expect(started.data?.step.type).toBe('fields')
        if (!started.data?.flow) throw new Error('Fixture login flow was not created')
        const completed = await apiRequest<{
          step: { type: string; credential: { index: number; label: string } }
        }>(page, `/api/channel/${id}/plugin_login/continue`, {
          method: 'POST',
          data: { flow: started.data.flow, input: { fields: { account } } },
        })
        expect(completed.data?.step.type).toBe('done')
        expect(completed.data?.step.credential).toMatchObject({ index, label: account })
      }

      await page.goto('/models/routing')
      const expand = page.getByRole('button', { name: `Expand Keys for ${model}`, exact: true })
      if (viewport.touch) await expand.tap()
      else await expand.click()
      const openEditor = page.getByRole('button', {
        name: `Edit Channel: ${channelName} · Key #1`,
        exact: true,
      })
      if (viewport.touch) await openEditor.tap()
      else await openEditor.click()
      const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
      // The shared required FormLabel includes its visible asterisk in the name.
      await expect(editor.getByRole('textbox', { name: 'Name *', exact: true })).toHaveValue(channelName)
      await expect(editor.getByText(accountNames[0], { exact: true })).toBeVisible()
      await expect(editor.getByText(accountNames[1], { exact: true })).toBeVisible()
      const statusRead = page.waitForResponse((response) => {
        if (new URL(response.url()).pathname !== '/api/channel/multi_key/manage' ||
          response.request().method() !== 'POST') return false
        const data = response.request().postDataJSON()
        return data.channel_id === id && data.action === 'get_key_status'
      })
      await editor.getByRole('button', { name: 'Manage Keys', exact: true }).click()
      const statusResponse = await statusRead
      expect(statusResponse.ok()).toBe(true)
      expect((await statusResponse.json()).success).toBe(true)
      const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
      const table = manager.getByRole('region', { name: 'API Keys', exact: true }).getByRole('table')
      await expect(table).toBeVisible()
      await expect(table.getByRole('row')).toHaveCount(3)
      await page.keyboard.press('Escape')
      await expect(manager).toHaveCount(0)
      await expect(editor).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(editor).toHaveCount(0)
      await expect(page.getByRole('list', { name: `Keys for ${model}`, exact: true })).toBeVisible()
      expect(pageErrors).toEqual([])
    })

    test('61 expanded routing cards keep offscreen reads paused and save after three minutes', async ({ page }, testInfo) => {
      test.setTimeout(120_000)
      await loginAsRoot(page)
      const prefix = `pr53-budget-${viewport.name}-${testInfo.retry}`
      const models = Array.from({ length: 61 }, (_, index) =>
        `${prefix}-${String(index + 1).padStart(2, '0')}`
      )
      // Three disjoint channel sets keep offscreen observers from sharing the
      // visible card's concurrency query and hiding continued background reads.
      const channelIds: number[] = []
      for (let set = 0; set < 3; set += 1) {
        const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: 'multi_to_single',
            multi_key_mode: 'random',
            channel: {
              name: `PR53 budget channel ${viewport.name} ${testInfo.retry} set ${set + 1}`,
              type: 1,
              status: 1,
              key: 'pr53-budget-fixture-one\npr53-budget-fixture-two',
              models: models
                .filter((_, index) => Math.min(2, Math.floor(index / 20)) === set)
                .join(','),
              group: 'default',
            },
          },
        })
        expect(created.data?.id).toBeGreaterThan(0)
        if (created.data === undefined) {
          throw new Error('Budget channel fixture was not created')
        }
        channelIds.push(created.data.id)
      }
      expect(new Set(channelIds).size).toBe(3)
      await page.clock.install()
      let apiReads = 0
      let firstModelReads = 0
      const concurrencyReads = new Map<string, number>()
      page.on('request', (request) => {
        const url = new URL(request.url())
        if (url.pathname.startsWith('/api/') && request.method() === 'GET') apiReads += 1
        if (url.pathname === '/api/channel/model_key_route/order' &&
          request.method() === 'GET' && url.searchParams.get('model') === models[0]) {
          firstModelReads += 1
        }
        if (url.pathname === '/api/channel/concurrency' && request.method() === 'GET') {
          const ids = url.searchParams.get('ids') ?? ''
          concurrencyReads.set(ids, (concurrencyReads.get(ids) ?? 0) + 1)
        }
      })
      const catalogRead = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/channel/model_priority/models' &&
        response.request().method() === 'GET'
      )
      await page.goto('/models/routing')
      const catalogResponse = await catalogRead
      expect(catalogResponse.ok()).toBe(true)
      expect((await catalogResponse.json()).success).toBe(true)
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(prefix)
      for (const model of models) {
        const expand = page.getByRole('button', { name: `Expand Keys for ${model}`, exact: true })
        if (viewport.touch) await expand.tap()
        else await expand.click()
        await expect(page.getByRole('list', { name: `Keys for ${model}`, exact: true })).toBeVisible()
        await expect(page.getByRole('article', { name: model, exact: true })
          .getByRole('region', { name: 'Model priority', exact: true })).toBeVisible()
      }
      await expect.poll(() => channelIds.every((id) => concurrencyReads.has(String(id)))).toBe(true)
      const firstArticle = page.getByRole('article', { name: models[0], exact: true })
      const lastArticle = page.getByRole('article', { name: models[60], exact: true })
      await expect(firstArticle).not.toBeInViewport()
      await expect(lastArticle).toBeInViewport()
      const list = lastArticle.getByRole('list', { name: `Keys for ${models[60]}`, exact: true })
      await expect(list.getByRole('listitem')).toHaveCount(2)
      const expectedIds = (await list.getByRole('listitem').evaluateAll((items) =>
        items.map((item) => item.getAttribute('data-route-entry-id'))
      )).reverse()
      await page.clock.pauseAt(new Date(Date.now() + 1000))
      const before = firstModelReads
      const beforeConcurrency = channelIds.map((id) => concurrencyReads.get(String(id)) ?? 0)
      // Advance actual browser timers, not wall-clock sleeps or a mocked query hook.
      for (let round = 0; round < 6; round += 1) {
        const sampled = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/api/channel/model_key_route/order' &&
            response.request().method() === 'GET' &&
            url.searchParams.get('model') === models[60]
        })
        const concurrencySampled = page.waitForResponse((response) => {
          const url = new URL(response.url())
          return url.pathname === '/api/channel/concurrency' &&
            response.request().method() === 'GET' &&
            url.searchParams.get('ids') === String(channelIds[2])
        })
        await page.clock.runFor(30_000)
        expect((await sampled).ok()).toBe(true)
        expect((await concurrencySampled).ok()).toBe(true)
      }
      expect(firstModelReads).toBe(before)
      for (const index of [0, 1]) {
        expect(concurrencyReads.get(String(channelIds[index])) ?? 0).toBe(beforeConcurrency[index])
      }
      expect(concurrencyReads.get(String(channelIds[2])) ?? 0).toBeGreaterThan(beforeConcurrency[2])
      // The shared suite's server budget is separate from this page contract.
      expect(apiReads).toBeLessThan(360)
      const saved = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/channel/model_key_route/order' &&
        response.request().method() === 'POST'
      )
      await page.clock.resume()
      await lastArticle.getByRole('button', { name: 'Reorder Key Key #2', exact: true }).press('ArrowLeft')
      const savedResponse = await saved
      expect(savedResponse.ok()).toBe(true)
      const savedOrder = await savedResponse.json()
      expect(savedOrder.success).toBe(true)
      expect(savedOrder.data.items.map((item: { entry_id: string }) => item.entry_id)).toEqual(expectedIds)
      await expect(lastArticle.getByText('Custom order', { exact: true })).toBeVisible()
      const resumedSample = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.pathname === '/api/channel/concurrency' &&
          response.request().method() === 'GET' &&
          url.searchParams.get('ids') === String(channelIds[0])
      })
      const firstHeader = firstArticle.getByRole('button', {
        name: `Collapse Keys for ${models[0]}`,
        exact: true,
      })
      await firstHeader.scrollIntoViewIfNeeded()
      expect((await resumedSample).ok()).toBe(true)
      await expect(firstHeader).toHaveAttribute('aria-expanded', 'true')
      await expect(firstArticle.getByRole('list', { name: `Keys for ${models[0]}`, exact: true })).toBeVisible()
    })
  })
}

for (const width of [1440, 390]) {
  test(`zero-priority routing changes real numbers when a Key drops inside its tier and renumbers on demand at ${width}px`, async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    await page.setViewportSize({ width, height: 1000 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await loginAsRoot(page)
    const model = `r98-zero-${randomUUID().slice(0, 8)}`
    const channels: number[] = []
    type RouteOrder = {
      model: string
      group: string
      custom: boolean
      revision: string
      items: Array<{ entry_id: string; key_name: string; effective_priority: number }>
    }
    try {
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'multi_to_single', multi_key_mode: 'random',
          channel: {
            type: 1, name: `${model}-primary`, status: 1, group: 'default', models: model, priority: 0,
            key: 'zero-a\nzero-b\nzero-c',
          },
        },
      })
      const channelID = created.data?.ids[0]
      if (!channelID) throw new Error('The R98 zero-priority channel was not created')
      channels.push(channelID)
      const keys = await apiRequest<{ keys: Array<{ id: string; rev: number }> }>(page, '/api/channel/multi_key/manage', {
        method: 'POST', data: { channel_id: channelID, action: 'get_key_status', page_size: 100 },
      })
      if (!keys.data) throw new Error('The R98 stable allocations were not returned')
      for (const [index, key] of keys.data.keys.entries()) {
        await apiRequest(page, '/api/channel/multi_key/manage', {
          method: 'POST',
          data: {
            channel_id: channelID, action: 'set_key_name', key_entry_id: key.id, expected_rev: key.rev,
            name: ['A', 'B', 'C'][index],
          },
        })
      }
      const initial = await apiRequest<RouteOrder>(page, '/api/channel/model_key_route/order', { params: { model, group: 'default' } })
      if (!initial.data) throw new Error('The R98 route was not returned')
      expect(initial.data.items.map((item) => item.effective_priority)).toEqual([0, 0, 0])
      const [first, second, third] = initial.data.items.map((item) => item.entry_id)
      await page.goto('/models/routing')
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      const card = page.getByRole('article', { name: model, exact: true })
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      const list = card.getByRole('list', { name: `Keys for ${model}`, exact: true })
      const priorityOf = async () =>
        await card.locator('[data-key-route-tier]').evaluateAll((nodes) =>
          nodes.map((node) => node.textContent?.trim() ?? '')
        )

      const saveResponse = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/channel/model_key_route/order' &&
        response.request().method() === 'POST'
      )
      const source = card.getByRole('button', { name: 'Reorder Key C', exact: true })
      const target = list.locator(`[data-route-entry-id="${first}"]`)
      await source.scrollIntoViewIfNeeded()
      const from = await source.boundingBox()
      if (!from) throw new Error('The R98 drag handle has no geometry')
      await page.mouse.move(from.x + from.width / 2, from.y + from.height / 2)
      await page.mouse.down()
      await target.scrollIntoViewIfNeeded()
      const to = await target.boundingBox()
      if (!to) throw new Error('The R98 drop target has no geometry')
      // Dropping after A puts C between two members of the zero tier, which is
      // the only interior slot where the tier has to be split.
      await page.mouse.move(to.x + to.width * 0.75, to.y + to.height / 2, { steps: 8 })
      await page.mouse.up()
      const response = await saveResponse
      expect(response.ok()).toBe(true)
      // A stays above, C takes the middle tier and B keeps zero: A = p+2,
      // C = p+1, B = p for the shared zero tier.
      expect(response.request().postDataJSON()).toMatchObject({
        model, group: 'default',
        priority_changes: [
          { entry_id: first, priority: 2 },
          { entry_id: third, priority: 1 },
        ],
      })
      await expect.poll(priorityOf).toEqual(['2', '1', '0'])
      expect(await list.getByRole('listitem').evaluateAll((items) => items.map((item) => item.getAttribute('data-route-entry-id'))))
        .toEqual([first, third, second])

      const renumbered = page.waitForResponse((candidate) =>
        new URL(candidate.url()).pathname === '/api/channel/model_key_route/order' &&
        candidate.request().method() === 'POST'
      )
      await card.getByRole('button', { name: 'Renumber Key priorities', exact: true }).click()
      const renumberResponse = await renumbered
      expect(renumberResponse.request().postDataJSON()).toMatchObject({
        model, group: 'default',
        entry_ids: [first, third, second],
        priority_changes: [
          { entry_id: first, priority: 3 },
          { entry_id: third, priority: 2 },
          { entry_id: second, priority: 1 },
        ],
      })
      await expect.poll(priorityOf).toEqual(['3', '2', '1'])
      await expect(page.getByText('Key priorities renumbered', { exact: true })).toBeVisible()

      const undone = page.waitForResponse((candidate) =>
        new URL(candidate.url()).pathname === '/api/channel/model_key_route/order' &&
        candidate.request().method() === 'POST'
      )
      await page.getByRole('button', { name: 'Undo', exact: true }).click()
      expect((await undone).request().postDataJSON()).toMatchObject({
        model, group: 'default',
        entry_ids: [first, third, second],
        priority_changes: [
          { entry_id: first, priority: 2 },
          { entry_id: third, priority: 1 },
          { entry_id: second, priority: null },
        ],
      })
      // B had no override before the split, so undo deletes that override
      // instead of freezing its inherited value as an explicit 0.
      await expect.poll(priorityOf).toEqual(['2', '1', '0'])

      const renumberedAgain = page.waitForResponse((candidate) =>
        new URL(candidate.url()).pathname === '/api/channel/model_key_route/order' &&
        candidate.request().method() === 'POST'
      )
      await card.getByRole('button', { name: 'Renumber Key priorities', exact: true }).click()
      await renumberedAgain
      await expect.poll(priorityOf).toEqual(['3', '2', '1'])

      await page.reload()
      await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
      await card.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
      await expect.poll(priorityOf).toEqual(['3', '2', '1'])
      expect(await list.getByRole('listitem').evaluateAll((items) => items.map((item) => item.getAttribute('data-route-entry-id'))))
        .toEqual([first, third, second])
      await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      // The card, the Key list, the channel priority panel and both toolbar
      // rows must stay inside the viewport at narrow widths, including the
      // Renumber priorities buttons.
      const priorityPanel = card.getByRole('region', { name: 'Channel priority', exact: true })
      for (const panel of [card, list, priorityPanel]) {
        await expect.poll(() => panel.evaluate((element) => {
          const bounds = element.getBoundingClientRect()
          return element.scrollWidth <= element.clientWidth + 1 && bounds.left >= -1 && bounds.right <= window.innerWidth + 1
        })).toBe(true)
      }
      for (const button of [
        card.getByRole('button', { name: 'Renumber Key priorities', exact: true }),
        card.getByRole('button', { name: 'Apply to global', exact: true }),
        priorityPanel.getByRole('button', { name: 'Renumber channel priorities', exact: true }),
      ]) {
        const bounds = await button.boundingBox()
        if (!bounds) throw new Error('The R98 toolbar button has no geometry')
        expect(bounds.x).toBeGreaterThanOrEqual(-1)
        expect(bounds.x + bounds.width).toBeLessThanOrEqual(width + 1)
      }
      await page.screenshot({ path: testInfo.outputPath(`zero-priority-renumber-${width}.png`), fullPage: true })
    } finally {
      for (const id of channels) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    }
  })
}

for (const mobile of [false, true]) {
  test(`Model routing ${mobile ? 'mobile' : 'desktop'} saves weighted peers in All Groups and redirects priority links`, async ({ page }, testInfo) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await page.emulateMedia({ reducedMotion: 'reduce' })
    await loginAsRoot(page)
    const modelPrefix = `e2e-routing-${randomUUID()}`
    const model = modelPrefix.padEnd(255, 'm')
    const channelNames = [`${modelPrefix}-Primary`.padEnd(255, 'C'), `${modelPrefix}-Backup`.padEnd(255, '渠')]
    const keyNames = ['K'.repeat(255), '键'.repeat(255)]
    const ids: number[] = []
    const settingsPath = '**/api/channel/model_key_route/settings'
    try {
      for (const [index, channel] of [
        { name: 'Primary', priority: 30, weight: 1 },
        { name: 'Backup', priority: 10, weight: 3 },
      ].entries()) {
        const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
          method: 'POST',
          data: {
            mode: index === 0 ? 'multi_to_single' : 'single',
            multi_key_mode: index === 0 ? 'random' : undefined,
            channel: {
              type: 1,
              name: channelNames[index],
              key:
                index === 0
                  ? `sk-e2e-routing-${channel.name}-one\nsk-e2e-routing-${channel.name}-two`
                  : `sk-e2e-routing-${channel.name}`,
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
        if (!created.data) throw new Error('Routing channel fixture was not created')
        const channelId = created.data.id
        ids.push(channelId)
        const status = await apiRequest<{ keys: Array<{ id: string; rev: number }> }>(page, '/api/channel/multi_key/manage', {
          method: 'POST',
          data: { channel_id: channelId, action: 'get_key_status' },
        })
        const key = status.data?.keys[0]
        if (!key) throw new Error('Routing channel fixture has no stable Key')
        await apiRequest(page, '/api/channel/multi_key/manage', {
          method: 'POST',
          data: { channel_id: channelId, action: 'set_key_name', key_entry_id: key.id, expected_rev: key.rev, name: keyNames[index] },
        })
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

      // Exercise real persisted maximum-length labels in the existing scenario.
      // Screenshots and geometry assertions cover the page and both editor panels.
      const keys = card.getByRole('list', { name: `Keys for ${model}`, exact: true })
      const priorityPanel = card.getByRole('region', { name: 'Channel priority', exact: true })
      for (const width of mobile ? [390, 375, 320] : [1440]) {
        await page.setViewportSize({ width, height: mobile ? 844 : 1000 })
        // The first channel has two upstream Keys, so its channel name repeats
        // once per Key row; requiring at least one visible match keeps the
        // maximum-length label check while the second Key shares the name.
        for (const label of [...channelNames, ...keyNames]) {
          await expect(keys.getByText(label, { exact: true }).first()).toBeVisible()
        }
        for (const label of channelNames) {
          await expect(
            priorities.getByText(label, { exact: true }).first()
          ).toBeVisible()
        }
        await expect(card.getByRole('heading', { name: model, exact: true })).toBeVisible()
        await expect(priorityPanel.getByRole('button', { name: 'Refresh', exact: true })).toBeEnabled()
        await expect(priorityPanel.getByRole('button', { name: 'Reset this scope', exact: true })).toBeEnabled()
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
        for (const panel of [card, keys, priorityPanel, priorities]) {
          await expect.poll(() => panel.evaluate((element) => {
            const bounds = element.getBoundingClientRect()
            return element.scrollWidth <= element.clientWidth + 1 && bounds.left >= -1 && bounds.right <= window.innerWidth + 1
          })).toBe(true)
        }
        await card.getByRole('button', { name: `Collapse Keys for ${model}`, exact: true }).scrollIntoViewIfNeeded()
        await page.screenshot({ path: testInfo.outputPath(`routing-long-labels-${width}.png`), fullPage: true })
        await priorityPanel.screenshot({ path: testInfo.outputPath(`routing-priority-long-labels-${width}.png`) })
        for (const [index, name] of keyNames.entries()) {
          const label = keys.getByText(name, { exact: true })
          await label.scrollIntoViewIfNeeded()
          await expect(label).toBeInViewport({ ratio: 1 })
          await page.screenshot({ path: testInfo.outputPath(`routing-key-name-${index === 0 ? 'latin' : 'chinese'}-${width}.png`) })
        }
        const resetPriority = priorityPanel.getByRole('button', { name: 'Reset this scope', exact: true })
        await resetPriority.scrollIntoViewIfNeeded()
        await expect(resetPriority).toBeInViewport({ ratio: 1 })
        await expect(priorityPanel.getByRole('button', { name: 'Refresh', exact: true })).toBeInViewport({ ratio: 1 })
        await page.screenshot({ path: testInfo.outputPath(`routing-priority-controls-${width}.png`) })
      }
      if (mobile) await page.setViewportSize({ width: 390, height: 844 })

      // Verify both edit scopes in a concrete group at desktop and 375px.
      await group.click()
      await page.getByRole('option', { name: 'default', exact: true }).click()
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: mobile ? 844 : 1000 })
        // Each width writes a distinct value so the second pass is a real edit,
        // not an unchanged form whose Save button stays disabled.
        const keyPriority = width === 1440 ? '-5' : '-6'
        const firstRouteID = (await apiRequest<{
          items: Array<{ entry_id: string; channel_id: number }>
        }>(page, '/api/channel/model_key_route/order', {
          params: { model, group: 'default' },
        })).data?.items.find((entry) => entry.channel_id === ids[0])?.entry_id
        if (!firstRouteID) throw new Error('The first Key route identity was not returned')
        const routeCard = page.getByRole('article', { name: model, exact: true })
        const routeHeader = routeCard.getByRole('button', {
          name: /^(Expand|Collapse) Keys for /,
        })
        if ((await routeHeader.getAttribute('aria-expanded')) !== 'true') {
          await routeHeader.click()
        }
        const routeRows = routeCard.getByRole('list', { name: `Keys for ${model}`, exact: true })
        const firstRoute = routeRows.locator(`[data-route-entry-id="${firstRouteID}"]`)
        await expect(firstRoute).toBeVisible()
        // The per-Key routing editor opens from the channels page key manager;
        // the channel drawer exposes Manage Keys only for plugin credentials.
        await page.evaluate(() => localStorage.setItem('channels:view-mode', 'table'))
        await page.setViewportSize({ width: 1440, height: 1000 })
        await page.goto('/channels')
        await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelNames[0])
        const channelRow = page.getByRole('row').filter({ hasText: channelNames[0] })
        await expect(channelRow).toHaveCount(1)
        await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
        const keyManager = page.getByRole('dialog', { name: /Multi-Key Management/ })
        const firstKeyRow = keyManager.getByRole('row').filter({ hasText: firstRouteID })
        await firstKeyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Edit Key routing', exact: true }).click()
        let defaultEditor = page.getByRole('dialog', { name: 'Edit Key routing', exact: true })
        await defaultEditor.getByRole('textbox', { name: 'Priority', exact: true }).fill(keyPriority)
        await defaultEditor.getByRole('textbox', { name: 'Weight', exact: true }).fill('0')
        const defaultSaved = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
          response.request().method() === 'POST' &&
          response.request().postDataJSON().action === 'set_key_routing'
        )
        await defaultEditor.getByRole('button', { name: 'Save', exact: true }).click()
        const defaultResponse = await defaultSaved
        expect(defaultResponse.request().postDataJSON()).toMatchObject({
          channel_id: ids[0],
          action: 'set_key_routing',
          key_entry_id: firstRouteID,
          priority: Number(keyPriority),
          weight: 0,
        })
        await expect(defaultEditor).toHaveCount(0)
        await page.keyboard.press('Escape')
        await expect(keyManager).toHaveCount(0)
        const defaultStatus = await apiRequest<{
          keys: Array<{ id: string; priority: number | null; weight: number | null }>
        }>(page, '/api/channel/multi_key/manage', {
          method: 'POST',
          data: { channel_id: ids[0], action: 'get_key_status' },
        })
        expect(defaultStatus.data?.keys.find((entry) => entry.id === firstRouteID)).toMatchObject({
          priority: Number(keyPriority),
          weight: 0,
        })
        await page.goto('/models')
        await page.setViewportSize({ width, height: mobile ? 844 : 1000 })
        await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
        await group.click()
        await page.getByRole('option', { name: 'default', exact: true }).click()
        const defaultReloadCard = page.getByRole('article', { name: model, exact: true })
        await defaultReloadCard.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
        const defaultReloadRow = defaultReloadCard.getByRole('list', { name: `Keys for ${model}`, exact: true })
          .locator(`[data-route-entry-id="${firstRouteID}"]`)
        await expect(defaultReloadRow.getByText(`Key priority: ${keyPriority}`, { exact: true })).toBeVisible()
        await expect(defaultReloadRow.getByText('Key weight: 0', { exact: true })).toBeVisible()
        await defaultReloadRow.getByRole('button', { name: 'Edit routing for Key', exact: false }).click()
        let modelEditor = page.getByRole('dialog', { name: 'Edit Model Key routing', exact: true })
        const modelPriority = modelEditor.getByRole('textbox', { name: 'Key priority', exact: true })
        const modelWeight = modelEditor.getByRole('textbox', { name: 'Key weight', exact: true })
        await expect(modelPriority).toHaveValue('')
        await expect(modelWeight).toHaveValue('')
        await page.route(settingsPath, async (route) => {
          await route.fulfill({
            status: 200,
            contentType: 'application/json',
            body: JSON.stringify({ success: false, message: 'Key route changed. Refresh and try again.' }),
          })
        })
        await modelPriority.fill('12')
        await modelWeight.fill('0')
        const failed = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/channel/model_key_route/settings' &&
          response.request().method() === 'POST'
        )
        await modelEditor.getByRole('button', { name: 'Save', exact: true }).click()
        const rejected = await failed
        expect(rejected.request().postDataJSON()).toMatchObject({
          model,
          group: 'default',
          entry_id: firstRouteID,
          priority: 12,
          weight: 0,
        })
        await expect(page.getByText('Key route changed. Refresh and try again.', { exact: true })).toBeVisible()
        await expect(modelEditor).toBeVisible()
        await page.unroute(settingsPath)
        await modelEditor.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect(modelEditor).toHaveCount(0)
        await defaultReloadRow.getByRole('button', { name: 'Edit routing for Key', exact: false }).click()
        modelEditor = page.getByRole('dialog', { name: 'Edit Model Key routing', exact: true })
        await modelEditor.getByRole('textbox', { name: 'Key priority', exact: true }).fill('0')
        await modelEditor.getByRole('textbox', { name: 'Key weight', exact: true }).fill('0')
        const modelSaved = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/channel/model_key_route/settings' &&
          response.request().method() === 'POST'
        )
        await modelEditor.getByRole('button', { name: 'Save', exact: true }).click()
        const modelResponse = await modelSaved
        const modelRequest = modelResponse.request().postDataJSON()
        const savedModelOrder = await modelResponse.json() as { data: { revision: string } }
        expect(modelRequest).toMatchObject({
          model,
          group: 'default',
          entry_id: firstRouteID,
          priority: 0,
          weight: 0,
        })
        await expect(modelEditor).toHaveCount(0)
        await expect(defaultReloadRow.getByText('Model priority: 0', { exact: true })).toBeVisible()
        await expect(defaultReloadRow.getByText('Model weight: 0', { exact: true })).toBeVisible()
        await page.reload()
        await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(model)
        await group.click()
        await page.getByRole('option', { name: 'default', exact: true }).click()
        const refreshedCard = page.getByRole('article', { name: model, exact: true })
        await refreshedCard.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
        const refreshedRow = refreshedCard.getByRole('list', { name: `Keys for ${model}`, exact: true })
          .locator(`[data-route-entry-id="${firstRouteID}"]`)
        await expect(refreshedRow.getByText('Model priority: 0', { exact: true })).toBeVisible()
        await expect(refreshedRow.getByText('Model weight: 0', { exact: true })).toBeVisible()
        await refreshedRow.getByRole('button', { name: 'Edit routing for Key', exact: false }).click()
        const resetEditor = page.getByRole('dialog', { name: 'Edit Model Key routing', exact: true })
        await resetEditor.getByRole('textbox', { name: 'Key priority', exact: true }).fill('')
        await resetEditor.getByRole('textbox', { name: 'Key weight', exact: true }).fill('')
        const resetResponse = page.waitForResponse((response) =>
          new URL(response.url()).pathname === '/api/channel/model_key_route/settings' &&
          response.request().method() === 'POST'
        )
        await resetEditor.getByRole('button', { name: 'Save', exact: true }).click()
        expect((await resetResponse).request().postDataJSON()).toMatchObject({
          model,
          group: 'default',
          revision: savedModelOrder.data.revision,
          entry_id: firstRouteID,
          priority: null,
          weight: null,
        })
        await expect(resetEditor).toHaveCount(0)
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
      }
      await page.unroute(settingsPath)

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
