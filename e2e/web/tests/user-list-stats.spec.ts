import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type UserRecord = { id: number; username: string; group: string; status: number }
type Counts = { total: number; enabled: number; disabled: number; filtered: number }

for (const mobile of [false, true]) {
  test(`user statistics reflect real users and group filters on ${mobile ? 'mobile' : 'desktop'}`, async ({ page }) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)

    const baseline = await apiRequest(page, '/api/user/')
    const before = baseline.counts as Counts
    expect(before).toBeDefined()
    const prefix = `ust-${randomUUID().slice(0, 6)}`
    const created: UserRecord[] = []
    const groupBefore = await apiRequest<{ total: number }>(page, '/api/user/search', {
      params: { keyword: '', group: 'vip' },
    })

    try {
      for (const suffix of ['normal', 'banned', 'other']) {
        const username = `${prefix}-${suffix}`
        await apiRequest(page, '/api/user/', {
          method: 'POST',
          data: { username, password: `E2e-${randomUUID()}!`, role: 1 },
        })
        const result = await apiRequest<{ items: UserRecord[] }>(page, '/api/user/search', {
          params: { keyword: username },
        })
        const user = result.data?.items.find((item) => item.username === username)
        expect(user).toBeDefined()
        if (!user) throw new Error('The created user must be returned by search')
        created.push(user)
        if (suffix !== 'other') {
          await apiRequest(page, '/api/user/', {
            method: 'PUT',
            data: { id: user.id, username, display_name: username, group: 'vip' },
          })
        }
      }

      const banned = created.find((user) => user.username.endsWith('-banned'))
      if (!banned) throw new Error('The disabled-user fixture must exist')
      const verificationRequests: string[] = []
      page.on('request', (request) => {
        if (new URL(request.url()).pathname.startsWith('/api/verify')) verificationRequests.push(request.url())
      })
      await apiRequest(page, '/api/user/manage', {
        method: 'POST',
        data: { id: banned.id, action: 'disable' },
      })
      const stored = await apiRequest<UserRecord>(page, `/api/user/${banned.id}`)
      expect(stored.data?.status).toBe(2)

      const listLoaded = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return url.pathname === '/api/user/' && response.request().method() === 'GET'
      })
      await page.goto('/users')
      await listLoaded
      const filters = page.getByRole('region', { name: 'User filters', exact: true })
      const statistics = filters.getByRole('group', { name: 'User statistics', exact: true })
      const expected = {
        total: before.total + 3,
        enabled: before.enabled + 2,
        disabled: before.disabled + 1,
      }
      await expect(statistics.getByText('Total users', { exact: true }).locator('..')).toHaveText(`Total users${expected.total.toLocaleString('en-US')}`)
      await expect(statistics.getByText('Normal', { exact: true }).locator('..')).toHaveText(`Normal${expected.enabled.toLocaleString('en-US')}`)
      await expect(statistics.getByText('Banned', { exact: true }).locator('..')).toHaveText(`Banned${expected.disabled.toLocaleString('en-US')}`)
      const filteredCount = filters.getByRole('status', { name: 'Filtered users', exact: true })
      await expect(filteredCount).toHaveText(`${expected.total.toLocaleString('en-US')} users`)
      await expect(filters.getByPlaceholder('Filter by username, name or email...')).toBeVisible()
      for (const label of ['Status', 'Role']) {
        await expect(filters.getByRole('button', { name: label, exact: true })).toBeVisible()
      }
      await expect.poll(() =>
        filters.evaluate((element) => element.scrollWidth <= element.clientWidth)
      ).toBe(true)

      await filters.getByRole('button', { name: 'User Group', exact: true }).click()
      await page.getByRole('option', { name: /^vip(?:\s|$)/ }).click()
      if (!groupBefore.data) throw new Error('The group baseline must exist')
      const vipCount = groupBefore.data.total + 2
      await expect(filteredCount).toHaveText(`${vipCount.toLocaleString('en-US')} users`)
      await expect(statistics.getByText('Filtered', { exact: true }).locator('..')).toHaveText(`Filtered${vipCount.toLocaleString('en-US')}`)
      await page.keyboard.press('Escape')
      await filters.getByPlaceholder('Filter by username, name or email...').fill(prefix)
      await expect(filteredCount).toHaveText('2 users')
      await expect(statistics.getByText('Filtered', { exact: true }).locator('..')).toHaveText('Filtered2')
      await expect(statistics.getByText('Total users', { exact: true }).locator('..')).toHaveText(`Total users${expected.total.toLocaleString('en-US')}`)
      await expect(statistics.getByText('Normal', { exact: true }).locator('..')).toHaveText(`Normal${expected.enabled.toLocaleString('en-US')}`)
      await expect(statistics.getByText('Banned', { exact: true }).locator('..')).toHaveText(`Banned${expected.disabled.toLocaleString('en-US')}`)

      await page.reload()
      await expect(page.getByRole('status', { name: 'Filtered users', exact: true })).toHaveText('2 users')
      if (!mobile) {
        const bannedRow = page.getByRole('row').filter({ hasText: banned.username })
        for (const action of ['Enable', 'Disable']) {
          await bannedRow.getByRole('button', { name: 'Open menu', exact: true }).click()
          const saved = page.waitForResponse((response) => new URL(response.url()).pathname === '/api/user/manage' && response.request().method() === 'POST')
          await page.getByRole('menuitem', { name: action, exact: true }).click()
          const response = await saved
          expect(response.status()).toBe(200)
          expect((await response.json()).success).toBe(true)
          await expect(bannedRow.getByText(action === 'Enable' ? 'Enabled' : 'Disabled', { exact: true })).toBeVisible()
        }
      }
      expect(verificationRequests).toEqual([])
      await page.getByRole('button', { name: 'Reset', exact: true }).click()
      await expect(page.getByRole('status', { name: 'Filtered users', exact: true })).toHaveText(`${expected.total.toLocaleString('en-US')} users`)
    } finally {
      for (const user of created) {
        const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST',
          data: {
            scope: 'admin.user.delete',
            context: { user_id: user.id },
            method: 'password',
            password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
          },
        })
        if (!proof.data?.proof_token) throw new Error('User deletion requires a security proof')
        await apiRequest(page, `/api/user/${user.id}`, {
          method: 'DELETE',
          headers: { 'X-Security-Proof': proof.data.proof_token },
        })
      }
    }
  })
}
