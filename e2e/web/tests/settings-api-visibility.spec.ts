import { expect, test } from '@playwright/test'
import type { APIRequestContext, Locator, Page } from '@playwright/test'

import { apiRequest, type ApiEnvelope } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SavedOption = { key: string; value: string }

const addressesKey = 'console_setting.api_info'
const enabledKey = 'console_setting.api_info_enabled'
const primary = {
  id: 701,
  url: 'https://e2e-primary.example.com',
  route: 'E2E primary',
  description: 'Preserve the original address',
  color: 'blue',
}
const boundPrimary = { ...primary, node_name: 'e2e-unavailable-node' }
const secondary = {
  id: 702,
  url: 'https://e2e-secondary.example.com',
  route: 'E2E secondary',
  description: 'Preserve the second address',
  color: 'green',
}

async function readAddressOptions(page: Page) {
  const { data } = await apiRequest<SavedOption[]>(page, '/api/option/')
  return [addressesKey, enabledKey].map((key) => {
    const option = data?.find((entry) => entry.key === key)
    if (!option) throw new Error(`Missing API address option: ${key}`)
    return option
  })
}

async function expectSavedVisibility(
  page: Page,
  request: APIRequestContext,
  hidden: boolean
) {
  const [addresses] = await readAddressOptions(page)
  expect(JSON.parse(addresses.value)).toEqual([
    { ...boundPrimary, hidden },
    secondary,
  ])

  // The isolated request fixture has no browser login or administrative headers.
  const response = await request.get('/api/status')
  try {
    expect(response.ok()).toBe(true)
    const status: ApiEnvelope<{ api_info_enabled: boolean; api_info: unknown }> =
      await response.json()
    expect(status.success).toBe(true)
    expect(status.data?.api_info_enabled).toBe(true)
    expect(status.data?.api_info).toEqual(
      hidden ? [secondary] : [primary, secondary]
    )
  } finally {
    await response.dispose()
  }
}

async function expectShortcutFields(dialog: Locator, url: string, shown: boolean) {
  const visibility = dialog.getByRole('switch', {
    name: 'Show / Hide',
    exact: true,
  })
  await expect(visibility).toBeChecked({ checked: shown })
  await expect(
    dialog.getByRole('textbox', { name: 'API URL', exact: true })
  ).toHaveValue(url)
  const labels = dialog.locator('form label')
  await expect(labels.nth(0)).toHaveText('Show / Hide')
  await expect(labels.nth(1)).toHaveText('API URL')
  for (const text of [
    'Visual indicator color for the API card',
    'Bind this API domain to a system instance. One instance can serve multiple domains.',
  ]) {
    await expect(dialog.getByText(text, { exact: true })).toHaveCount(0)
  }
  return visibility
}

