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
import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('routing includes a supplier from page two and its prefix models, while retaining exact overrides', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  const prefix = `pr53-supplier-${testInfo.retry}`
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
  await supplier.click()
  await page.getByRole('option', { name: `${prefix} assigned`, exact: true }).click()
  const article = page.getByRole('article', { name: matchedModel, exact: true })
  await expect(article).toBeVisible()
  await expect(page.getByRole('heading', { name: exactModel, exact: true })).toHaveCount(0)
  await article.getByRole('button', { name: `Expand Keys for ${matchedModel}`, exact: true }).click()
  const saved = page.waitForResponse((response) => {
    const url = new URL(response.url())
    return url.pathname === '/api/channel/model_key_route/order' &&
      response.request().method() === 'POST'
  })
  await article.getByRole('button', { name: 'Reorder Key Key #2', exact: true }).press('ArrowLeft')
  expect((await saved).ok()).toBe(true)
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
  const model = `pr53-plugin-editor-${testInfo.retry}`
  const created = await apiRequest<{ id: number }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: 'PR53 account channel',
        type: 1,
        status: 1,
        key: 'pr53-account-fixture-one\npr53-account-fixture-two',
        models: model,
        group: 'default',
        base_url: 'https://pr53-provider.example.test',
      },
    },
  })
  const id = created.data?.id
  expect(id).toBeGreaterThan(0)
  if (id === undefined) throw new Error('Channel fixture was not created')
  // The optional provider's metadata/detail shape drives this frontend branch.
  // Channel creation, routing order and allocation reads still use the real app.
  await page.route(`**/api/channel/${id}`, async (route) => {
    const response = await route.fetch()
    const body = await response.json()
    await route.fulfill({
      response,
      json: {
        ...body,
        data: {
          ...body.data,
          type: 61,
          setting: JSON.stringify({ task_plugin_key: 'pr53-login' }),
        },
      },
    })
  })
  await page.route('**/api/task_plugin_options', (route) => route.fulfill({
    json: {
      success: true,
      data: [{ key: 'pr53-login', name: 'PR53 Login', models: [model], login: true }],
    },
  }))
  await page.route(`**/api/channel/${id}/plugin_credentials`, (route) => route.fulfill({
    json: {
      success: true,
      data: { items: [{ index: 0, label: 'PR53 provider account', account_id: 'pr53-account' }] },
    },
  }))
  await page.goto('/models/routing')
  await page.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
  await page.getByRole('button', { name: 'Edit Channel: PR53 account channel · Key #1', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
  await expect(editor.getByRole('textbox', { name: 'Name', exact: true })).toHaveValue('PR53 account channel')
  await expect(editor.getByText('PR53 provider account', { exact: true })).toBeVisible()
  await editor.getByRole('button', { name: 'Manage Keys', exact: true }).click()
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  await expect(manager.getByRole('region', { name: 'API Keys', exact: true }).getByRole('table')).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(manager).toHaveCount(0)
  await expect(editor).toBeVisible()
  await page.keyboard.press('Escape')
  await expect(editor).toHaveCount(0)
  await expect(page.getByRole('list', { name: `Keys for ${model}`, exact: true })).toBeVisible()
})

test('61 expanded routing cards keep offscreen reads paused and save after three minutes', async ({ page }, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  const prefix = `pr53-budget-${testInfo.retry}`
  const models = Array.from({ length: 61 }, (_, index) =>
    `${prefix}-${String(index + 1).padStart(2, '0')}`
  )
  await apiRequest(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: 'PR53 budget channel',
        type: 1,
        status: 1,
        key: 'pr53-budget-fixture-one\npr53-budget-fixture-two',
        models: models.join(','),
        group: 'default',
      },
    },
  })
  await page.clock.install()
  let apiReads = 0
  let firstModelReads = 0
  page.on('request', (request) => {
    const url = new URL(request.url())
    if (url.pathname.startsWith('/api/') && request.method() === 'GET') apiReads += 1
    if (url.pathname === '/api/channel/model_key_route/order' &&
      request.method() === 'GET' && url.searchParams.get('model') === models[0]) {
      firstModelReads += 1
    }
  })
  await page.goto('/models/routing')
  await page.getByRole('searchbox', { name: 'Search models...', exact: true }).fill(prefix)
  for (const model of models) {
    await page.getByRole('button', { name: `Expand Keys for ${model}`, exact: true }).click()
    await expect(page.getByRole('list', { name: `Keys for ${model}`, exact: true })).toBeVisible()
  }
  const firstArticle = page.getByRole('article', { name: models[0], exact: true })
  const lastArticle = page.getByRole('article', { name: models[60], exact: true })
  await expect(firstArticle).not.toBeInViewport()
  await expect(lastArticle).toBeInViewport()
  await page.clock.pauseAt(new Date(Date.now() + 1000))
  const before = firstModelReads
  // Advance actual browser timers, not wall-clock sleeps or a mocked query hook.
  for (let round = 0; round < 6; round += 1) {
    const sampled = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return url.pathname === '/api/channel/model_key_route/order' &&
        response.request().method() === 'GET' &&
        url.searchParams.get('model') === models[60]
    })
    await page.clock.runFor(30_000)
    expect((await sampled).ok()).toBe(true)
  }
  expect(firstModelReads).toBe(before)
  expect(apiReads).toBeLessThan(360)
  const saved = page.waitForResponse((response) =>
    new URL(response.url()).pathname === '/api/channel/model_key_route/order' &&
    response.request().method() === 'POST'
  )
  await page.clock.resume()
  await lastArticle.getByRole('button', { name: 'Reorder Key Key #2', exact: true }).press('ArrowLeft')
  expect((await saved).ok()).toBe(true)
  await expect(lastArticle.getByText('Custom order', { exact: true })).toBeVisible()
})
