import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Locator, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

async function accountProof(
  page: Page,
  action: string,
  ids: number[]
): Promise<string> {
  const result = await apiRequest<{ proof_token: string }>(
    page,
    '/api/verify',
    {
      method: 'POST',
      data: {
        method: 'password',
        password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
        scope: 'admin.account.manage',
        context: { action, ids },
      },
    }
  )
  if (!result.data?.proof_token) {
    throw new Error('Synthetic account fixture verification failed')
  }
  return result.data.proof_token
}

async function deleteSyntheticAccounts(
  page: Page,
  keyword: string
): Promise<void> {
  const remaining = await apiRequest<{ items: { id: number }[] }>(
    page,
    '/api/account/',
    { params: { keyword, page_size: 100 } }
  )
  const ids = (remaining.data?.items ?? []).map((item) => item.id)
  if (!ids.length) return
  const proof = await accountProof(page, 'delete', ids)
  await apiRequest(page, '/api/account/batch/delete', {
    method: 'POST',
    headers: { 'X-Security-Proof': proof },
    data: { ids },
  })
}

function gatewayExport(
  prefix: string,
  site: string,
  uniqueSite: string
): string {
  return JSON.stringify({
    format: 'gateway-checkin-accounts',
    version: 2,
    exportedAt: '2026-01-02T03:04:05Z',
    accounts: [
      {
        provider: 'chatflows',
        site,
        id: `${prefix}-chatflows`,
        user_id: '90101',
        name: `${prefix}-chatflows`,
        email: `${prefix}-chatflows@example.invalid`,
        username: `${prefix}-chatflows`,
        auth_mode: 'password',
        password: `synthetic-${prefix}-password`,
        totp: 'JBSWY3DPEHPK3PXP',
      },
      {
        provider: 'newapi',
        site,
        id: `${prefix}-newapi`,
        user_id: '90202',
        name: `${prefix}-newapi`,
        email: `${prefix}-newapi@example.invalid`,
        username: `${prefix}-newapi`,
        auth_mode: 'token',
        token: `synthetic-${prefix}-token`,
      },
      {
        provider: 'newapi',
        site: uniqueSite,
        id: `${prefix}-unique`,
        user_id: '90303',
        name: `${prefix}-unique`,
        email: `${prefix}-unique@example.invalid`,
        username: `${prefix}-unique`,
        auth_mode: 'password',
        password: `synthetic-${prefix}-unique-password`,
      },
    ],
  })
}

function updatedGatewayExport(prefix: string, site: string): string {
  return JSON.stringify({
    format: 'gateway-checkin-accounts',
    version: 2,
    exportedAt: '2026-01-03T03:04:05Z',
    accounts: [
      {
        provider: 'chatflows',
        site,
        id: `${prefix}-chatflows`,
        user_id: '90101',
        name: `${prefix}-chatflows`,
        email: `${prefix}-chatflows@example.invalid`,
        username: `${prefix}-chatflows`,
        auth_mode: 'password',
        password: `synthetic-${prefix}-password-updated`,
      },
    ],
  })
}

async function openImportDialog(page: Page): Promise<Locator> {
  await page
    .getByRole('button', { name: 'More', exact: true })
    .first()
    .click()
  await page
    .getByRole('menuitem', { name: 'Import accounts', exact: true })
    .click()
  const dialog = page.getByRole('dialog', {
    name: 'Import accounts',
    exact: true,
  })
  await expect(dialog).toBeVisible()
  return dialog
}

async function submitGatewayExport(
  dialog: Locator,
  fileName: string,
  document: string
): Promise<Locator> {
  await dialog
    .getByRole('combobox', { name: 'Import source', exact: true })
    .selectOption('gateway-checkin')
  await dialog.getByLabel('Credential files', { exact: true }).setInputFiles({
    name: fileName,
    mimeType: 'application/json',
    buffer: Buffer.from(document),
  })
  await dialog
    .getByRole('button', { name: 'Import credential files', exact: true })
    .click()
  return dialog.getByRole('status')
}

async function createSyntheticChannel(
  page: Page,
  name: string,
  baseUrl: string,
  siteType?: string
): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name,
        type: 1,
        key: `r73-checkin-key-${name}`,
        base_url: baseUrl,
        models: 'gpt-4o-mini',
        group: 'default',
        ...(siteType ? { site_type: siteType } : {}),
      },
    },
  })
  const channelId = created.data?.ids?.[0] ?? 0
  expect(channelId).toBeGreaterThan(0)
  return channelId
}