test('API addresses save row visibility immediately but keep dialog changes in draft until Save Settings', async ({
  page,
  request,
}, testInfo) => {
  test.setTimeout(180_000)
  await page.addInitScript(() => {
    localStorage.setItem('newapi:theme:v1:mode', 'system')
  })
  await loginAsRoot(page)
  const original = await readAddressOptions(page)
  const row = page.getByRole('row').filter({ hasText: primary.url })
  const settings = page.locator('section').filter({ has: row })
  const actions = row.getByRole('cell').filter({
    has: page.getByRole('button', { name: 'Edit', exact: true }),
  })
  const hide = actions.getByRole('button', { name: 'Hide', exact: true })
  const show = actions.getByRole('button', { name: 'Show', exact: true })
  const edit = actions.getByRole('button', { name: 'Edit', exact: true })
  const hiddenBadge = row.getByText('Hidden', { exact: true })
  const save = settings.getByRole('button', { name: 'Save Settings', exact: true })
  const dialogs = page.getByRole('alertdialog').or(page.getByRole('dialog'))
  const editor = page.getByRole('dialog', { name: 'Edit API Shortcut', exact: true })
  const addDialog = page.getByRole('dialog', { name: 'Add API Shortcut', exact: true })

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: [
          { key: addressesKey, value: JSON.stringify([boundPrimary, secondary]) },
          { key: enabledKey, value: true },
        ],
      },
    })

    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 900 })
      for (const theme of ['light', 'dark'] as const) {
        await test.step(`${width}px ${theme}: Hide and Show without confirmation`, async () => {
          await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
          await page.goto('/system-settings/content/api-info')
          await expect(hide).toBeEnabled()
          await expect(page.locator('html')).toContainClass(theme)
          if (width === 1440) {
            await hide.press('Enter')
          } else {
            await hide.click()
          }
          await expect(dialogs).toHaveCount(0)
          await expect(show).toBeEnabled()
          await expect(hiddenBadge).toBeVisible()
          await expect(save).toBeDisabled()
          await expectSavedVisibility(page, request, true)

          await page.reload()
          await expect(hiddenBadge).toBeVisible()
          await expect(page.locator('html')).toContainClass(theme)
          await actions.scrollIntoViewIfNeeded()
          await expect(show).toBeInViewport()
          await expect(edit).toBeInViewport()
          await page.screenshot({
            path: testInfo.outputPath(`api-address-row-${width}-${theme}.png`),
            animations: 'disabled',
          })
          await edit.click()
          await expectShortcutFields(editor, primary.url, false)
          await expect(
            editor.getByRole('combobox', { name: 'Instance', exact: true })
          ).toContainText(boundPrimary.node_name)
          await editor.screenshot({
            path: testInfo.outputPath(`api-address-visibility-${width}-${theme}.png`),
            animations: 'disabled',
          })
          await editor.getByRole('button', { name: 'Cancel', exact: true }).click()
          await expect(editor).toHaveCount(0)

          await page.goto('/keys')
          await page.getByRole('button', { name: 'API Addresses', exact: true }).click()
          await expect(page.getByText(primary.url, { exact: true })).toHaveCount(0)
          await expect(page.getByText(secondary.url, { exact: true })).toBeVisible()
          await page.goto('/system-settings/content/api-info')
          await expect(hiddenBadge).toBeVisible()

          // Add must reset the hidden address's switch back to shown.
          await settings.getByRole('button', { name: 'Add API', exact: true }).click()
          await expectShortcutFields(addDialog, '', true)
          await addDialog.getByRole('button', { name: 'Cancel', exact: true }).click()
          await expect(addDialog).toHaveCount(0)
          await expect(save).toBeDisabled()

          await show.click()
          await expect(dialogs).toHaveCount(0)
          await expect(hide).toBeEnabled()
          await expect(hiddenBadge).toHaveCount(0)
          await expect(save).toBeDisabled()
          await expectSavedVisibility(page, request, false)
          await page.reload()
          await expect(hiddenBadge).toHaveCount(0)
          await expect(page.locator('html')).toContainClass(theme)
          await expectSavedVisibility(page, request, false)

          await page.goto('/keys')
          await page.getByRole('button', { name: 'API Addresses', exact: true }).click()
          await expect(page.getByText(primary.url, { exact: true })).toBeVisible()
          await expect(page.getByText(secondary.url, { exact: true })).toBeVisible()
          await page.goto('/system-settings/content/api-info')
          await expect(hiddenBadge).toHaveCount(0)
          await expect
            .poll(() => page.evaluate(() => document.documentElement.scrollWidth <= innerWidth))
            .toBe(true)
        })
      }
    }

    await test.step('Update changes the draft; Save Settings publishes it', async () => {
      await edit.click()
      const visibility = await expectShortcutFields(editor, primary.url, true)
      await visibility.click()
      await expect(visibility).not.toBeChecked()
      await editor.getByRole('button', { name: 'Update', exact: true }).click()
      await expect(editor).toHaveCount(0)
      await expect(hiddenBadge).toBeVisible()
      await expect(save).toBeEnabled()
      await expectSavedVisibility(page, request, false)

      await save.click()
      await expect(save).toBeDisabled()
      await expect(show).toBeEnabled()
      await expectSavedVisibility(page, request, true)
    })
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: original },
    })
    expect(await readAddressOptions(page)).toEqual(original)
  }
})
