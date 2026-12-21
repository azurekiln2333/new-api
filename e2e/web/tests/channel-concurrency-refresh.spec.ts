import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { BrowserContext, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

type RefreshSummary = { expired_owners: number; retired_boot_owners: number }
type User = { id: number; username: string }

async function findUser(page: Page, username: string) {
  const result = await apiRequest<{ items: User[] }>(page, '/api/user/search', {
    params: { keyword: username },
  })
  return result.data?.items.find((user) => user.username === username)
}

async function deleteUser(page: Page, userId: number) {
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

test('the toolbar refresh reconciles through the shared service and reloads visible rows, details and Keys', async ({ page }) => {
  await loginAsRoot(page)
  const prefix = `concurrency-refresh-${randomUUID().slice(0, 8)}`
  let channelId = 0
  try {
    const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
      method: 'POST',
      data: {
        mode: 'multi_to_single',
        multi_key_mode: 'random',
        channel: {
          name: prefix, type: 1, key: 'refresh-key-one\nrefresh-key-two',
          models: 'gpt-4o', group: 'default', status: 1,
        },
      },
    })
    channelId = created.data?.ids[0] ?? 0
    expect(channelId).toBeGreaterThan(0)
    await page.evaluate(() => {
      localStorage.setItem('channels:view-mode', 'table')
      localStorage.setItem('channel-status-filter', 'all')
      localStorage.setItem('enable-tag-mode', 'false')
    })
    await page.goto(`/channels/?filter=${prefix}`)
    const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
    await expect(row).toBeVisible()

    const refreshes: string[] = []
    const refreshFinished: Promise<void>[] = []
    page.on('request', (request) => {
      if (request.method() === 'POST' && new URL(request.url()).pathname === '/api/channel/concurrency/refresh') {
        refreshes.push(request.postData() ?? '')
      }
    })
    page.on('response', (response) => {
      if (response.request().method() === 'POST' && new URL(response.url()).pathname === '/api/channel/concurrency/refresh') {
        refreshFinished.push(response.finished().then(() => undefined))
      }
    })

    await row.getByRole('button', { name: prefix, exact: true }).click()
    const details = page.getByRole('dialog', { name: prefix, exact: true })
    const detailsRefresh = details.getByRole('button', { name: 'Refresh concurrency', exact: true })
    await expect(detailsRefresh).toBeVisible()
    await expect(details.getByRole('region', { name: 'Concurrency', exact: true })).toBeVisible()

    const refreshResponse = page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/channel/concurrency/refresh' &&
      response.request().method() === 'POST'
    )
    const reread = page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/channel/concurrency' &&
      response.request().method() === 'GET' &&
      (new URL(response.url()).searchParams.get('ids') ?? '').split(',').includes(String(channelId))
    )
    await detailsRefresh.dblclick()
    const answered = await refreshResponse
    expect(answered.ok()).toBe(true)
    const body = await answered.json() as { success: boolean; data?: RefreshSummary }
    expect(body.success).toBe(true)
    expect(Object.keys(body.data ?? {}).sort()).toEqual(['expired_owners', 'retired_boot_owners'])
    expect(typeof body.data?.expired_owners).toBe('number')
    expect(typeof body.data?.retired_boot_owners).toBe('number')
    const refreshed = await reread
    expect(refreshed.ok()).toBe(true)
    expect(refreshes).toHaveLength(1)
    expect(refreshes[0]).toBe('{}')
    await expect(page.getByText('Concurrency refreshed', { exact: true })).toBeVisible()
    await expect(detailsRefresh).toBeEnabled()
    await Promise.all(refreshFinished)
    await page.keyboard.press('Escape')
    await expect(details).toHaveCount(0)

    await page.goto('/channels/?filter=' + prefix)
    await expect(row).toBeVisible()
    await row.getByRole('button', { name: 'Open menu', exact: true }).click()
    await page.getByRole('menuitem', { name: 'Manage Keys', exact: true }).click()
    const manager = page.getByRole('dialog', { name: /Multi-Key Management/ })
    await expect(manager).toBeVisible()
    const managerRefresh = manager.getByRole('button', { name: 'Refresh', exact: true })
    await expect(managerRefresh).toBeVisible()
    await expect(
      manager.getByRole('button', { name: 'Refresh concurrency', exact: true })
    ).toHaveCount(0)
    const keyStatus = page.waitForResponse((response) =>
      new URL(response.url()).pathname === '/api/channel/multi_key/manage' &&
      response.request().method() === 'POST' &&
      (response.request().postDataJSON() as { action?: string }).action === 'get_key_status'
    )
    await managerRefresh.click()
    const status = await keyStatus
    expect(status.ok()).toBe(true)
    expect((await status.json() as { success: boolean }).success).toBe(true)
    await expect(page.getByText('Concurrency refreshed', { exact: true })).toBeVisible()
    await expect(managerRefresh).toBeEnabled()
  } finally {
    if (channelId > 0) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
  }
})

