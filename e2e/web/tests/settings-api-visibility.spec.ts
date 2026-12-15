import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SavedOption = { key: string; value: string }
type ApiEntry = {
  id: number
  url: string
  route: string
  description: string
  color: string
  node_name?: string
  hidden?: boolean
}

test('API address visibility saves from the row without confirmation and its dialog keeps Show / Hide first', async ({ page }) => {
  test.setTimeout(180_000)
  await loginAsRoot(page)
  const response = await apiRequest<SavedOption[]>(page, '/api/option/')
  const original = response.data?.filter((option) =>
    ['console_setting.api_info', 'console_setting.api_info_enabled'].includes(option.key)
  )
  if (!original || original.length !== 2) throw new Error('API address options are missing')
  const entries: ApiEntry[] = [
    {
      id: 701,
      url: 'https://e2e-primary.example.com',
      route: 'E2E primary',
      description: 'Preserve the original address',
      color: 'blue',
      node_name: 'e2e-unavailable-node',
    },
    {
      id: 702,
      url: 'https://e2e-secondary.example.com',
      route: 'E2E secondary',
      description: 'Preserve the second address',
      color: 'green',
    },
  ]

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [
        { key: 'console_setting.api_info', value: JSON.stringify(entries) },
        { key: 'console_setting.api_info_enabled', value: true },
      ] },
    })
    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 900 })
      for (const theme of ['light', 'dark']) {
        await page.goto('/system-settings/content/api-info')
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        const row = page.getByRole('row').filter({ hasText: entries[0].url })
        await expect(row).toBeVisible()
        const hide = row.getByRole('button', { name: 'Hide', exact: true })
        await hide.focus()
        await page.keyboard.press('Enter')
        await expect(page.getByRole('alertdialog')).toHaveCount(0)
        await expect(page.getByRole('dialog')).toHaveCount(0)
        await expect(row.getByRole('button', { name: 'Show', exact: true })).toBeEnabled()
        await expect(row.getByText('Hidden', { exact: true })).toBeVisible()
        await expect.poll(async () => {
          const options = await apiRequest<SavedOption[]>(page, '/api/option/')
          return JSON.parse(options.data?.find((option) => option.key === 'console_setting.api_info')?.value ?? 'null')
        }).toEqual([{ ...entries[0], hidden: true }, entries[1]])
        const publicStatus = await page.request.get('/api/status')
        expect(publicStatus.ok()).toBe(true)
        const status = await publicStatus.json() as { data: { api_info: ApiEntry[] } }
        expect(status.data.api_info.map((entry) => entry.id)).toEqual([702])
        await publicStatus.dispose()
        await page.reload()
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await row.getByRole('button', { name: 'Show', exact: true }).click()
        await expect(row.getByRole('button', { name: 'Hide', exact: true })).toBeEnabled()
        await expect(row.getByText('Hidden', { exact: true })).toHaveCount(0)
        await expect(page.getByRole('button', { name: 'Save Settings', exact: true })).toBeDisabled()

        await row.getByRole('button', { name: 'Edit', exact: true }).click()
        const dialog = page.getByRole('dialog', { name: 'Edit API Shortcut', exact: true })
        const visibility = dialog.getByRole('switch', { name: 'Show / Hide', exact: true })
        await expect(visibility).toBeChecked()
        const fieldOrder = await dialog.locator('label').allTextContents()
        expect(fieldOrder.slice(0, 2)).toEqual(['Show / Hide', 'API URL'])
        await expect(dialog.getByText('Visual indicator color for the API card', { exact: true })).toHaveCount(0)
        await expect(dialog.getByText('Bind this API domain to a system instance. One instance can serve multiple domains.', { exact: true })).toHaveCount(0)
        await expect(dialog.getByRole('textbox', { name: 'API URL', exact: true })).toHaveValue(entries[0].url)
        await expect(dialog.getByRole('combobox', { name: 'Instance', exact: true })).toContainText(entries[0].node_name!)
        await expect(page.locator('html')).toHaveClass(new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`))
        await dialog.screenshot({ path: test.info().outputPath(`api-address-visibility-${width}-${theme}.png`), animations: 'disabled' })
        await dialog.getByRole('button', { name: 'Cancel', exact: true }).click()
        await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth)).toBe(true)
      }
    }
  } finally {
    await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: original } })
  }
})