async function openChannelCheckin(
  page: Page,
  channelId: number,
  name: string,
  siteTypeOption?: 'Sub2API' | 'New API'
): Promise<{ details: Locator; checkin: Locator }> {
  await page.goto(`/channels/?filter=${encodeURIComponent(name)}`)
  const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
  await expect(row).toBeVisible()
  await row.getByRole('button', { name, exact: true }).click()
  let details = page.getByRole('dialog', { name, exact: true })
  await expect(details).toBeVisible()
  if (siteTypeOption) {
    // The site type is saved from the edit form, not the details drawer.
    await details.getByRole('button', { name: 'Edit', exact: true }).click()
    const editor = page.getByRole('dialog', {
      name: 'Edit Channel',
      exact: true,
    })
    await expect(editor).toBeVisible()
    await editor
      .getByRole('combobox', {
        name: 'Site type',
        exact: true,
      })
      .click()
    await page
      .getByRole('option', { name: siteTypeOption, exact: true })
      .click()
    const saved = page.waitForResponse((response) => {
      return (
        response.request().method() === 'PUT' &&
        new URL(response.url()).pathname === '/api/channel/'
      )
    })
    await editor
      .getByRole('button', { name: 'Update Channel', exact: true })
      .click()
    expect((await saved).ok()).toBe(true)
    await expect(editor).toHaveCount(0)
    await page.keyboard.press('Escape')
    await expect(details).toHaveCount(0)
    await row.getByRole('button', { name, exact: true }).click()
    details = page.getByRole('dialog', { name, exact: true })
  }
  const checkin = details.getByRole('region', {
    name: 'Channel check-in',
    exact: true,
  })
  await expect(checkin).toBeVisible()
  return { details, checkin }
}

async function pickOption(
  trigger: Locator,
  page: Page,
  option: string
): Promise<void> {
  await trigger.click()
  await page.getByRole('option', { name: option, exact: true }).click()
}