test('anonymous, ordinary-user, and read-only administrator refresh access is denied', async ({ page, browser }) => {
  await page.goto('/sign-in')
  const anonymous = await page.request.post('/api/channel/concurrency/refresh', { data: {} })
  expect(anonymous.status()).toBe(401)
  await anonymous.dispose()

  await loginAsRoot(page)
  const suffix = randomUUID().slice(0, 8)
  const password = 'Concurrency-Refresh-Passw0rd!'
  // User.Username and User.DisplayName are both validated as max=20, so the
  // fixture names stay inside that bound. The suffix is 8 chars; the prefixes
  // below total 11 and 12 characters.
  const usernames = [`ru-${suffix}`, `ra-${suffix}`]
  const createdUsernames: string[] = []
  const contexts: BrowserContext[] = []
  try {
    createdUsernames.push(usernames[0])
    await apiRequest(page, '/api/user/', {
      method: 'POST',
      data: { username: usernames[0], password, display_name: usernames[0], role: 1 },
    })
    const ordinary = await findUser(page, usernames[0])
    expect(ordinary).toBeDefined()

    const createAdminProof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
      method: 'POST',
      data: {
        scope: 'admin.user.create',
        context: { role: 10 },
        method: 'password',
        password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
      },
    })
    createdUsernames.push(usernames[1])
    await apiRequest(page, '/api/user/', {
      method: 'POST',
      headers: { 'X-Security-Proof': createAdminProof.data!.proof_token },
      data: {
        username: usernames[1],
        password,
        display_name: usernames[1],
        role: 10,
        admin_permissions: { channel: { read: true, operate: false } },
      },
    })
    const readonlyAdmin = await findUser(page, usernames[1])
    expect(readonlyAdmin).toBeDefined()

    for (const [index, role] of [[0, 'ordinary'], [1, 'read-only administrator']] as const) {
      const context = await browser.newContext({ baseURL: new URL(page.url()).origin })
      contexts.push(context)
      const viewer = await context.newPage()
      await loginAs(viewer, usernames[index], password)
      await viewer.goto('/channels')

      if (role === 'ordinary') {
        await expect(viewer).toHaveURL(/\/403(?:[/?#]|$)/)
        await expect(viewer.getByRole('button', { name: 'Refresh concurrency', exact: true })).toHaveCount(0)
      } else {
        await expect(viewer).toHaveURL(/\/channels(?:[/?#]|$)/)
        const button = viewer.getByRole('button', { name: 'Refresh concurrency', exact: true })
        await expect(button).toBeVisible()
        await expect(button).toBeDisabled()
      }

      const denied = await viewer.request.post('/api/channel/concurrency/refresh', {
        data: {},
        headers: {
          ...(await sessionHeaders(viewer)),
          Origin: new URL(viewer.url()).origin,
        },
      })
      expect(denied.status(), `${role} must be rejected using its real browser session`).toBe(403)
      const responseBody = await denied.json() as { success?: boolean }
      expect(responseBody.success).not.toBe(true)
      await denied.dispose()
    }
  } finally {
    for (const context of contexts) await context.close()
    for (const username of createdUsernames) {
      const user = await findUser(page, username)
      if (user) await deleteUser(page, user.id)
    }
  }
})
