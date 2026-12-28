import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type KeyPage = {
  revision: number
  keys: {
    id: string
    rev: number
    index: number
    name: string
    remark: string
    reason?: string
    status: number
    key_preview: string
  }[]
}

test('manager adds per-Key metadata, keeps a full second page and remembers filters across channels', async ({
  page,
}, testInfo) => {
  test.setTimeout(120_000)
  await loginAsRoot(page)
  const oldPreference = await page.evaluate(() =>
    localStorage.getItem('newapi:key-manager:v1:status')
  )
  await page.evaluate(() => {
    localStorage.setItem('newapi:key-manager:v1:status', 'all')
    localStorage.setItem('channels:view-mode', 'table')
    localStorage.setItem('i18nextLng', 'en')
  })
  const channelIds: number[] = []
  const prefix = `e2e-key-manager-${Date.now()}`
  const readKeys = (channelId: number) =>
    apiRequest<KeyPage>(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: { channel_id: channelId, action: 'get_key_status', page_size: 100 },
    })
  const openManager = async (name: string) => {
    await page.getByPlaceholder('Filter by name, ID, or key...').fill(name)
    const row = page.getByRole('row').filter({ hasText: name })
    await expect(row).toHaveCount(1)
    await row.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page
      .getByRole('menuitem', { name: 'Manage Keys', exact: true })
      .click()
    return page.getByRole('dialog', { name: /Multi-Key Management/ })
  }
  try {
    for (const [suffix, count] of [
      ['first', 21],
      ['second', 2],
    ] as const) {
      const created = await apiRequest<{ ids: number[] }>(
        page,
        '/api/channel/',
        {
          method: 'POST',
          data: {
            mode: 'multi_to_single',
            multi_key_mode: 'random',
            channel: {
              name: `${prefix}-${suffix}`,
              type: 1,
              key: Array.from(
                { length: count },
                (_, index) => `${prefix}-${suffix}-${index}`
              ).join(String.fromCharCode(10)),
              models: 'gpt-6-astra',
              group: 'default',
              status: 1,
            },
          },
        }
      )
      const id = created.data?.ids[0]
      if (!id) throw new Error('The test requires a created channel')
      channelIds.push(id)
    }
    const firstId = channelIds[0]
    const initial = (await readKeys(firstId)).data
    const disabled = initial?.keys[20]
    if (!initial || !disabled)
      throw new Error('The first channel needs 21 Keys')
    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: {
        channel_id: firstId,
        action: 'disable_key',
        key_entry_id: disabled.id,
        expected_rev: disabled.rev,
      },
    })
    const disabledAfter = (await readKeys(firstId)).data?.keys[20]
    expect(disabledAfter).toMatchObject({ status: 2 })
    await apiRequest(page, '/api/channel/multi_key/manage', {
      method: 'POST',
      data: {
        channel_id: firstId,
        action: 'set_key_remark',
        key_entry_id: disabled.id,
        expected_rev: disabled.rev + 1,
        remark: 'Disabled key note',
        reason: 'Waiting for review',
      },
    })
    const afterReason = (await readKeys(firstId)).data
    expect(afterReason?.keys[20]).toMatchObject({
      remark: 'Disabled key note',
      reason: 'Waiting for review',
      status: 2,
    })
    await page.goto('/channels')
    const manager = await openManager(`${prefix}-first`)
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await expect(manager.getByRole('columnheader')).toHaveText([
      'Key ID',
      'Name',
      'Key',
      'Allowed Models',
      'Remark',
      'Concurrency group',
      'Priority',
      'Weight',
      'Quota',
      'Bound User',
      'Disabled Reason',
      'Disabled Time',
      'Status',
      'Actions',
    ])
    const target = initial.keys[0]
    const targetRow = manager
      .getByRole('row')
      .filter({ has: page.getByRole('cell', { name: target.id, exact: true }) })
    await expect(targetRow.getByRole('cell').nth(0)).toHaveText(target.id)
    await expect(targetRow.getByRole('cell').nth(1)).toHaveText('-')
    await expect(targetRow.getByRole('cell').nth(2)).toContainText(
      target.key_preview
    )
    await expect(targetRow.getByRole('cell').nth(12)).toHaveText('Enabled')
    await expect(targetRow.getByRole('cell').nth(13)).toHaveCSS(
      'position',
      'sticky'
    )
    const disableRequest = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'disable_key'
    )
    await targetRow
      .getByRole('button', { name: 'Disable', exact: true })
      .click()
    expect((await disableRequest).postDataJSON()).toMatchObject({
      channel_id: firstId,
      action: 'disable_key',
      key_entry_id: target.id,
      expected_rev: target.rev,
    })
    await expect(
      page.getByRole('alertdialog', { name: 'Confirm Action', exact: true })
    ).toHaveCount(0)
    await expect(targetRow).toHaveCount(0)
    expect((await readKeys(firstId)).data?.keys[0]).toMatchObject({
      id: target.id,
      status: 2,
      rev: target.rev + 1,
    })
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'All Status', exact: true }).click()
    await expect(targetRow.getByRole('cell').nth(12)).toHaveText(
      'Manual Disabled'
    )
    await targetRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    let remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(
      remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })
    ).toHaveValue('')
    await remark
      .getByRole('textbox', { name: 'Remark', exact: true })
      .fill('Edited in manager')
    await remark
      .getByRole('textbox', { name: 'Disabled Reason', exact: true })
      .fill('Manual review required')
    await page.screenshot({
      path: testInfo.outputPath('key-manager-disabled-reason.png'),
      fullPage: true,
    })
    const reasonRequest = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'set_key_configuration'
    )
    await remark.getByRole('button', { name: 'Save', exact: true }).click()
    expect((await reasonRequest).postDataJSON()).toMatchObject({
      channel_id: firstId,
      key_entry_id: target.id,
      expected_rev: target.rev + 1,
      remark: 'Edited in manager',
      reason: 'Manual review required',
    })
    await expect(remark).toHaveCount(0)
    await expect(
      targetRow.getByText('Manual review required', { exact: true })
    ).toBeVisible()
    const annotated = (await readKeys(firstId)).data?.keys[0]
    expect(annotated).toMatchObject({
      id: target.id,
      status: 2,
      remark: 'Edited in manager',
      reason: 'Manual review required',
      rev: target.rev + 2,
    })
    await targetRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(
      remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })
    ).toHaveValue('Manual review required')
    await remark
      .getByRole('textbox', { name: 'Disabled Reason', exact: true })
      .fill('Discarded reason')
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    expect((await readKeys(firstId)).data?.keys[0]).toEqual(annotated)
    await targetRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await remark
      .getByRole('textbox', { name: 'Disabled Reason', exact: true })
      .fill('')
    await remark.getByRole('button', { name: 'Save', exact: true }).click()
    await expect(remark).toHaveCount(0)
    await expect(
      targetRow.getByText('Manual review required', { exact: true })
    ).toHaveCount(0)
    const cleared = (await readKeys(firstId)).data?.keys[0]
    expect(cleared).toMatchObject({
      status: 2,
      remark: 'Edited in manager',
      rev: target.rev + 3,
    })
    expect(cleared?.reason ?? '').toBe('')
    const enableRequest = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'enable_key'
    )
    await targetRow.getByRole('button', { name: 'Enable', exact: true }).click()
    expect((await enableRequest).postDataJSON()).toMatchObject({
      channel_id: firstId,
      key_entry_id: target.id,
      expected_rev: target.rev + 3,
    })
    await expect(
      page.getByRole('alertdialog', { name: 'Confirm Action', exact: true })
    ).toHaveCount(0)
    await expect(
      targetRow.getByRole('button', { name: 'Disable', exact: true })
    ).toBeEnabled()
    await targetRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(
      remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })
    ).toBeDisabled()
    await expect(
      remark.getByText('Disable this key before editing its disabled reason.', {
        exact: true,
      })
    ).toBeVisible()
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    // Delete is a destructive action and only lives in the row's overflow menu.
    await targetRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Delete', exact: true }).click()
    const deletion = page.getByRole('alertdialog', {
      name: 'Confirm Action',
      exact: true,
    })
    await expect(deletion).toBeVisible()
    await deletion.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(deletion).toHaveCount(0)
    const beforeAppend = (await readKeys(firstId)).data
    expect(beforeAppend?.keys.slice(1)).toEqual(afterReason?.keys.slice(1))
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await manager
      .getByRole('button', { name: 'Next page', exact: true })
      .click()
    await expect(manager.getByText('Page 2 of 2')).toBeVisible()
    await manager.getByRole('button', { name: 'Add key', exact: true }).click()
    const addition = page.getByRole('alertdialog', {
      name: 'Add key',
      exact: true,
    })
    await addition
      .getByLabel('Upstream Key', { exact: true })
      .fill(`${prefix}-added`)
    await addition.getByLabel(/Name/).fill('Added account')
    await addition.getByLabel(/Remark/).fill('Added note')
    await addition.getByRole('button', { name: 'Add key', exact: true }).click()
    await expect(addition).toHaveCount(0)
    await expect(manager.getByText('Page 2 of 3')).toBeVisible()
    await expect(
      manager.getByRole('combobox', { name: 'Status', exact: true })
    ).toContainText('Enabled')
    const afterSingle = (await readKeys(firstId)).data
    expect(afterSingle?.keys.slice(0, 21)).toEqual(beforeAppend?.keys)
    expect(afterSingle?.keys[21]).toMatchObject({
      name: 'Added account',
      remark: 'Added note',
    })
    expect(afterSingle?.keys.slice(0, 21).map((key) => key.id)).toEqual(
      initial.keys.map((key) => key.id)
    )

    await manager
      .getByRole('button', { name: 'Batch Add', exact: true })
      .click()
    const batch = page.getByRole('alertdialog', {
      name: 'Batch Add',
      exact: true,
    })
    await batch
      .getByLabel('Upstream Key', { exact: true })
      .fill(`${prefix}-batch-shared`)
    await batch.getByLabel(/Name/).fill('Batch first')
    await batch.getByRole('button', { name: 'Add Row', exact: true }).click()
    await batch
      .getByLabel('Upstream Key', { exact: true })
      .nth(1)
      .fill(`${prefix}-batch-shared`)
    await batch
      .getByLabel(/Remark/)
      .nth(1)
      .fill('Batch second note')
    await batch.getByRole('button', { name: 'Add', exact: true }).click()
    await expect(batch).toHaveCount(0)
    await expect(manager.getByText('Page 2 of 3')).toBeVisible()
    const afterBatch = (await readKeys(firstId)).data
    expect(
      afterBatch?.keys.slice(21).map(({ name, remark }) => ({ name, remark }))
    ).toEqual([
      { name: 'Added account', remark: 'Added note' },
      { name: 'Batch first', remark: '' },
      { name: '', remark: 'Batch second note' },
    ])
    expect(new Set(afterBatch?.keys.map((key) => key.id)).size).toBe(24)
    await manager
      .getByRole('combobox', { name: 'Keys per page', exact: true })
      .click()
    await page.getByRole('option', { name: '20', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await page.screenshot({
      path: testInfo.outputPath('key-manager-metadata-pagination.png'),
      fullPage: true,
    })
    await page.setViewportSize({ width: 390, height: 844 })
    await expect(
      manager.getByRole('combobox', { name: 'Keys per page', exact: true })
    ).toBeVisible()
    await expect
      .poll(() =>
        page.evaluate(
          () => document.documentElement.scrollWidth <= window.innerWidth
        )
      )
      .toBe(true)
    await page.screenshot({
      path: testInfo.outputPath('key-manager-mobile.png'),
      fullPage: true,
    })
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page
      .getByRole('option', { name: 'Manual Disabled', exact: true })
      .click()
    const disabledRow = manager.getByRole('row').filter({
      has: page.getByRole('cell', { name: disabled.id, exact: true }),
    })
    await disabledRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
    remark = page.getByRole('dialog', { name: 'Edit Key', exact: true })
    await expect(
      remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })
    ).toHaveValue('Waiting for review')
    await expect(
      remark.getByRole('textbox', { name: 'Disabled Reason', exact: true })
    ).toBeEditable()
    await page.screenshot({
      path: testInfo.outputPath('key-manager-disabled-reason-mobile.png'),
      fullPage: true,
    })
    await remark.getByRole('button', { name: 'Cancel', exact: true }).click()
    await expect(remark).toHaveCount(0)
    await manager.getByRole('combobox', { name: 'Status', exact: true }).click()
    await page.getByRole('option', { name: 'Enabled', exact: true }).click()
    await expect(manager.getByText('Page 1 of 2')).toBeVisible()
    await page.keyboard.press('Escape')
    await expect(manager).toHaveCount(0)
    const request = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'get_key_status'
    )
    await openManager(`${prefix}-second`)
    expect((await request).postDataJSON()).toMatchObject({
      channel_id: channelIds[1],
      status: 1,
      page: 1,
    })
    await expect(
      manager.getByRole('combobox', { name: 'Status', exact: true })
    ).toContainText('Enabled')
    await page.reload()
    const afterReloadRequest = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'get_key_status'
    )
    await openManager(`${prefix}-first`)
    expect((await afterReloadRequest).postDataJSON()).toMatchObject({
      channel_id: firstId,
      status: 1,
      page: 1,
    })
    await page.evaluate(() =>
      localStorage.setItem('newapi:key-manager:v1:status', '99')
    )
    await page.reload()
    const invalidPreferenceRequest = page.waitForRequest(
      (req) =>
        new URL(req.url()).pathname === '/api/channel/multi_key/manage' &&
        req.method() === 'POST' &&
        req.postDataJSON().action === 'get_key_status'
    )
    await openManager(`${prefix}-first`)
    expect((await invalidPreferenceRequest).postDataJSON()).not.toHaveProperty(
      'status'
    )
    await expect(
      manager.getByRole('combobox', { name: 'Status', exact: true })
    ).toContainText('All Status')
  } finally {
    for (const id of channelIds)
      await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    await page.evaluate((value) => {
      if (value === null)
        localStorage.removeItem('newapi:key-manager:v1:status')
      else localStorage.setItem('newapi:key-manager:v1:status', value)
    }, oldPreference)
  }
})
