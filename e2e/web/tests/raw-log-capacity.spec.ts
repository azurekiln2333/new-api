import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const capacityKey = 'log_setting.request_content_capacity_bytes'
const captureKey = 'log_setting.request_content_max_bytes'
const capacityLabel = 'Request content capacity (GB)'
const captureLabel = 'Request content limit (bytes)'

type SavedOption = { key: string; value: string }
type LogStorageSummary = {
  capture_max_bytes: number
  request_content_capacity: { limit_bytes: number }
}

test('raw request log capacity saves and reloads independently of the capture limit', async ({ page }) => {
  await loginAsRoot(page)
  const original = await apiRequest<SavedOption[]>(page, '/api/option/')
  const options = original.data ?? []
  const restore = options.filter((option) =>
    option.key === capacityKey || option.key === captureKey
  )
  expect(restore).toHaveLength(2)
  const unchanged = Object.fromEntries(options
    .filter((option) => option.key.startsWith('log_setting.') &&
      option.key !== capacityKey && option.key !== captureKey)
    .map((option) => [option.key, option.value]))

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [
        { key: capacityKey, value: 1000000000 },
        { key: captureKey, value: 4096 },
      ] },
    })
    await page.goto('/system-settings/operations/logs')
    const capacity = page.getByRole('spinbutton', { name: capacityLabel, exact: true })
    const capture = page.getByRole('spinbutton', { name: captureLabel, exact: true })
    const save = page.getByRole('button', { name: 'Save log settings', exact: true })
    await expect(capacity).toHaveValue('1')
    await expect(capture).toHaveValue('4096')

    for (const value of [
      { gb: '5.25', bytes: 5250000000, display: '5.3 GB' },
      { gb: '0', bytes: 0, display: 'Unlimited' },
    ]) {
      await capacity.fill(value.gb)
      const savedResponse = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/option/batch' &&
        response.request().method() === 'PUT'
      )
      await save.click()
      const saved = await savedResponse
      expect(saved.ok()).toBe(true)
      expect(saved.request().postDataJSON()).toEqual({
        options: [{ key: capacityKey, value: value.bytes }],
      })
      expect((await saved.json() as { success: boolean }).success).toBe(true)
      await expect(save).toBeEnabled()

      await page.reload()
      await expect(capacity).toHaveValue(value.gb)
      await expect(capture).toHaveValue('4096')
      await expect(page.getByText(`Request content capacity: ${value.display}`, { exact: true })).toBeVisible()
      const persisted = await apiRequest<SavedOption[]>(page, '/api/option/')
      expect(persisted.data).toEqual(expect.arrayContaining([
        { key: capacityKey, value: String(value.bytes) },
        { key: captureKey, value: '4096' },
      ]))
      const storage = await apiRequest<LogStorageSummary>(page, '/api/option/log_storage')
      expect(storage.data?.request_content_capacity.limit_bytes).toBe(value.bytes)
      expect(storage.data?.capture_max_bytes).toBe(4096)
    }

    await capture.fill('8192')
    const savedResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/option/batch' &&
      response.request().method() === 'PUT'
    )
    await save.click()
    const saved = await savedResponse
    expect(saved.ok()).toBe(true)
    expect(saved.request().postDataJSON()).toEqual({
      options: [{ key: captureKey, value: 8192 }],
    })
    expect((await saved.json() as { success: boolean }).success).toBe(true)
    await expect(save).toBeEnabled()
    await page.reload()
    await expect(capacity).toHaveValue('0')
    await expect(capture).toHaveValue('8192')
    const storage = await apiRequest<LogStorageSummary>(page, '/api/option/log_storage')
    expect(storage.data?.request_content_capacity.limit_bytes).toBe(0)
    expect(storage.data?.capture_max_bytes).toBe(8192)
    const persisted = await apiRequest<SavedOption[]>(page, '/api/option/')
    expect(persisted.data).toEqual(expect.arrayContaining([
      { key: capacityKey, value: '0' },
      { key: captureKey, value: '8192' },
    ]))
    expect(Object.fromEntries((persisted.data ?? [])
      .filter((option) => Object.hasOwn(unchanged, option.key))
      .map((option) => [option.key, option.value]))).toEqual(unchanged)
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: restore },
    })
  }
})

test('raw request log capacity validation leaves saved capacity and capture limits unchanged', async ({ page }) => {
  await loginAsRoot(page)
  const original = await apiRequest<SavedOption[]>(page, '/api/option/')
  const restore = (original.data ?? []).filter((option) =>
    option.key === capacityKey || option.key === captureKey
  )
  expect(restore).toHaveLength(2)

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [
        { key: capacityKey, value: 1000000000 },
        { key: captureKey, value: 4096 },
      ] },
    })
    let saves = 0
    page.on('request', (request) => {
      if (new URL(request.url()).pathname === '/api/option/batch' && request.method() === 'PUT') {
        saves += 1
      }
    })
    await page.goto('/system-settings/operations/logs')
    for (const invalid of [
      { label: capacityLabel, value: '-1' },
      { label: capacityLabel, value: '-0.0000000001' },
      { label: capacityLabel, value: '9007200' },
      { label: captureLabel, value: '255' },
    ]) {
      await expect(page.getByRole('spinbutton', { name: capacityLabel, exact: true })).toHaveValue('1')
      const input = page.getByRole('spinbutton', { name: invalid.label, exact: true })
      await input.fill(invalid.value)
      await page.getByRole('button', { name: 'Save log settings', exact: true }).click()
      await expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(saves).toBe(0)
      const persisted = await apiRequest<SavedOption[]>(page, '/api/option/')
      expect(persisted.data).toEqual(expect.arrayContaining([
        { key: capacityKey, value: '1000000000' },
        { key: captureKey, value: '4096' },
      ]))
      // Reload the actual application, not just the input, before the next case.
      await page.reload()
      await expect(page.getByRole('spinbutton', { name: capacityLabel, exact: true })).toHaveValue('1')
      await expect(page.getByRole('spinbutton', { name: captureLabel, exact: true })).toHaveValue('4096')
    }
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: restore },
    })
  }
})
