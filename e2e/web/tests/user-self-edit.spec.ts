import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

const ROOT_PASSWORD = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

type SelfInfo = {
  id: number
  username: string
  display_name: string
  group: string
  remark?: string
  role: number
}

// The desktop list renders table rows; the mobile list renders card entries
// without a row role, so locate the entry by its username text instead.
function ownEntry(page: Page, username: string, mobile: boolean) {
  if (mobile) {
    return page
      .locator('div', { hasText: username })
      .filter({ has: page.getByRole('button', { name: 'Edit', exact: true }) })
      .last()
  }
  return page.getByRole('row').filter({ hasText: username }).first()
}

for (const mobile of [false, true]) {
  test(`administrator edits their own row from the user list on ${mobile ? 'mobile' : 'desktop'}`, async ({
    page,
  }, testInfo) => {
    if (mobile) await page.setViewportSize({ width: 390, height: 844 })
    await loginAsRoot(page)

    const self = await apiRequest<SelfInfo>(page, '/api/user/self')
    const selfId = self.data?.id
    const selfUsername = self.data?.username
    expect(selfId).toBeGreaterThan(0)
    const originalDisplayName = self.data?.display_name ?? ''
    const originalGroup = self.data?.group ?? ''
    const originalRemark = self.data?.remark ?? ''
    const renamed = `Root ${randomUUID().slice(0, 6)}`

    try {
      await page.goto('/users')
      await expect(
        page.getByRole('heading', { name: 'Users', exact: true })
      ).toBeVisible()
      // Filter the list down to the operator's own row.
      await page
        .getByPlaceholder('Filter by username, name or email...')
        .fill(selfUsername!)
      const selfRow = ownEntry(page, selfUsername!, mobile)
      await expect(selfRow).toBeVisible()

      // Root's own row exposes both the edit entry and the action menu; the
      // destructive entries stay disabled. Disable is an inline icon button
      // (blocked because the root user cannot disable itself); the destructive
      // menu entries stay disabled.
      await expect(
        selfRow.getByRole('button', { name: 'Edit', exact: true })
      ).toBeVisible()
      await expect(
        selfRow.getByRole('button', { name: 'Disable', exact: true })
      ).toHaveAttribute('aria-disabled', 'true')
      await selfRow
        .getByRole('button', { name: 'Open menu', exact: true })
        .click()
      const menu = page.getByRole('menu')
      await expect(
        menu.getByRole('menuitem', { name: 'Manage Bindings', exact: true })
      ).toBeVisible()
      await expect(
        menu.getByRole('menuitem', { name: 'Delete', exact: true })
      ).toHaveAttribute('aria-disabled', 'true')
      await expect(
        menu.getByRole('menuitem', { name: 'Demote', exact: true })
      ).toHaveCount(0)
      await page.keyboard.press('Escape')

      await selfRow.getByRole('button', { name: 'Edit', exact: true }).click()
      const drawer = page.getByRole('dialog')
      await expect(
        drawer.getByRole('heading', { name: 'Update User', exact: true })
      ).toBeVisible()
      await expect(drawer.getByLabel('Username', { exact: true })).toHaveValue(
        selfUsername!
      )

      // Root keeps group, quota and rate limit on its own row; the password
      // stays with the security settings flow.
      await expect(
        drawer.getByRole('combobox', { name: 'Group', exact: true })
      ).toBeEnabled()
      await expect(
        drawer.getByText(
          'Changing your own group signs you out on every device',
          { exact: true }
        )
      ).toBeVisible()
      await expect(
        drawer.getByLabel('Password', { exact: true })
      ).toBeDisabled()
      await page.screenshot({
        path: `test-results/user-self-edit-root-drawer-${mobile ? '390' : '1440'}.png`,
        fullPage: true,
      })
      await testInfo.attach(
        `root-self-edit-drawer-${mobile ? '390' : '1440'}`,
        {
          path: `test-results/user-self-edit-root-drawer-${mobile ? '390' : '1440'}.png`,
          contentType: 'image/png',
        }
      )

      // A routine profile edit saves without step-up verification.
      await drawer.getByLabel('Display Name', { exact: true }).fill(renamed)
      const saved = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/user/' &&
          response.request().method() === 'PUT'
      )
      await drawer
        .getByRole('button', { name: 'Save changes', exact: true })
        .click()
      expect((await saved).status()).toBe(200)
      await expect(ownEntry(page, selfUsername!, mobile)).toContainText(renamed)

      // The server rejects a self password reset through this endpoint.
      const passwordForgery = await page.request.fetch(
        new URL('/api/user/', page.url()).toString(),
        {
          method: 'PUT',
          data: {
            id: selfId,
            username: selfUsername,
            display_name: renamed,
            password: 'Forged-Pass-123!',
          },
          headers: {
            ...(await sessionHeaders(page)),
            Origin: new URL(page.url()).origin,
          },
        }
      )
      expect((await passwordForgery.json()).success).toBe(false)
      await passwordForgery.dispose()
    } finally {
      // Restoring must never mask a failure from the try block, so a failed
      // restore is logged instead of thrown. The restore resubmits the stored
      // group and remark so it never clears them or revokes the session.
      try {
        const current = await apiRequest<SelfInfo>(page, '/api/user/self')
        if ((current.data?.display_name ?? '') !== originalDisplayName) {
          await apiRequest(page, '/api/user/', {
            method: 'PUT',
            data: {
              id: selfId,
              username: selfUsername,
              display_name: originalDisplayName,
              group: originalGroup,
              remark: originalRemark,
            },
          })
        }
      } catch (error) {
        console.warn('self-edit restore failed', error)
      }
    }
  })
}