for (const width of [1440, 390]) {
  test(`${width}px check-in gateway import, automatic binding, channel check-in and manual site accounts`, async ({
    page,
  }) => {
    test.setTimeout(240_000)
    await page.setViewportSize({ width, height: width === 390 ? 844 : 1000 })
    await page.addInitScript(() => localStorage.setItem('theme', 'light'))
    await page.emulateMedia({ colorScheme: 'light' })
    await loginAsRoot(page)
    const prefix = `r73-checkin-${width}-${randomUUID().slice(0, 8)}`
    const site = `https://${prefix}.example.invalid`
    const uniqueSite = `https://${prefix}-unique.example.invalid`
    const manualSite = `https://${prefix}-manual.example.invalid`
    const channelName = `${prefix}-channel`
    const uniqueChannelName = `${prefix}-unique-channel`
    const manualChannelName = `${prefix}-manual-channel`
    let channelId = 0
    let uniqueChannelId = 0
    let manualChannelId = 0

    try {
      // Both channels carry the form's default site type "none". The first
      // site gets accounts of both platforms, the second exactly one account.
      channelId = await createSyntheticChannel(page, channelName, site, 'none')
      uniqueChannelId = await createSyntheticChannel(
        page,
        uniqueChannelName,
        `${uniqueSite}/v1`,
        'none'
      )

      await page.goto('/accounts')
      let dialog = await openImportDialog(page)
      // One bad entry rejects the whole file before anything is written, and
      // the reason names the entry, never its values.
      await submitGatewayExport(
        dialog,
        `${prefix}-invalid.json`,
        gatewayExport(prefix, site, uniqueSite).replace('"newapi"', '"legacy"')
      )
      await expect(
        dialog.getByText(/account 2: provider must be chatflows or newapi/)
      ).toBeVisible()
      await expect(dialog).not.toContainText(`synthetic-${prefix}`)
      await dialog
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await expect(dialog).toHaveCount(0)

      dialog = await openImportDialog(page)
      let status = await submitGatewayExport(
        dialog,
        `${prefix}-gateway-checkin.json`,
        gatewayExport(prefix, site, uniqueSite)
      )
      await expect(status).toContainText('Imported 3 credentials; 0 failed')
      await expect(status).toContainText('Auto-bound 1 channels')
      await expect(status).not.toContainText(`synthetic-${prefix}`)
      await test.info().attach(`checkin-import-${width}`, {
        body: await dialog.screenshot(),
        contentType: 'image/png',
      })
      await dialog
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await expect(dialog).toHaveCount(0)

      // Importing the same entries again updates the existing accounts and
      // reports the update count.
      dialog = await openImportDialog(page)
      status = await submitGatewayExport(
        dialog,
        `${prefix}-gateway-checkin-2.json`,
        updatedGatewayExport(prefix, site)
      )
      await expect(status).toContainText('Imported 0 credentials; 0 failed')
      await expect(status).toContainText('Updated 1 existing')
      await dialog
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await expect(dialog).toHaveCount(0)

      const listed = await apiRequest<{
        items: {
          id: number
          name: string
          platform: string
          type: string
          credentials_masked?: Record<string, string>
          site_account?: { site_url?: string; auth_mode?: string }
        }[]
      }>(page, '/api/account/', {
        params: { keyword: prefix, page_size: 100 },
      })
      const accounts = listed.data?.items ?? []
      const chatflows = accounts.find(
        (item) => item.name === `${prefix}-chatflows@example.invalid`
      )
      const newapi = accounts.find(
        (item) => item.name === `${prefix}-newapi@example.invalid`
      )
      expect(chatflows).toBeDefined()
      expect(newapi).toBeDefined()
      expect(chatflows!.platform).toBe('sub2api')
      expect(newapi!.platform).toBe('newapi')
      expect(chatflows!.site_account?.site_url?.toLowerCase()).toBe(site)
      expect(newapi!.site_account?.site_url?.toLowerCase()).toBe(site)
      expect(chatflows!.site_account?.auth_mode).toBe('password')
      expect(newapi!.site_account?.auth_mode).toBe('token')

      // The channel had no site type. With both platforms on the site it is
      // left untyped and the operator picks the platform and the account.
      const storedChannel = await apiRequest<{ site_type?: string }>(
        page,
        `/api/channel/${channelId}`
      )
      expect(storedChannel.data?.site_type ?? 'none').toBe('none')

      // The site with a single account set the channel's site type and bound
      // it: the panel is ready to use without any manual step.
      const ready = await openChannelCheckin(
        page,
        uniqueChannelId,
        uniqueChannelName
      )
      await expect(
        ready.checkin.getByRole('button', { name: 'Check status', exact: true })
      ).toBeEnabled()
      await expect(
        ready.checkin.getByRole('combobox', {
          name: 'Select an account',
          exact: true,
        })
      ).toHaveCount(0)
      await test.info().attach(`checkin-auto-bound-${width}`, {
        body: await ready.details.screenshot(),
        contentType: 'image/png',
      })
      await page.keyboard.press('Escape')
      await expect(ready.details).toHaveCount(0)

      // A channel with no binding yet whose site has no matching account
      // shows both setup buttons and the account binder.
      manualChannelId = await createSyntheticChannel(
        page,
        manualChannelName,
        manualSite,
        'newapi'
      )
      const bound = await openChannelCheckin(
        page,
        manualChannelId,
        manualChannelName
      )
      await expect(
        bound.checkin.getByText(
          'This site check-in is not configured. Bind an authorized account before using it.',
          { exact: true }
        )
      ).toBeVisible()
      await expect(
        bound.checkin.getByRole('button', {
          name: 'Add site account',
          exact: true,
        })
      ).toBeVisible()
      await expect(
        bound.checkin.getByRole('button', {
          name: 'Import from check-in tool',
          exact: true,
        })
      ).toBeVisible()
      await expect(
        bound.checkin.getByRole('combobox', {
          name: 'Select an account',
          exact: true,
        })
      ).toBeVisible()
      await test.info().attach(`checkin-panel-actions-${width}`, {
        body: await bound.details.screenshot(),
        contentType: 'image/png',
      })

      // The panel's import entry opens the accounts import dialog in place.
      await bound.checkin
        .getByRole('button', {
          name: 'Import from check-in tool',
          exact: true,
        })
        .click()
      const panelImport = page.getByRole('dialog', {
        name: 'Import accounts',
        exact: true,
      })
      await expect(panelImport).toBeVisible()
      await expect(
        panelImport.getByRole('combobox', {
          name: 'Import source',
          exact: true,
        })
      ).toBeVisible()
      await panelImport
        .getByRole('button', { name: 'Close', exact: true })
        .first()
        .click()
      await expect(panelImport).toHaveCount(0)
      await expect(
        bound.checkin.getByRole('button', {
          name: 'Add site account',
          exact: true,
        })
      ).toBeVisible()

      // The panel's site account entry opens the drawer with the channel's
      // site type and site address already chosen.
      await bound.checkin
        .getByRole('button', { name: 'Add site account', exact: true })
        .click()
      const drawer = page.getByRole('dialog', {
        name: 'Create account',
        exact: true,
      })
      await expect(drawer).toBeVisible()
      await expect(
        drawer.getByLabel('Site address', { exact: true })
      ).toHaveValue(manualSite)
      await test.info().attach(`checkin-site-account-${width}`, {
        body: await drawer.screenshot(),
        contentType: 'image/png',
      })
      await drawer.getByRole('button', { name: 'Cancel', exact: true }).click()
      await expect(drawer).toHaveCount(0)
      await page.keyboard.press('Escape')
      await expect(bound.details).toHaveCount(0)

      // A channel on the imported site has no site type yet (the site holds
      // both platforms): the operator picks the platform in the channel form,
      const typed = await openChannelCheckin(
        page,
        channelId,
        channelName,
        'New API'
      )
      // Exactly one New API account matches the site, so the panel binds it
      // without a verification prompt.
      await expect(
        typed.checkin.getByRole('button', { name: 'Check status', exact: true })
      ).toBeVisible()
      await expect(
        typed.checkin.getByRole('button', {
          name: 'Bind account and continue',
          exact: true,
        })
      ).toHaveCount(0)
      await test.info().attach(`checkin-picked-platform-${width}`, {
        body: await typed.details.screenshot(),
        contentType: 'image/png',
      })
      // Reopening by keyboard focuses the first action and shows its tooltip,
      // which takes the first Escape; close with the button instead.
      await typed.details
        .getByRole('button', { name: 'Close', exact: true })
        .click()
      await expect(typed.details).toHaveCount(0)
      // Manual New API and Sub2API site accounts from the accounts page.
      await page.goto('/accounts')
      await page
        .getByRole('button', { name: 'Create account', exact: true })
        .click()
      let create = page.getByRole('dialog', {
        name: 'Create account',
        exact: true,
      })
      await pickOption(
        create.getByRole('combobox', { name: 'Platform', exact: true }),
        page,
        'New API site'
      )
      await create
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await pickOption(
        create.getByRole('combobox', {
          name: 'Connection method',
          exact: true,
        }),
        page,
        'Access token'
      )
      await create
        .getByLabel('Site address', { exact: true })
        .fill(`https://${prefix}-manual-newapi.example.invalid`)
      await create.getByLabel('User ID', { exact: true }).fill('910101')
      await create
        .getByLabel('Access token', { exact: true })
        .fill(`synthetic-${prefix}-manual-token`)
      await create
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await expect(create.getByLabel('Name', { exact: true })).toBeVisible()
      await expect(create.getByLabel('Notes', { exact: true })).toBeVisible()
      await create
        .getByRole('button', { name: 'Previous step', exact: true })
        .click()
      await create
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await create
        .getByLabel('Name', { exact: true })
        .fill(`${prefix}-manual-newapi`)
      await create
        .getByRole('button', { name: 'Save changes', exact: true })
        .click()
      await expect(create).toHaveCount(0)

      await page
        .getByRole('button', { name: 'Create account', exact: true })
        .click()
      create = page.getByRole('dialog', {
        name: 'Create account',
        exact: true,
      })
      await pickOption(
        create.getByRole('combobox', { name: 'Platform', exact: true }),
        page,
        'Sub2API site'
      )
      await create
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await pickOption(
        create.getByRole('combobox', {
          name: 'Connection method',
          exact: true,
        }),
        page,
        'Password'
      )
      await create
        .getByLabel('Site address', { exact: true })
        .fill(`https://${prefix}-manual-sub2api.example.invalid`)
      await create
        .getByLabel('Username', { exact: true })
        .fill(`${prefix}-manual-user`)
      await create
        .getByLabel('Password', { exact: true })
        .fill(`synthetic-${prefix}-manual-password`)
      await create
        .getByRole('button', { name: 'Next step', exact: true })
        .click()
      await create
        .getByLabel('Name', { exact: true })
        .fill(`${prefix}-manual-sub2api`)
      await create
        .getByRole('button', { name: 'Save changes', exact: true })
        .click()
      await expect(create).toHaveCount(0)

      const manual = await apiRequest<{
        items: {
          id: number
          name: string
          platform: string
          type: string
        }[]
      }>(page, '/api/account/', {
        params: { keyword: `${prefix}-manual`, page_size: 100 },
      })
      const manualAccounts = manual.data?.items ?? []
      const manualNewapi = manualAccounts.find(
        (item) => item.name === `${prefix}-manual-newapi`
      )
      const manualSub2api = manualAccounts.find(
        (item) => item.name === `${prefix}-manual-sub2api`
      )
      expect(manualNewapi).toBeDefined()
      expect(manualSub2api).toBeDefined()
      expect(manualNewapi!.platform).toBe('newapi')
      expect(manualNewapi!.type).toBe('apikey')
      expect(manualSub2api!.platform).toBe('sub2api')
      expect(manualSub2api!.type).toBe('upstream')
    } finally {
      for (const id of [channelId, uniqueChannelId, manualChannelId]) {
        if (!id) continue
        try {
          await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
        } catch {
          // Keep cleaning the accounts when the channel is already gone.
        }
      }
      if (!page.isClosed()) {
        try {
          await deleteSyntheticAccounts(page, prefix)
        } catch {
          // The reported failure explains the fixture state.
        }
      }
    }
  })
}
