import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyStatus = {
  id: string
  rev: number
  index: number
  name: string
  remark: string
}

test('Key names save, cancel and clear independently from remarks and sibling Keys', async ({
  page,
}) => {
  await loginAsRoot(page)
  const channelName = `e2e-key-name-${Date.now()}`
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'multi_to_single',
      multi_key_mode: 'random',
      channel: {
        name: channelName,
        type: 1,
        key: 'e2e-name-first-key\ne2e-name-second-key',
        models: 'gpt-6-astra',
        group: 'default',
        status: 1,
      },
    },
  })
  const channelId = created.data?.ids[0]
  expect(channelId).toBeGreaterThan(0)
  const initial = await apiRequest<{ keys: KeyStatus[] }>(
    page,
    '/api/channel/multi_key/manage',
    { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
  )
  const selected = initial.data?.keys.find((key) => key.index === 1)
  const sibling = initial.data?.keys.find((key) => key.index === 0)
  if (!selected || !sibling) throw new Error('The channel needs two stable Keys')
  expect(selected.name).toBe('')
  await apiRequest(page, '/api/channel/multi_key/manage', {
    method: 'POST',
    data: {
      channel_id: channelId,
      action: 'set_key_remark',
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      remark: 'Keep this independent note',
    },
  })
  await expect(
    apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: {
        channel_id: channelId,
        action: 'set_key_name',
        key_entry_id: selected.id,
        expected_rev: selected.rev + 1,
        name: null,
      },
    })
  ).rejects.toThrow('did not return a successful API envelope')
  await apiRequest(page, '/api/channel/multi_key/manage', {
    method: 'POST',
    data: {
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: sibling.id,
      expected_rev: sibling.rev,
      name: 'Sibling account',
    },
  })

  await page.addInitScript(() => {
    window.localStorage.setItem('channels:view-mode', 'table')
  })
  await page.goto('/channels')
  await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
  const channelRow = page.getByRole('row').filter({ hasText: channelName })
  await expect(channelRow).toHaveCount(1)
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
  const keyRow = manager.getByRole('row').filter({
    has: page.getByRole('cell', { name: selected.id, exact: true }),
  })
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  const editor = page.getByRole('dialog', { name: 'Name', exact: true })
  const input = editor.getByRole('textbox', { name: 'Name', exact: true })
  await expect(input).toHaveValue('')
  await input.fill('Discarded name')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('')
  await input.fill('Primary account')
  const saveResponse = page.waitForResponse((response) => {
    if (
      new URL(response.url()).pathname !== '/api/channel/multi_key/manage' ||
      response.request().method() !== 'POST'
    ) {
      return false
    }
    return response.request().postDataJSON().action === 'set_key_name'
  })
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  const saved = await saveResponse
  expect(saved.ok()).toBe(true)
  expect(saved.request().postDataJSON()).toEqual({
    channel_id: channelId,
    action: 'set_key_name',
    key_entry_id: selected.id,
    expected_rev: selected.rev + 1,
    name: 'Primary account',
  })
  expect((await saved.json() as { success: boolean }).success).toBe(true)
  await expect(editor).toHaveCount(0)
  await expect(keyRow.getByRole('cell', { name: 'Primary account', exact: true })).toBeVisible()
  await expect(keyRow.getByRole('cell', { name: 'Keep this independent note', exact: true })).toBeVisible()

  await page.reload()
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await expect(keyRow.getByRole('cell', { name: 'Primary account', exact: true })).toBeVisible()
  await expect(manager.getByRole('cell', { name: 'Sibling account', exact: true })).toBeVisible()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('Primary account')
  await editor.getByRole('button', { name: 'Clear', exact: true }).click()
  await expect(input).toHaveValue('')
  await editor.getByRole('button', { name: 'Save', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await page.reload()
  await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
  await keyRow.getByRole('button', { name: 'Open menu', exact: true }).click()
  await page.getByRole('menuitem', { name: 'Name', exact: true }).click()
  await expect(input).toHaveValue('')
  await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
  await expect(editor).toHaveCount(0)
  await expect(keyRow.getByRole('cell', { name: 'Keep this independent note', exact: true })).toBeVisible()
  await expect(manager.getByRole('cell', { name: 'Sibling account', exact: true })).toBeVisible()
  const final = await apiRequest<{ keys: KeyStatus[] }>(
    page,
    '/api/channel/multi_key/manage',
    { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
  )
  expect(final.data?.keys.find((key) => key.id === selected.id)).toMatchObject({
    id: selected.id,
    rev: selected.rev + 3,
    name: '',
    remark: 'Keep this independent note',
  })
  expect(final.data?.keys.find((key) => key.id === sibling.id)).toMatchObject({
    id: sibling.id,
    name: 'Sibling account',
  })
})

for (const provider of [
  { name: 'OpenAI', type: 1, settings: '{}', other: '', canAppend: true },
  {
    name: 'Vertex API key',
    type: 41,
    settings: '{"vertex_key_type":"api_key"}',
    other: '{"default":"us-central1"}',
    canAppend: false,
  },
]) {
  test(`a ${provider.name} single-Key name saves and clears across reloads without adding an allocation or changing remarks`, async ({
    page,
  }) => {
    await loginAsRoot(page)
    const channelName = `e2e-single-key-name-${provider.type}-${Date.now()}`
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: channelName,
          type: provider.type,
          settings: provider.settings,
          other: provider.other,
          key: 'e2e-single-name-key',
          models: 'gpt-6-astra',
          group: 'default',
          status: 1,
          remark: 'Keep the channel remark',
        },
      },
    })
    const channelId = created.data?.ids[0]
    expect(channelId).toBeGreaterThan(0)
    const initial = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(initial.data?.keys).toHaveLength(1)
    const selected = initial.data?.keys[0]
    if (!selected) throw new Error('The channel needs one stable Key')

    await page.addInitScript(() => {
      window.localStorage.setItem('channels:view-mode', 'table')
    })
    await page.goto('/channels')
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(channelName)
    const channelRow = page.getByRole('row').filter({ hasText: channelName })
    await expect(channelRow).toHaveCount(1)
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    const manager = page.getByRole(provider.canAppend ? 'alertdialog' : 'dialog', {
      name: 'Multi-Key Management',
      exact: true,
    })
    await expect(manager.getByText('-', { exact: true })).toBeVisible()
    await expect(manager).not.toContainText('e2e-single-name-key')
    if (provider.canAppend) {
      await expect(manager.getByRole('button', { name: 'Add', exact: true })).toBeDisabled()
      await expect(manager.getByLabel('Upstream Key', { exact: true })).toHaveValue('')
    } else {
      await expect(manager.getByRole('button', { name: 'Add', exact: true })).toHaveCount(0)
      await expect(manager.getByLabel('Upstream Key', { exact: true })).toHaveCount(0)
      await expect(manager.getByRole('combobox')).toHaveCount(0)
    }
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByRole('dialog', { name: 'Name', exact: true })
    const input = editor.getByRole('textbox', { name: 'Name', exact: true })
    await input.fill('Discarded single name')
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)
    const cancelled = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(cancelled.data?.keys[0]).toMatchObject({
      id: selected.id,
      rev: selected.rev,
      name: selected.name,
      remark: selected.remark,
    })

    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('')
    await input.fill('Single upstream account')
    const saveResponse = page.waitForResponse((response) => {
      return (
        new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
        response.request().method() === 'POST' &&
        response.request().postDataJSON().action === 'set_key_name'
      )
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const saved = await saveResponse
    expect(saved.ok()).toBe(true)
    expect(saved.request().postDataJSON()).toEqual({
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: selected.id,
      expected_rev: selected.rev,
      name: 'Single upstream account',
    })
    expect((await saved.json() as { success: boolean }).success).toBe(true)
    await expect(editor).toHaveCount(0)
    await expect(manager.getByText('Single upstream account', { exact: true })).toBeVisible()

    await page.reload()
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    await expect(manager.getByText('Single upstream account', { exact: true })).toBeVisible()
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('Single upstream account')
    await editor.getByRole('button', { name: 'Clear', exact: true }).click()
    await expect(input).toHaveValue('')
    const clearResponse = page.waitForResponse((response) => {
      return (
        new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
        response.request().method() === 'POST' &&
        response.request().postDataJSON().action === 'set_key_name'
      )
    })
    await editor.getByRole('button', { name: 'Save', exact: true }).click()
    const cleared = await clearResponse
    expect(cleared.ok()).toBe(true)
    expect(cleared.request().postDataJSON()).toEqual({
      channel_id: channelId,
      action: 'set_key_name',
      key_entry_id: selected.id,
      expected_rev: selected.rev + 1,
      name: '',
    })
    expect((await cleared.json() as { success: boolean }).success).toBe(true)
    await expect(editor).toHaveCount(0)
    await page.reload()
    await channelRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    await expect(manager.getByText('-', { exact: true })).toBeVisible()
    await manager.getByRole('button', { name: 'Edit', exact: true }).click()
    await expect(input).toHaveValue('')
    await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(editor).toHaveCount(0)

    const final = await apiRequest<{ keys: KeyStatus[] }>(
      page,
      '/api/channel/multi_key/manage',
      { method: 'POST', data: { channel_id: channelId, action: 'get_key_status' } }
    )
    expect(final.data?.keys).toHaveLength(1)
    expect(final.data?.keys[0]).toMatchObject({
      id: selected.id,
      rev: selected.rev + 2,
      name: '',
      remark: selected.remark,
    })
    const channel = await apiRequest<{
      remark: string
      channel_info: { is_multi_key: boolean }
    }>(page, `/api/channel/${channelId}`)
    expect(channel.data?.channel_info.is_multi_key).toBe(false)
    expect(channel.data?.remark).toBe('Keep the channel remark')
  })
}
