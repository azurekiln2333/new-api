import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

async function accountProof(
  page: Page,
  action: string,
  ids: number[]
): Promise<string> {
  const result = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      method: 'password',
      password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
      scope: 'admin.account.manage',
      context: { action, ids },
    },
  })
  if (!result.data?.proof_token) {
    throw new Error('Synthetic account fixture verification failed')
  }
  return result.data.proof_token
}

for (const mobile of [false, true]) {
  test(`${mobile ? 'mobile' : 'desktop'} channel site type binds an account and keeps unbound check-in safe`, async ({ page }) => {
    test.setTimeout(180_000)
    await page.setViewportSize(
      mobile ? { width: 375, height: 812 } : { width: 1440, height: 1000 }
    )
    await loginAsRoot(page)
    const prefix = `r73-checkin-${randomUUID().slice(0, 8)}`
    const name = `${prefix}-channel`
    const accountName = `${prefix}-account`
    let channelId = 0
    let accountId = 0

    try {
      const escapeRegExp = (value: string) =>
        value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')
      const optionPattern = new RegExp(`^${escapeRegExp(accountName)}$`)

      // The synthetic account is required for the real binding flow; failing
      // to create it fails the test rather than silently passing.
      const createdAccount = await apiRequest<{ id?: number }>(
        page,
        '/api/account/',
        {
          method: 'POST',
          data: {
            name: accountName,
            platform: 'newapi',
            type: 'apikey',
            credentials: {
              api_key: `r73-synthetic-${prefix}`,
              // The account view redacts every credential value out of the
              // display name; keep the identity label out of the name.
              user_id: 'r73-fixture-user',
            },
            status: 'active',
          },
        }
      )
      accountId = createdAccount.data?.id ?? 0
      expect(accountId).toBeGreaterThan(0)

      const created = await apiRequest<{ ids: number[] }>(
        page,
        '/api/channel/',
        {
          method: 'POST',
          data: {
            mode: 'single',
            channel: {
              name,
              type: 1,
              key: `r73-checkin-key-${prefix}`,
              base_url: 'https://site.example.invalid',
              models: 'gpt-4o-mini',
              group: 'default',
              site_type: 'newapi',
            },
          },
        }
      )
      channelId = created.data?.ids?.[0] ?? 0
      expect(channelId).toBeGreaterThan(0)

      await page.evaluate((viewMode) => {
        localStorage.setItem('channels:view-mode', viewMode)
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      }, mobile ? 'card' : 'table')

      // Register the account listing listener before the panel mounts: the
      // query fires as soon as the unbound (409) state renders.
      const accountsResponse = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return (
          url.pathname === '/api/account/' &&
          url.searchParams.get('platform') === 'newapi' &&
          response.request().method() === 'GET'
        )
      })
      await page.goto(`/channels/?filter=${prefix}`)

      const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await expect(row).toBeVisible()
      await row.getByRole('button', { name, exact: true }).click()

      const details = page.getByRole('dialog', { name, exact: true })
      const checkin = details.getByRole('region', {
        name: 'Channel check-in',
        exact: true,
      })
      await expect(checkin).toBeVisible()
      await expect(
        checkin.getByText(
          'This site check-in is not configured. Bind an authorized account before using it.',
          { exact: true }
        )
      ).toBeVisible()
      await expect(checkin.getByRole('button', { name: 'Check status' })).toHaveCount(0)
      await expect(checkin.getByRole('button', { name: 'Check in' })).toHaveCount(0)
      const listed = await accountsResponse
      expect(listed.ok()).toBe(true)

      // Root binds the matching site account from the drawer; the binding
      // request carries account_id and the panel stays locked while queued.
      const trigger = checkin.getByRole('combobox', {
        name: 'Select an account',
        exact: true,
      })
      await expect(trigger).toBeVisible()
      await trigger.click()
      const option = page.getByRole('option', { name: optionPattern })
      await expect(option).toBeVisible()
      await option.click()
      await expect(checkin.getByRole('button', { name: 'Bind account and continue', exact: true })).toBeEnabled()
      // The collapsed trigger shows the account name, not the numeric id.
      await expect(trigger).toHaveText(optionPattern)
      await expect(trigger).not.toHaveText(String(accountId))

      const bound = page.waitForRequest((request) => {
        const url = new URL(request.url())
        return (
          url.pathname === `/api/channel/${channelId}/checkin/status` &&
          url.searchParams.get('account_id') === String(accountId) &&
          request.method() === 'POST'
        )
      })
      // A later assertion can fail before this request is awaited; without a
      // rejection handler it becomes an unhandled rejection, which closes the
      // browser context and breaks the fixture cleanup in `finally`.
      bound.catch(() => undefined)
      await checkin.getByRole('button', { name: 'Bind account and continue', exact: true }).click()
      // Binding is a sensitive change: the panel asks for step-up proof for the
      // exact account before it sends the status request.
      const verification = page.getByRole('dialog', {
        name: 'Verify to bind the site account',
        exact: true,
      })
      await expect(verification).toBeVisible()
      // A modal marks the rest of the page `aria-hidden`, and every ARIA role
      // locator then resolves to nothing, including this panel's own `region`.
      // Assert the binder through plain DOM anchors so the check stays valid.
      await expect(
        page
          .locator('section[aria-label="Channel check-in"]')
          .locator('[data-slot="select-trigger"]')
      ).toHaveCount(1)
      await verification
        .locator('input[type="password"]')
        .fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
      await verification.getByRole('button', { name: 'Verify', exact: true }).click()
      await bound
      // The proof returns before the binding POST settles: wait for the modal
      // to be gone so the role locators resolve against the page again.
      await expect(verification).toHaveCount(0)
      // Once the binding POST returns a summary the binder is replaced by the
      // summary panel; the action buttons stay locked while queued.
      await expect(trigger).toHaveCount(0)
      await expect(checkin.getByRole('button', { name: 'Check status', exact: true })).toBeDisabled()
      await expect(checkin.getByRole('button', { name: 'Check in', exact: true })).toBeDisabled()
      await page.keyboard.press('Escape')
      await expect(details).toHaveCount(0)

      if (mobile) {
        await row.getByRole('button', { name: 'Open menu', exact: true }).click()
        await page.getByRole('menuitem', { name: 'Edit', exact: true }).click()
      } else {
        await row.getByRole('button', { name: 'Edit', exact: true }).click()
      }
      const editor = page.getByRole('dialog', { name: 'Edit Channel', exact: true })
      await editor.getByRole('combobox', { name: 'Site type', exact: true }).click()
      await page.getByRole('option', { name: 'None', exact: true }).click()
      const saved = page.waitForResponse((response) => {
        return (
          new URL(response.url()).pathname === '/api/channel/' &&
          response.request().method() === 'PUT'
        )
      })
      await editor.getByRole('button', { name: 'Update Channel', exact: true }).click()
      const savedResponse = await saved
      expect(savedResponse.ok()).toBe(true)
      expect(savedResponse.request().postDataJSON()).toMatchObject({
        id: channelId,
        site_type: 'none',
      })
      await expect(editor).toHaveCount(0)

      const stored = await apiRequest<{ site_type?: string }>(
        page,
        `/api/channel/${channelId}`
      )
      expect(stored.data?.site_type).toBe('none')
      await page.reload()
      const reopenedRow = page.locator(`[data-sortable-id="channel:${channelId}"]`)
      await reopenedRow.getByRole('button', { name, exact: true }).click()
      const reopenedDetails = page.getByRole('dialog', { name, exact: true })
      await expect(
        reopenedDetails.getByRole('region', { name: 'Channel check-in', exact: true })
      ).toHaveCount(0)
    } finally {
      if (channelId > 0) {
        try {
          await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
        } catch {
          // Continue to the account cleanup even when the channel is gone.
        }
      }
      if (accountId > 0) {
        try {
          const proof = await accountProof(page, 'delete', [accountId])
          const removed = await apiRequest<number>(page, '/api/account/batch/delete', {
            method: 'POST',
            headers: { 'X-Security-Proof': proof },
            data: { ids: [accountId] },
          })
          expect(removed.data).toBe(1)
        } catch (error) {
          // A closed context cannot run fixture cleanup; the failure that is
          // already being reported explains why. Anything else still fails.
          if (!page.isClosed()) throw error
        }
      }
    }
  })
}
