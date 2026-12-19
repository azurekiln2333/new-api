import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

const ROOT_PASSWORD = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

type Tier = {
  role: number
  label: string
  visible: string[]
  hidden: string[]
  denied: string[]
}

const TIERS: Tier[] = [
  {
    role: 90,
    label: 'L1 Senior Admin',
    visible: ['Channels', 'Users', 'Roles and Permissions', 'Security audit'],
    hidden: ['System Settings', 'Plugins'],
    denied: ['/system-settings/site'],
  },
  {
    role: 70,
    label: 'L2 Channel Operator',
    // Accounts stays root-only: the route guard and the sidebar both require
    // ROLE.SUPER_ADMIN, so the channel operator never sees it.
    visible: ['Channels', 'Models'],
    hidden: ['Users', 'Roles and Permissions', 'Security audit', 'System Settings', 'Accounts'],
    denied: ['/users', '/roles', '/security-audit', '/accounts'],
  },
  {
    role: 50,
    label: 'L3 Support',
    // users:read also exposes the Roles and Permissions entry, gated by the
    // same capability; the route guard mirrors hasPermission(user_admin, read).
    visible: ['Users', 'Roles and Permissions'],
    hidden: ['Channels', 'Accounts', 'Models', 'Security audit'],
    denied: ['/channels', '/models/routing', '/security-audit'],
  },
  {
    role: 30,
    label: 'L4 Auditor',
    // Auditor reads channels (tierL1L2L4) but cannot manage them.
    visible: ['Security audit', 'Users', 'Roles and Permissions', 'Channels'],
    hidden: ['System Settings', 'Plugins'],
    denied: ['/system-settings/site'],
  },
]

async function createTierUser(
  page: Page,
  role: number,
  username: string,
  password: string
): Promise<number> {
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.create',
      context: { role },
      method: 'password',
      password: ROOT_PASSWORD,
    },
  })
  expect(proof.data?.proof_token).toBeTruthy()
  await apiRequest(page, '/api/user/', {
    method: 'POST',
    headers: { 'X-Security-Proof': proof.data!.proof_token },
    data: { username, password, role },
  })
  const found = await apiRequest<{ items: { id: number; username: string }[] }>(
    page,
    '/api/user/search',
    { params: { keyword: username } }
  )
  const user = found.data?.items.find((item) => item.username === username)
  expect(user).toBeDefined()
  return user!.id
}

async function deleteUser(page: Page, id: number): Promise<void> {
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.delete',
      context: { user_id: id },
      method: 'password',
      password: ROOT_PASSWORD,
    },
  })
  await apiRequest(page, `/api/user/${id}`, {
    method: 'DELETE',
    headers: { 'X-Security-Proof': proof.data!.proof_token },
  })
}

async function expectTierNavigation(page: Page, tier: Tier): Promise<void> {
  const sidebar = page.locator('[data-slot="sidebar"]')
  for (const link of tier.visible) {
    await expect(sidebar.getByRole('link', { name: link, exact: true })).toBeVisible()
  }
  for (const link of tier.hidden) {
    await expect(sidebar.getByRole('link', { name: link, exact: true })).toHaveCount(0)
  }
  for (const path of tier.denied) {
    await page.goto(path)
    await expect(page).toHaveURL(/\/403(?:[/?#]|$)/)
  }
}

test.describe('admin tier navigation and presets', () => {
  test.setTimeout(180_000)

  test('root can inspect the role preset matrix', async ({ page }) => {
    await loginAsRoot(page)
    await page.goto('/roles')
    await expect(page.getByRole('heading', { name: 'Roles and Permissions', exact: true })).toBeVisible()
    await expect(page.getByRole('table')).toBeVisible()
    await expect(page.getByRole('columnheader', { name: /L1/ })).toBeVisible()
    await expect(page.getByRole('columnheader', { name: /L4/ })).toBeVisible()
  })

  for (const tier of TIERS) {
    test(`${tier.label} sees only its permission-driven navigation`, async ({ page, browser }) => {
      await loginAsRoot(page)
      const suffix = randomUUID().slice(0, 8)
      const username = `tier-${tier.role}-${suffix}`
      const password = `E2e-Tier-${randomUUID()}!`
      const userId = await createTierUser(page, tier.role, username, password)
      const context = await browser.newContext({
        baseURL: new URL(page.url()).origin,
        viewport: { width: 1440, height: 1000 },
      })
      try {
        const viewer = await context.newPage()
        await loginAs(viewer, username, password)
        await expectTierNavigation(viewer, tier)
      } finally {
        await context.close()
        await deleteUser(page, userId)
      }
    })
  }
})
