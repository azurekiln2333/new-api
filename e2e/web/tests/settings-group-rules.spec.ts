import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type PricingRow = { level: string; name: string; description: string }

const managedKeys = [
  'GroupRatio',
  'UserUsableGroups',
  'TopupGroupRatio',
  'GroupDescriptions',
  'GroupLevels',
  'group_ratio_setting.group_special_usable_group',
]

test('special usable group rules stay separate while group levels and permission preview remain available', async ({
  page,
}) => {
  test.setTimeout(240_000)
  await loginAsRoot(page)
  const response = await apiRequest<SystemOption[]>(page, '/api/option/')
  const original = response.data?.filter((option) =>
    managedKeys.includes(option.key)
  )
  if (!original || original.length !== managedKeys.length)
    throw new Error('Group settings options are missing')

  const special = { vip: { '+:default': 'Configured access' } }
  const seeded: Record<string, string> = {
    GroupRatio: '{"default":1,"vip":0.8}',
    UserUsableGroups: '{"default":"Standard access","vip":"Premium access"}',
    TopupGroupRatio: '{}',
    GroupDescriptions: '{}',
    GroupLevels: '{"default":0,"vip":1}',
    'group_ratio_setting.group_special_usable_group': JSON.stringify(special),
  }
  const seed = () =>
    apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: Object.entries(seeded).map(([key, value]) => ({ key, value })),
      },
    })
  // The table keeps its group name in an input, so rows are read from the DOM
  // instead of relying on an accessible name that repeats per row.
  const readRows = () =>
    page.$$eval('table[aria-label="Pricing groups"] tbody tr', (rows) =>
      rows.map((row) => ({
        level: row.querySelector('td')?.textContent?.trim() ?? '',
        name:
          row.querySelector<HTMLInputElement>('input[aria-label="Group name"]')
            ?.value ?? '',
        description:
          row.querySelector<HTMLInputElement>(
            'input[aria-label="Group description"]'
          )?.value ?? '',
      }))
    ) as Promise<PricingRow[]>
  const rowOf = async (group: string) => {
    const rows = await readRows()
    const index = rows.findIndex((row) => row.name === group)
    if (index < 0) throw new Error(`Group row not found: ${group}`)
    return { index, rows, locator: page.locator('tbody tr').nth(index) }
  }

  try {
    await seed()

    for (const width of [1440, 375]) {
      await page.setViewportSize({ width, height: 900 })
      for (const theme of ['light', 'dark']) {
        await page.goto('/system-settings/billing/group-pricing')
        await expect(
          page.getByRole('heading', { name: 'Group Pricing', exact: true })
        ).toBeVisible()
        await page.evaluate((value) => {
          document.documentElement.classList.remove('light', 'dark')
          document.documentElement.classList.add(value)
        }, theme)
        const pricing = page.getByRole('tab', {
          name: 'Pricing groups',
          exact: true,
        })
        const rules = page.getByRole('tab', {
          name: 'Special usable group rules',
          exact: true,
        })
        await rules.click()
        await expect(
          page.getByRole('button', {
            name: 'Preview visible groups',
            exact: true,
          })
        ).toBeHidden()
        const ruleDescription = page.getByRole('textbox', {
          name: 'Description',
          exact: true,
        })
        await ruleDescription.fill('Unsaved rule description')
        await pricing.click()

        const vip = await rowOf('vip')
        expect(vip.rows.map((row) => row.name)).toEqual(['default', 'vip'])
        expect(vip.rows.map((row) => row.level)).toEqual(['1', '2'])
        expect(vip.rows[1].description).toBe('Premium access')
        await expect(vip.locator.getByRole('checkbox')).toBeChecked()

        await vip.locator.getByRole('button', { name: 'Move vip up' }).click()
        const moved = await readRows()
        expect(moved.map((row) => row.name)).toEqual(['vip', 'default'])
        expect(moved.map((row) => row.level)).toEqual(['1', '2'])

        await page
          .getByRole('combobox', {
            name: 'Select user group to preview',
            exact: true,
          })
          .click()
        await page.getByRole('option', { name: 'vip', exact: true }).click()
        const previewResponse = page.waitForResponse(
          (result) =>
            new URL(result.url()).pathname === '/api/group/preview' &&
            result.request().method() === 'POST'
        )
        await page
          .getByRole('button', { name: 'Preview visible groups', exact: true })
          .click()
        const preview = await previewResponse
        expect(preview.ok()).toBe(true)
        const previewBody = (await preview.json()) as {
          success: boolean
          data: string[]
        }
        expect(previewBody.success).toBe(true)
        expect([...previewBody.data].sort()).toEqual(['default', 'vip'])

        await rules.click()
        await expect(ruleDescription).toHaveValue('Unsaved rule description')
        await ruleDescription.fill('Configured access')
        await expect(page.locator('html')).toHaveClass(
          new RegExp(`(?:^|\\s)${theme}(?:\\s|$)`)
        )
        await page.screenshot({
          path: test.info().outputPath(
            `special-group-rules-${width}-${theme}.png`
          ),
          animations: 'disabled',
        })
        await expect
          .poll(() =>
            page.evaluate(
              () => document.documentElement.scrollWidth <= innerWidth
            )
          )
          .toBe(true)

        await seed()
      }
    }

    // Save the visual draft, then read the options back from the server and
    // from a freshly loaded page: the persistence assertion cannot pass on
    // client state alone.
    await page.setViewportSize({ width: 1440, height: 900 })
    await page.goto('/system-settings/billing/group-pricing')
    const vip = await rowOf('vip')
    expect(vip.rows.map((row) => row.name)).toEqual(['default', 'vip'])
    await vip.locator.getByRole('button', { name: 'Move vip up' }).click()
    const reordered = await rowOf('vip')
    expect(reordered.rows.map((row) => row.name)).toEqual(['vip', 'default'])
    await reordered.locator
      .getByRole('textbox', { name: 'Group description' })
      .fill('Members only')

    const saveResponse = page.waitForResponse(
      (result) =>
        new URL(result.url()).pathname === '/api/option/batch' &&
        result.request().method() === 'PUT'
    )
    await page
      .getByRole('button', { name: 'Save group settings', exact: true })
      .click()
    const saved = await saveResponse
    expect(saved.ok()).toBe(true)

    const persisted = await apiRequest<SystemOption[]>(page, '/api/option/')
    const valueOf = (key: string) =>
      persisted.data?.find((option) => option.key === key)?.value ?? 'null'
    expect(JSON.parse(valueOf('GroupLevels'))).toEqual({ vip: 1, default: 2 })
    expect(JSON.parse(valueOf('GroupDescriptions'))).toEqual({
      vip: 'Members only',
    })
    expect(JSON.parse(valueOf('UserUsableGroups'))).toEqual({
      default: 'Standard access',
      vip: 'Premium access',
    })
    expect(
      JSON.parse(valueOf('group_ratio_setting.group_special_usable_group'))
    ).toEqual(special)

    await page.reload()
    const reloaded = await readRows()
    expect(reloaded.map((row) => row.name)).toEqual(['vip', 'default'])
    expect(reloaded.map((row) => row.level)).toEqual(['1', '2'])
    expect(reloaded[0].description).toBe('Members only')
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: original },
    })
  }
})
