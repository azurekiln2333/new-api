import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('model upstream endpoint rules persist independently of the channel catalog after reload', async ({ page }) => {
  await loginAsRoot(page)
  const name = `any-endpoint-${randomUUID().slice(0, 8)}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name,
        type: 1,
        key: 'r98-fictional-browser-credential',
        models: 'r98-model-a,r98-model-b',
        group: 'default',
        status: 1,
      },
    },
  })
  const id = created.data?.ids[0]
  if (!id) throw new Error('The R98 channel fixture was not created')
  try {
    await page.addInitScript(() => {
      localStorage.setItem('channels:view-mode', 'table')
      localStorage.setItem('channel-status-filter', 'all')
    })
    await page.goto(`/channels/?filter=${name}`)
    const row = page.locator(`[data-sortable-id="channel:${id}"]`)
    const drawer = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
    await row.getByRole('button', { name: 'Edit', exact: true }).click()

    // Channel-level declaration includes the Gemini native endpoint.
    await drawer.getByRole('tab', { name: /Request & Response/ }).click()
    const endpoints = drawer.getByRole('combobox', { name: 'Supported upstream endpoints' })
    await endpoints.click()
    await page
      .getByRole('option', { name: 'Responses and Gemini generateContent', exact: true })
      .click()
    await expect(endpoints).toHaveText('Responses and Gemini generateContent')

    // Per-model endpoint on the Connection & Models tab.
    await drawer.getByRole('tab', { name: /Connection & Models/ }).click()
    await drawer
      .getByRole('button', { name: 'Set model upstream endpoints', exact: true })
      .click()
    const editor = page.getByRole('dialog', { name: 'Model upstream endpoint', exact: true })
    await expect(editor).toBeVisible()
    await expect(editor.getByText(/Inherits the channel upstream endpoints/)).toBeVisible()
    await editor
      .getByRole('combobox', { name: 'Upstream endpoint for r98-model-a', exact: true })
      .click()
    await page
      .getByRole('option', { name: 'Gemini generateContent (:generateContent)', exact: true })
      .click()
    const auth = editor.getByRole('combobox', { name: 'Gemini endpoint authentication', exact: true })
    await auth.click()
    await page.getByRole('option', { name: 'Authorization: Bearer header', exact: true }).click()
    await editor.getByRole('button', { name: 'Add rule', exact: true }).click()
    await editor.getByRole('textbox', { name: 'Model or prefix' }).last().fill('gemini-*')
    await editor.getByRole('combobox', { name: 'Target endpoint', exact: true }).last().click()
    await page.getByRole('option', { name: 'Gemini generateContent (:generateContent)', exact: true }).click()
    // Switch to the second model and pin it to Responses.
    await editor.locator('#model-endpoint-model').click()
    await page.getByRole('option', { name: 'r98-model-b', exact: true }).click()
    await editor
      .getByRole('combobox', { name: 'Upstream endpoint for r98-model-b', exact: true })
      .click()
    await page.getByRole('option', { name: 'Responses (/v1/responses)', exact: true }).click()
    await editor.getByRole('button', { name: 'Done', exact: true }).click()
    await expect(editor).toHaveCount(0)

    const saved = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT'
    )
    await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
    expect(((await (await saved).json()) as { success: boolean }).success).toBe(true)
    await expect(drawer).toHaveCount(0)

    // Refresh and reopen: the saved values are rendered from the stored channel.
    await page.reload()
    await row.getByRole('button', { name: 'Edit', exact: true }).click()
    await drawer.getByRole('tab', { name: /Request & Response/ }).click()
    await expect(endpoints).toHaveText('Responses and Gemini generateContent')
    await drawer.getByRole('tab', { name: /Connection & Models/ }).click()
    await expect(
      drawer.getByText('3 model mapping(s)', { exact: true })
    ).toBeVisible()
    await drawer
      .getByRole('button', { name: 'Set model upstream endpoints', exact: true })
      .click()
    await expect(editor).toBeVisible()
    await expect(editor.locator('input[value="gemini-*"]')).toBeVisible()
    await expect(
      editor.getByRole('combobox', { name: 'Upstream endpoint for r98-model-a', exact: true })
    ).toHaveText('Gemini generateContent (:generateContent)')
    await expect(
      editor.getByRole('combobox', { name: 'Gemini endpoint authentication', exact: true })
    ).toHaveText('Authorization: Bearer header')
    await editor.locator('#model-endpoint-model').click()
    await page.getByRole('option', { name: 'r98-model-b', exact: true }).click()
    await expect(
      editor.getByRole('combobox', { name: 'Upstream endpoint for r98-model-b', exact: true })
    ).toHaveText('Responses (/v1/responses)')

    await editor.getByRole('button', { name: 'Done', exact: true }).click()

    // Removing catalog entries does not remove endpoint rules or grant new models.
    await drawer.getByRole('button', { name: 'Clear All', exact: true }).click()
    const cleared = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT'
    )
    await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
    expect(((await (await cleared).json()) as { success: boolean }).success).toBe(true)
    await expect(drawer).toHaveCount(0)
    await page.reload()
    await row.getByRole('button', { name: 'Edit', exact: true }).click()
    await drawer.getByRole('tab', { name: /Connection & Models/ }).click()
    await expect(
      drawer.getByText('3 model mapping(s)', { exact: true })
    ).toBeVisible()
    await drawer
      .getByRole('button', { name: 'Set model upstream endpoints', exact: true })
      .click()
    await expect(editor.locator('#model-endpoint-model')).toHaveCount(0)
    await expect(editor.getByRole('button', { name: 'Done', exact: true })).toBeEnabled()
    for (const pattern of ['r98-model-a', 'gemini-*', 'r98-model-b']) {
      await expect(editor.locator(`input[value="${pattern}"]`)).toBeVisible()
    }
    await expect(editor.getByRole('button', { name: 'Done', exact: true })).toBeEnabled()
    await editor.getByRole('button', { name: 'Add rule', exact: true }).click()
    await editor
      .getByRole('textbox', { name: 'Model or prefix' })
      .last()
      .fill('future-exact-model')
    await editor.getByRole('button', { name: 'Done', exact: true }).click()
    await expect(editor).toHaveCount(0)
    await expect(
      drawer.getByText('4 model mapping(s)', { exact: true })
    ).toBeVisible()
    const resaved = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === '/api/channel/' && response.request().method() === 'PUT'
    )
    await drawer.getByRole('button', { name: 'Update Channel', exact: true }).click()
    expect(((await (await resaved).json()) as { success: boolean }).success).toBe(true)
    await expect(drawer).toHaveCount(0)
    await page.reload()
    await row.getByRole('button', { name: 'Edit', exact: true }).click()
    await drawer.getByRole('tab', { name: /Connection & Models/ }).click()
    await drawer
      .getByRole('button', { name: 'Set model upstream endpoints', exact: true })
      .click()
    await expect(editor.locator('input[value="future-exact-model"]')).toBeVisible()
    await expect(editor.getByRole('button', { name: 'Done', exact: true })).toBeEnabled()

    const persisted = await apiRequest<{ models: string; setting: string }>(page, `/api/channel/${id}`)
    expect(persisted.data?.models).toBe('')
    expect(JSON.parse(persisted.data?.setting ?? '{}')).toMatchObject({
      supported_endpoints: ['responses', 'gemini'],
      model_endpoints: {
        'r98-model-a': 'gemini',
        'r98-model-b': 'responses',
        'gemini-*': 'gemini',
        'future-exact-model': 'chat',
      },
      gemini_upstream_auth: 'bearer',
    })
  } finally {
    await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
  }
})
