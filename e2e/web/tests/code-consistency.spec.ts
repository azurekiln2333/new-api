import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type CodeKind = 'redemption' | 'invitation'
type CodeRecord = { id: number; key: string; name: string; status: number }
type CodeFixture = { kind: CodeKind; codes: CodeRecord[] }
type Option = { key: string; value: string }

async function createCodeStates(page: Page, suffix: string): Promise<CodeFixture[]> {
  const fixtures: CodeFixture[] = []
  for (const kind of ['redemption', 'invitation'] as const) {
    const created = await apiRequest<string[]>(page, `/api/${kind}/`, {
      method: 'POST',
      params: { operation_id: randomUUID() },
      data: {
        name: `cc-${suffix}`,
        count: 4,
        expired_time: 0,
        ...(kind === 'redemption' ? { quota: 500_000 } : {}),
      },
    })
    expect(created.data).toHaveLength(4)
    const listed = await apiRequest<{ items: CodeRecord[] }>(page, `/api/${kind}/`, {
      params: { p: 1, page_size: 100 },
    })
    const codes = created.data!.map((key) => listed.data!.items.find((code) => code.key === key)!)
    expect(codes.every(Boolean)).toBe(true)
    fixtures.push({ kind, codes })
    for (const [index, state] of ['active', 'disabled', 'used', 'expired'].entries()) {
      const code = codes[index]
      code.name = `cc-${suffix}-${state}`
      await apiRequest(page, `/api/${kind}/`, {
        method: 'PUT',
        data: {
          id: code.id,
          name: code.name,
          expired_time: state === 'expired' ? Math.floor(Date.now() / 1000) + 60 : 0,
          ...(kind === 'redemption' ? { quota: 500_000 } : {}),
        },
      })
      if (state === 'disabled') {
        await apiRequest(page, `/api/${kind}/${kind === 'redemption' ? '?status_only=true' : ''}`, {
          method: 'PUT',
          data: { id: code.id, status: 2 },
        })
      }
    }
  }
  await apiRequest(page, '/api/user/topup', {
    method: 'POST',
    data: { key: fixtures[0].codes[2].key },
  })
  return fixtures
}

async function consumeInvitation(page: Page, code: string, username: string): Promise<number> {
  const settings = await apiRequest<Option[]>(page, '/api/option/')
  const required = {
    RegisterEnabled: 'true',
    PasswordRegisterEnabled: 'true',
    InviteRegisterEnabled: 'true',
    EmailVerificationEnabled: 'false',
  }
  const original = settings.data!.filter((option) => option.key in required)
  expect(original).toHaveLength(4)
  try {
    for (const [key, value] of Object.entries(required)) {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value } })
    }
    await apiRequest(page, '/api/user/register', {
      method: 'POST',
      data: { username, password: 'E2e-Code-Consistency-Passw0rd!', invitation_code: code },
    })
    const users = await apiRequest<{ items: { id: number; username: string }[] }>(page, '/api/user/search', {
      params: { keyword: username },
    })
    const user = users.data!.items.find((entry) => entry.username === username)
    expect(user).toBeDefined()
    return user!.id
  } finally {
    for (const option of original) {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: option })
    }
  }
}

async function deleteFixtureUser(page: Page, userId: number): Promise<void> {
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.delete',
      context: { user_id: userId },
      method: 'password',
      password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
    },
  })
  await apiRequest(page, `/api/user/${userId}`, {
    method: 'DELETE',
    headers: { 'X-Security-Proof': proof.data!.proof_token },
  })
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`code rows and status badges agree at ${width}px in ${theme} theme`, async ({ page }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      await apiRequest(page, '/api/option/payment_compliance', { method: 'POST', data: { confirmed: true } })
      const suffix = randomUUID().slice(0, 6)
      const fixtures = await createCodeStates(page, suffix)
      let userId: number | undefined
      try {
        userId = await consumeInvitation(page, fixtures[1].codes[2].key, `cc-user-${suffix}`)
        await page.addInitScript((selectedTheme) => {
          localStorage.setItem('newapi:theme:v1:mode', selectedTheme)
        }, theme)
        // Advance only the browser's displayed time. No sleeps or database fixture writes.
        await page.clock.setFixedTime(new Date(Date.now() + 120_000))
        const colors: { background: string; badge: string }[][] = []
        for (const fixture of fixtures) {
          await page.goto(`/${fixture.kind}-codes?filter=cc-${suffix}`)
          await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
          const pageColors: { background: string; badge: string }[] = []
          for (const [index, label] of ['Unused', 'Disabled', 'Used', 'Expired'].entries()) {
            const code = fixture.codes[index]
            const row = page.getByRole(width === 375 ? 'group' : 'row', {
              name: `Details #${code.id}: ${code.name}`,
              exact: true,
            })
            await expect(row).toBeVisible()
            const badge = row.locator('[data-slot="status-badge"]').filter({ hasText: new RegExp(`^${label}$`) })
            await expect(badge).toBeVisible()
            pageColors.push({
              background: await row.evaluate((element) => getComputedStyle(element).backgroundColor),
              badge: await badge.evaluate((element) => getComputedStyle(element).color),
            })
            if (index > 0) expect(pageColors[index].background).not.toBe(pageColors[0].background)
          }
          colors.push(pageColors)
          await page.screenshot({ path: testInfo.outputPath(`codes-${fixture.kind}-${width}-${theme}.png`), fullPage: true })
        }
        expect(colors[1]).toEqual(colors[0])
      } finally {
        const failures: unknown[] = []
        for (const fixture of fixtures) {
          try {
            await apiRequest(page, `/api/${fixture.kind}/batch`, { method: 'POST', data: { ids: fixture.codes.map((code) => code.id) } })
          } catch (error) {
            failures.push(error)
          }
        }
        if (userId) {
          try {
            await deleteFixtureUser(page, userId)
          } catch (error) {
            failures.push(error)
          }
        }
        expect(failures).toEqual([])
      }
    })
  }
}