test('a plain administrator edits only its display name and cannot touch peers or root', async ({
  page,
  browser,
}, testInfo) => {
  await loginAsRoot(page)
  const suffix = randomUUID().slice(0, 8)
  const username = `peer-admin-${suffix}`
  const password = `E2e-Peer-${randomUUID()}!`
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.create',
      context: { role: 10 },
      method: 'password',
      password: ROOT_PASSWORD,
    },
  })
  await apiRequest(page, '/api/user/', {
    method: 'POST',
    headers: { 'X-Security-Proof': proof.data!.proof_token },
    data: { username, password, role: 10 },
  })
  const found = await apiRequest<{ items: { id: number }[] }>(
    page,
    '/api/user/search',
    {
      params: { keyword: username },
    }
  )
  const peerId = found.data?.items[0]?.id
  expect(peerId).toBeGreaterThan(0)

  const context = await browser.newContext({
    baseURL: new URL(page.url()).origin,
  })
  try {
    const viewer = await context.newPage()
    await loginAs(viewer, username, password)
    const viewerHeaders = {
      ...(await sessionHeaders(viewer)),
      Origin: new URL(page.url()).origin,
    }

    // Reading or editing root (id 1, a higher tier) is rejected with the
    // hierarchy reason, not a generic authentication failure.
    const deniedRead = await viewer.request.fetch(
      new URL('/api/user/1', page.url()).toString(),
      {
        headers: viewerHeaders,
      }
    )
    const deniedReadBody = await deniedRead.json()
    expect(deniedReadBody.success).toBe(false)
    expect(String(deniedReadBody.message)).toContain(
      'No permission to access users of same or higher level'
    )
    await deniedRead.dispose()
    const deniedWrite = await viewer.request.fetch(
      new URL('/api/user/', page.url()).toString(),
      {
        method: 'PUT',
        data: { id: 1, username: 'root', display_name: 'Forged root' },
        headers: viewerHeaders,
      }
    )
    expect((await deniedWrite.json()).success).toBe(false)
    await deniedWrite.dispose()

    // The same administrator reads and edits its own row, with group, quota,
    // rate limit and remark locked in the drawer and enforced by the server.
    await viewer.goto('/users')
    await expect(
      viewer.getByRole('heading', { name: 'Users', exact: true })
    ).toBeVisible()
    await viewer
      .getByPlaceholder('Filter by username, name or email...')
      .fill(username)
    const selfRow = viewer
      .getByRole('row')
      .filter({ hasText: username })
      .first()
    await expect(
      selfRow.getByRole('button', { name: 'Edit', exact: true })
    ).toBeVisible()
    await expect(
      selfRow.getByRole('button', { name: 'Open menu', exact: true })
    ).toHaveCount(0)
    await selfRow.getByRole('button', { name: 'Edit', exact: true }).click()
    const drawer = viewer.getByRole('dialog')
    await expect(
      drawer.getByRole('heading', { name: 'Update User', exact: true })
    ).toBeVisible()
    await expect(
      drawer.getByLabel('Display Name', { exact: true })
    ).toBeEnabled()
    await expect(
      drawer.getByRole('combobox', { name: 'Group', exact: true })
    ).toBeDisabled()
    await expect(drawer.getByLabel('Remark', { exact: true })).toHaveAttribute(
      'readonly',
      ''
    )
    await expect(drawer.getByLabel('Password', { exact: true })).toBeDisabled()
    await expect(
      drawer.getByText('Rate Limiting', { exact: true })
    ).toHaveCount(0)
    await viewer.screenshot({
      path: 'test-results/user-self-edit-admin-drawer-1440.png',
      fullPage: true,
    })
    await testInfo.attach('admin-self-edit-drawer-1440', {
      path: 'test-results/user-self-edit-admin-drawer-1440.png',
      contentType: 'image/png',
    })

    // The server ignores group and remark forged into the self update.
    await apiRequest(viewer, '/api/user/', {
      method: 'PUT',
      data: {
        id: peerId,
        username,
        display_name: `Peer ${suffix}`,
        group: 'forged-group',
        remark: 'forged remark',
      },
    })
    const after = await apiRequest<SelfInfo>(viewer, '/api/user/self')
    expect(after.data?.display_name).toBe(`Peer ${suffix}`)
    expect(after.data?.group).not.toBe('forged-group')
  } finally {
    await context.close()
    const deleteProof = await apiRequest<{ proof_token: string }>(
      page,
      '/api/verify',
      {
        method: 'POST',
        data: {
          scope: 'admin.user.delete',
          context: { user_id: peerId },
          method: 'password',
          password: ROOT_PASSWORD,
        },
      }
    )
    await apiRequest(page, `/api/user/${peerId}`, {
      method: 'DELETE',
      headers: { 'X-Security-Proof': deleteProof.data!.proof_token },
    })
  }
})
