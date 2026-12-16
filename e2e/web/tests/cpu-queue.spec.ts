import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('CPU admission settings persist and the monitor reports gateway rejections', async ({ page }) => {
  await loginAsRoot(page)
  const original = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  const options = original.data?.filter(({ key }) => key.startsWith('performance_setting.cpu_queue_'))
  expect(options).toHaveLength(3)
  try {
    await page.goto('/system-settings/operations/performance')
    const enabled = page.getByRole('switch', { name: 'Queue requests under CPU overload' })
    await expect(enabled).toBeChecked()
    const length = page.getByRole('spinbutton', { name: 'Maximum queue length' })
    await length.fill('23')
    await enabled.click()
    const saved = page.waitForResponse((response) =>
      response.url().includes('/api/option/') && response.request().method() === 'PUT'
    )
    await page.getByRole('button', { name: 'Save Changes', exact: true }).click()
    expect((await (await saved).json()).success).toBe(true)
    await page.reload()
    await expect(enabled).not.toBeChecked()
    await expect(length).toHaveValue('23')
    await expect(page.getByText('Gateway rejections since startup')).toBeVisible()
    await expect(page.getByText('Queue depth', { exact: true })).toBeVisible()
    await expect(
      page.getByText('Last queue wait (ms)', { exact: true })
    ).toBeVisible()
    await expect(
      page.getByText('Oldest queued wait (ms)', { exact: true })
    ).toBeVisible()

    const statsResponse = page.waitForResponse((response) => {
      const url = new URL(response.url())
      return (
        url.pathname === '/api/performance/stats' &&
        response.request().method() === 'GET'
      )
    })
    await page.getByRole('button', { name: 'Refresh Stats' }).click()
    const stats = await (await statsResponse).json()
    expect(stats.data.admission.oldest_wait_ms).toEqual(expect.any(Number))
    expect(stats.data.admission.oldest_wait_ms).toBeGreaterThanOrEqual(0)
    expect(stats.data.admission.limit).toBe(23)
    const queueLimit = page.locator('dt').filter({ hasText: /^Maximum queue length$/ })
    await expect(queueLimit.locator('xpath=following-sibling::dd')).toHaveText('23')
    const lastWaitValue = page
      .getByText('Last queue wait (ms)', { exact: true })
      .locator('xpath=following-sibling::dd')
    await expect(lastWaitValue).toHaveText(
      new Intl.NumberFormat('en-US').format(
        stats.data.admission.last_wait_ms
      )
    )
    const oldestWaitValue = page
      .getByText('Oldest queued wait (ms)', { exact: true })
      .locator('xpath=following-sibling::dd')
    await expect(oldestWaitValue).toHaveText(
      new Intl.NumberFormat('en-US').format(
        stats.data.admission.oldest_wait_ms
      )
    )
  } finally {
    await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options } })
  }
})
