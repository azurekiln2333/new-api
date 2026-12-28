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
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// Row actions moved from a single dropdown to horizontal icon buttons. Each
// table keeps every original action; these tests pin the layout at desktop
// and mobile widths and guard against horizontal scrolling.

// At 390px the data table swaps to the mobile card list, whose entries have no
// row role, so locate the entry by its text plus a button only that row has.
function tableEntry(
  page: Page,
  text: string,
  mobile: boolean,
  marker: string
) {
  if (mobile) {
    return page
      .locator('div', { hasText: text })
      .filter({ has: page.getByRole('button', { name: marker, exact: true }) })
      .last()
  }
  return page.getByRole('row').filter({ hasText: text }).first()
}

for (const width of [1440, 390]) {
  test(`row icon actions on four tables at ${width}px`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(300_000)
    const mobile = width < 640
    await loginAsRoot(page)
    await page.setViewportSize({ width, height: 1000 })
    const suffix = randomUUID().slice(0, 8)
    const noHorizontalScroll = async () => {
      await expect
        .poll(() =>
          page.evaluate(
            () => document.documentElement.scrollWidth <= window.innerWidth
          )
        )
        .toBe(true)
    }

    // 1) Models -> Vendors: edit and delete icons inline, no menu.
    const vendorName = `icon-vendor-${suffix}`
    const vendor = await apiRequest<{ id: number }>(page, '/api/vendors/', {
      method: 'POST',
      data: { name: vendorName, description: 'row icon fixture' },
    })
    await page.goto('/models/vendors')
    await page
      .getByPlaceholder('Search vendor names or descriptions')
      .fill(vendorName)
    const vendorRow = tableEntry(page, vendorName, mobile, 'Edit')
    await expect(vendorRow).toHaveCount(1)
    await expect(
      vendorRow.getByRole('button', { name: 'Edit', exact: true })
    ).toBeVisible()
    await expect(
      vendorRow.getByRole('button', { name: 'Delete', exact: true })
    ).toBeVisible()
    await expect(
      vendorRow.getByRole('button', { name: 'Open menu', exact: true })
    ).toHaveCount(0)
    await noHorizontalScroll()
    await testInfo.attach(`vendors-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })

    // 2) Security -> Access tokens: edit, records and revoke icons inline.
    await apiRequest(page, '/api/user/access_tokens', {
      method: 'POST',
      data: { name: `icon-token-${suffix}`, scopes: ['tokens:read'] },
    })
    await page.goto('/security')
    const tokenRow = page
      .locator('div.py-3')
      .filter({ hasText: `icon-token-${suffix}` })
      .first()
    await expect(
      tokenRow.getByRole('button', { name: 'Edit', exact: true })
    ).toBeVisible()
    await expect(
      tokenRow.getByRole('button', { name: 'Access records', exact: true })
    ).toBeVisible()
    await expect(
      tokenRow.getByRole('button', { name: 'Revoke', exact: true })
    ).toBeVisible()
    await noHorizontalScroll()
    await testInfo.attach(`access-tokens-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })

    // 3) Users: edit and status toggle inline, the rest stays in the menu.
    const userName = `icon-user-${suffix}`
    const createdUser = await apiRequest<{ id: number }>(page, '/api/user/', {
      method: 'POST',
      data: {
        username: userName,
        password: 'Fixture-Password-123!',
        display_name: userName,
      },
    })
    const userId = createdUser.data?.id
    await page.goto('/users')
    await page
      .getByPlaceholder('Filter by username, name or email...')
      .fill(userName)
    const userRow = tableEntry(page, userName, mobile, 'Edit')
    await expect(userRow).toHaveCount(1)
    await expect(
      userRow.getByRole('button', { name: 'Edit', exact: true })
    ).toBeVisible()
    await expect(
      userRow.getByRole('button', { name: 'Disable', exact: true })
    ).toBeVisible()
    await userRow
      .getByRole('button', { name: 'Open menu', exact: true })
      .click()
    await expect(
      page.getByRole('menuitem', { name: 'Promote', exact: true })
    ).toBeVisible()
    await page.keyboard.press('Escape')
    await noHorizontalScroll()
    await testInfo.attach(`users-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })

    // 4) Channels in tag mode: edit tag and batch edit inline, enable/disable
    // all in the menu.
    const tag = `icon-tag-${suffix}`
    const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'single',
        channel: {
          name: `icon-channel-${suffix}`,
          type: 1,
          key: 'fictional-row-icon-fixture',
          models: 'gpt-4o-mini',
          group: 'default',
          status: 1,
          tag,
        },
      },
    })
    const channelId = channel.data?.ids[0]
    await page.addInitScript(() => {
      localStorage.setItem('enable-tag-mode', 'true')
      localStorage.setItem('channels:view-mode', 'table')
      localStorage.setItem('channel-status-filter', 'all')
    })
    await page.goto(`/channels/?filter=${tag}`)
    const tagRow = tableEntry(page, tag, mobile, 'Edit Tag')
    await expect(tagRow).toBeVisible()
    await expect(
      tagRow.getByRole('button', { name: 'Edit Tag', exact: true })
    ).toBeVisible()
    await expect(
      tagRow.getByRole('button', { name: 'Batch Edit', exact: true })
    ).toBeVisible()
    await tagRow.getByRole('button', { name: 'Open menu', exact: true }).click()
    await expect(
      page.getByRole('menuitem', { name: 'Enable All', exact: true })
    ).toBeVisible()
    await expect(
      page.getByRole('menuitem', { name: 'Disable All', exact: true })
    ).toBeVisible()
    await page.keyboard.press('Escape')
    await noHorizontalScroll()
    await testInfo.attach(`channel-tags-${width}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })

    // Cleanup fixtures.
    if (userId)
      await apiRequest(page, `/api/user/${userId}/`, { method: 'DELETE' })
    if (channelId)
      await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
    if (vendor.data?.id)
      await apiRequest(page, `/api/vendors/${vendor.data.id}`, {
        method: 'DELETE',
      })
  })
}
