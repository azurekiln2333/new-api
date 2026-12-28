import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Page, TestInfo } from '@playwright/test'

import {
  addCredential,
  openAccountExport,
  reasonLines,
  showMoreFilters,
} from './helpers/accounts'
import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

async function attachPage(
  page: Page,
  testInfo: TestInfo,
  name: string
): Promise<void> {
  await testInfo.attach(name, {
    body: await page.screenshot({ animations: 'disabled' }),
    contentType: 'image/png',
  })
}

async function openRowMore(
  page: Page,
  row: ReturnType<Page['getByRole']>,
  name: string
): Promise<void> {
  // Design 12-24 rule 4: row actions match the API Keys page — a horizontal
  // row of ghost icon-sm buttons with tooltips and aria-label. The account
  // row menu trigger is named `More actions for <name>`.
  await row
    .getByRole('button', { name: `More actions for ${name}`, exact: true })
    .click()
}

// A step-up inside the server's reuse window resolves from the login session:
// the verification dialog closes before any password field exists, and the
// caller's own assertions cover the resulting POST /api/verify and download.
// Outside that window the dialog stays open and needs the password. The delete
// actions reuse the export proof, so they must not ask for one.
async function verifyAccountAction(
  page: Page,
  interactive: boolean
): Promise<void> {
  const dialog = page.getByRole('dialog', {
    name: 'Security verification',
    exact: true,
  })
  if (!interactive) {
    await expect(dialog).toHaveCount(0)
    return
  }
  const password = dialog
    .getByLabel('Password', { exact: true })
    .and(page.locator('input'))
  const opened = await dialog
    .waitFor({ state: 'visible', timeout: 5_000 })
    .then(() => true)
    .catch(() => false)
  if (opened) {
    // The loading phase closes on its own when the server reuses the session.
    const prompted = await Promise.race([
      password
        .waitFor({ state: 'visible' })
        .then(() => true)
        .catch(() => false),
      dialog
        .waitFor({ state: 'detached' })
        .then(() => false)
        .catch(() => false),
    ])
    if (prompted) {
      await password.fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
      await expect(
        dialog.getByRole('button', { name: 'Verify', exact: true })
      ).toBeEnabled()
      await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
    }
  }
  await expect(dialog).toHaveCount(0)
}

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
  if (!result.data?.proof_token)
    throw new Error('Synthetic account fixture verification failed')
  return result.data.proof_token
}

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`accounts create edit import export usage delete at ${width} in ${theme}`, async ({
      page,
    }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => {
        localStorage.setItem('theme', mode)
      }, theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      const suffix = `crud-${width}-${theme}`
      const name = `e2e-account-${suffix}`
      const importedName = `e2e-import-${suffix}`
      const codexName = `e2e-codex-${suffix}`
      const codexIDs = new Set<number>()
      // Only usage is mocked. Account persistence, authentication, step-up,
      // import/export and cleanup all use the real embedded application APIs.
      // The server also reads a new account's usage on its own, and with these
      // synthetic tokens that read fails; a later time keeps the mocked numbers.
      await page.route(
        /\/api\/account\/batch\/refresh-usage(?:\?.*)?$/,
        async (route) => {
          const body = route.request().postDataJSON() as { ids?: number[] }
          const ids = body.ids ?? []
          const items = ids.map((id) => {
            let windows: Record<string, unknown> = {
              five_hour: { utilization: 14, resets_at: '2030-01-02T03:04:05Z' },
              seven_day: { utilization: 65 },
              seven_day_opus: { utilization: 0 },
            }
            if (codexIDs.has(id))
              windows = {
                rate_limit: {
                  primary_window: {
                    used_percent: 21,
                    limit_window_seconds: 18000,
                    reset_at: 1900000000,
                  },
                  secondary_window: {
                    used_percent: 48,
                    limit_window_seconds: 604800,
                    reset_at: 1900000001,
                  },
                },
              }
            return {
              id,
              kind: 'local',
              success: true,
              usage_snapshot: {
                fetched_at: Math.floor(Date.now() / 1000) + 600,
                ...windows,
              },
            }
          })
          await route.fulfill({ json: { success: true, data: items } })
        }
      )
      const ids: number[] = []
      try {
        await page.goto(`/accounts?filter=${encodeURIComponent(suffix)}`)
        await expect(
          page.getByRole('heading', { name: 'Accounts', exact: true })
        ).toBeVisible()
        await addCredential(page, 'Local account')
        const drawer = page.getByRole('dialog', {
          name: 'Create account',
          exact: true,
        })
        await drawer
          .getByRole('button', { name: 'Next step', exact: true })
          .click()
        await drawer
          .getByLabel('Access token', { exact: true })
          .fill('synthetic-e2e-account-access')
        await drawer
          .getByRole('button', { name: 'Next step', exact: true })
          .click()
        await drawer.getByLabel('Name', { exact: true }).fill(name)
        await expect(
          drawer.getByRole('combobox', { name: 'Proxy', exact: true })
        ).toBeVisible()
        await expect(
          drawer.getByLabel('Concurrency', { exact: true })
        ).not.toBeVisible()
        await drawer
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        await expect(drawer).toHaveCount(0)
        let listed = await apiRequest<{
          items: {
            id: number
            name: string
            credentials_masked: Record<string, string>
          }[]
        }>(page, '/api/account/', { params: { keyword: name } })
        const created = listed.data?.items.find((item) => item.name === name)
        expect(created).toBeDefined()
        ids.push(created!.id)
        expect(created!.credentials_masked.access_token).toBe('set')
        // Design 12-24 rule 9: at 390 the rows are single-column cards with
        // no table header; rule 4: row actions are icon-only, named by
        // aria-label (Edit / Refresh usage for <name> / More actions for <name>).
        if (width === 390) {
          await expect(page.getByRole('columnheader')).toHaveCount(0)
          expect(
            await page.evaluate(
              () => document.documentElement.scrollWidth <= innerWidth
            )
          ).toBe(true)
        }
        const row = page.getByRole(width === 390 ? 'group' : 'row', {
          name: `Details #${created!.id}: ${name}`,
          exact: true,
        })
        await expect(row).toBeVisible()
        const editButton = row.getByRole('button', {
          name: 'Edit',
          exact: true,
        })
        await expect(editButton).toHaveAttribute('aria-label', 'Edit')
        await expect(editButton).toHaveText('')
        const rowMoreButton = row.getByRole('button', {
          name: `More actions for ${name}`,
          exact: true,
        })
        await expect(rowMoreButton).toHaveAttribute(
          'aria-label',
          `More actions for ${name}`
        )
        await expect(rowMoreButton).toHaveText('')
        const rowRefreshButton = row.getByRole('button', {
          name: `Refresh usage for ${name}`,
          exact: true,
        })
        await expect(rowRefreshButton).toHaveAttribute(
          'aria-label',
          `Refresh usage for ${name}`
        )
        await expect(rowRefreshButton).toHaveText('')
        if (width === 390) {
          // Rule 9: the card is one column — the identity, status, icon-only
          // actions and usage stack vertically with no horizontal scroll.
          const boxes = await Promise.all(
            [editButton, rowRefreshButton, rowMoreButton].map(
              async (button) => (await button.boundingBox())!
            )
          )
          expect(boxes.every((box) => box !== null)).toBe(true)
          expect(Math.abs(boxes[0].y - boxes[1].y)).toBeLessThanOrEqual(4)
          expect(Math.abs(boxes[1].y - boxes[2].y)).toBeLessThanOrEqual(4)
          expect(boxes[0].height).toBeLessThanOrEqual(40)
          expect(boxes[0].width).toBeLessThanOrEqual(40)
          expect(boxes[0].x).toBeGreaterThanOrEqual(0)
          expect(boxes[2].x + boxes[2].width).toBeLessThanOrEqual(width)
          const cardBox = (await row.boundingBox())!
          expect(cardBox.width).toBeLessThanOrEqual(width)
          expect(boxes[0].x).toBeGreaterThanOrEqual(cardBox.x)
          expect(boxes[2].x + boxes[2].width).toBeLessThanOrEqual(
            cardBox.x + cardBox.width
          )
          // The identity sits on the card's first row, ahead of the action row.
          const titleBox = (await row
            .getByText(name, { exact: true })
            .boundingBox())!
          expect(titleBox.y + titleBox.height).toBeLessThanOrEqual(boxes[0].y)
          // A new account waits for the usage the server reads on its own; with
          // this synthetic token that read fails and the card says why.
          await expect(
            row
              .getByText('Waiting for the first refresh', { exact: true })
              .or(reasonLines(row))
              .first()
          ).toBeVisible()
          expect(
            await row.evaluate(
              (element) => element.scrollWidth <= element.clientWidth
            )
          ).toBe(true)
        }
        await editButton.click()
        const cancelled = page.getByRole('dialog', {
          name: 'Edit account',
          exact: true,
        })
        await cancelled
          .getByLabel('Access token', { exact: true })
          .fill('synthetic-cancelled-access')
        await cancelled
          .getByRole('button', { name: 'Cancel', exact: true })
          .click()
        await expect(cancelled).toHaveCount(0)
        await row.getByRole('button', { name: 'Edit', exact: true }).click()
        const edit = page.getByRole('dialog', {
          name: 'Edit account',
          exact: true,
        })
        await expect(
          edit.getByLabel('Access token', { exact: true })
        ).toHaveValue('')
        await expect(
          edit.getByLabel('Access token', { exact: true })
        ).toHaveAttribute('placeholder', 'Configured')
        await edit
          .getByLabel('Notes', { exact: true })
          .fill('Edited account note')
        await edit
          .getByRole('button', { name: 'Advanced settings', exact: true })
          .click()
        await edit
          .getByLabel('Metadata', { exact: true })
          .fill('{"large":9007199254740993,"enabled":false}')
        await edit.getByLabel('Concurrency', { exact: true }).fill('0')
        await edit.getByLabel('Rate multiplier', { exact: true }).fill('0')
        await edit
          .getByRole('switch', { name: 'Schedulable', exact: true })
          .click()
        await edit
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        await expect(edit).toHaveCount(0)
        await page.reload()
        await row.getByText(name, { exact: true }).click()
        const details = page.getByRole('dialog', {
          name: 'Account details',
          exact: true,
        })
        await expect(
          details.getByText('Edited account note', { exact: true })
        ).toBeVisible()
        await expect(
          details.getByText('synthetic-e2e-account-access')
        ).toHaveCount(0)
        await expect(
          details.getByText('Schedulable', { exact: true }).locator('..')
        ).toContainText('Disabled')
        await expect(
          details.getByText('Metadata', { exact: true }).locator('..')
        ).toContainText('9007199254740993')
        await expect(
          details.getByText(`ID: ${created!.id}`, { exact: true })
        ).toBeVisible()
        await page.keyboard.press('Escape')
        await expect(details).toHaveCount(0)
        await row
          .getByRole('button', {
            name: `Refresh usage for ${name}`,
            exact: true,
          })
          .click()
        await expect(
          row.getByRole('progressbar', { name: '5h', exact: true })
        ).toHaveAttribute('aria-valuenow', '14')
        await expect(
          row.getByRole('progressbar', { name: '7d', exact: true })
        ).toHaveAttribute('aria-valuenow', '65')
        // Design 12-24 header: [刷新用量] [添加凭证 ▾] [⋯]; the add-credential
        // menu holds the local account, import and CPA node entries.
        await expect(
          page.getByRole('button', { name: 'Refresh usage', exact: true })
        ).toBeVisible()
        await expect(
          page
            .getByRole('button', { name: 'Add credential', exact: true })
            .first()
        ).toBeVisible()
        await expect(
          page.getByRole('button', { name: 'More', exact: true }).first()
        ).toBeVisible()
        // Server statistics cover all matching credentials, not just the page.
        await expect(
          page.getByRole('group', { name: 'Account statistics', exact: true })
        ).toBeVisible()
        await expect(
          page.getByRole('group', { name: 'Account statistics', exact: true })
        ).toHaveAttribute('title', 'Statistics cover all matching credentials')
        await addCredential(page, 'Import accounts')
        const importDialog = page.getByRole('dialog', {
          name: 'Import accounts',
          exact: true,
        })
        const payload = {
          type: 'sub2api-data',
          version: 1,
          exported_at: '2026-01-02T03:04:05Z',
          proxies: [
            {
              proxy_key:
                'http|synthetic.invalid|8080||synthetic-proxy-password',
              name: 'synthetic-proxy',
              protocol: 'http',
              host: 'synthetic.invalid',
              port: 8080,
              password: 'synthetic-proxy-password',
              status: 'active',
              expires_at: 1900000000,
              fallback_mode: 'direct',
              expiry_warn_days: 7,
            },
          ],
          accounts: [
            {
              name: importedName,
              platform: 'anthropic',
              type: 'oauth',
              credentials: {
                access_token: 'synthetic-e2e-import-access',
                nested: { enabled: false },
              },
              proxy_key:
                'http|synthetic.invalid|8080||synthetic-proxy-password',
              notes: 'preserved import note',
              concurrency: 0,
              priority: 0,
              rate_multiplier: 0,
              auto_pause_on_expired: false,
            },
            {
              name: codexName,
              platform: 'openai',
              type: 'oauth',
              credentials: {
                access_token: 'synthetic-e2e-codex-access',
                account_id: 'synthetic-e2e-codex-id',
              },
              concurrency: 3,
              priority: 50,
            },
          ],
        }
        await importDialog.getByLabel('sub2api JSON file').setInputFiles({
          name: 'synthetic-sub2api.json',
          mimeType: 'application/json',
          buffer: Buffer.from(JSON.stringify(payload)),
        })
        await importDialog
          .getByRole('button', { name: 'Import', exact: true })
          .click()
        await expect(importDialog.getByRole('status')).toContainText(
          'Imported 2 accounts; 0 failed'
        )
        await importDialog
          .locator('[data-slot=dialog-footer]')
          .getByRole('button', { name: 'Close', exact: true })
          .click()
        listed = await apiRequest<{
          items: {
            id: number
            name: string
            credentials_masked: Record<string, string>
          }[]
        }>(page, '/api/account/', {
          params: { keyword: `e2e-`, page_size: 100 },
        })
        const imported =
          listed.data?.items.filter((item) =>
            [importedName, codexName].includes(item.name)
          ) ?? []
        expect(imported).toHaveLength(2)
        ids.push(...imported.map((item) => item.id))
        const codex = imported.find((item) => item.name === codexName)!
        codexIDs.add(codex.id)
        const codexRow = page.getByRole(width === 390 ? 'group' : 'row', {
          name: `Details #${codex.id}: ${codexName}`,
          exact: true,
        })
        await codexRow
          .getByRole('button', {
            name: `Refresh usage for ${codexName}`,
            exact: true,
          })
          .click()
        await expect(
          codexRow.getByRole('progressbar', { name: '5h', exact: true })
        ).toHaveAttribute('aria-valuenow', '21')
        await attachPage(page, testInfo, `accounts-list-${width}-${theme}`)
        await openAccountExport(page)
        const exportDialog = page.getByRole('dialog', {
          name: 'Export credential files',
          exact: true,
        })
        await exportDialog
          .getByRole('button', { name: 'Export credentials', exact: true })
          .click()
        const confirmExport = page.getByRole('alertdialog', {
          name: 'Export account credentials?',
        })
        const downloaded = page.waitForEvent('download')
        // The step-up must reach the server whether or not the dialog renders.
        const exportProof = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname === '/api/verify' &&
            response.request().method() === 'POST'
        )
        await confirmExport
          .getByRole('button', { name: 'Download', exact: true })
          .click()
        await verifyAccountAction(page, true)
        expect((await exportProof).ok()).toBe(true)
        expect((await downloaded).suggestedFilename()).toBe(
          'sub2api-accounts.json'
        )
        const proof = await accountProof(page, 'export', [created!.id])
        const exported = await page.request.get(
          `/api/account/export?ids=${created!.id}`,
          {
            headers: {
              ...(await sessionHeaders(page)),
              'X-Security-Proof': proof,
            },
          }
        )
        expect(exported.ok()).toBe(true)
        const data = (await exported.json()) as {
          accounts: { credentials: { access_token: string } }[]
        }
        expect(data.accounts[0].credentials.access_token).toBe(
          'synthetic-e2e-account-access'
        )
        await exported.dispose()
        await row.getByRole('checkbox').check()
        const bulk = page.getByRole('toolbar', {
          name: 'Bulk actions for 1 selected records',
          exact: true,
        })
        await bulk.getByRole('button', { name: 'More', exact: true }).click()
        await page
          .getByRole('menuitem', { name: 'Update credentials', exact: true })
          .click()
        let credentialDialog = page.getByRole('dialog', {
          name: 'Update credentials',
          exact: true,
        })
        await credentialDialog
          .getByLabel('Credentials JSON', { exact: true })
          .fill('[')
        await credentialDialog
          .getByLabel('Clear credential fields', { exact: true })
          .fill('access_token')
        await credentialDialog
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        await expect(credentialDialog.getByRole('alert')).toHaveText(
          'Credentials must be a JSON object'
        )
        await credentialDialog
          .getByRole('button', { name: 'Cancel', exact: true })
          .click()
        await bulk.getByRole('button', { name: 'More', exact: true }).click()
        await page
          .getByRole('menuitem', { name: 'Update credentials', exact: true })
          .click()
        credentialDialog = page.getByRole('dialog', {
          name: 'Update credentials',
          exact: true,
        })
        await expect(
          credentialDialog.getByLabel('Credentials JSON', { exact: true })
        ).toHaveValue('')
        await expect(
          credentialDialog.getByLabel('Clear credential fields', {
            exact: true,
          })
        ).toHaveValue('')
        await expect(credentialDialog.getByRole('alert')).toHaveCount(0)
        await credentialDialog
          .getByLabel('Credentials JSON', { exact: true })
          .fill(
            '{"refresh_token":"synthetic-e2e-updated-refresh","large":9007199254740993}'
          )
        await credentialDialog
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        await expect(credentialDialog).toHaveCount(0)
        const updatedProof = await accountProof(page, 'export', [created!.id])
        const updatedExport = await page.request.get(
          `/api/account/export?ids=${created!.id}`,
          {
            headers: {
              ...(await sessionHeaders(page)),
              'X-Security-Proof': updatedProof,
            },
          }
        )
        expect(updatedExport.ok()).toBe(true)
        const updatedJSON = await updatedExport.text()
        expect(updatedJSON).toContain('9007199254740993')
        expect(updatedJSON).toContain('synthetic-e2e-updated-refresh')
        expect(updatedJSON).toContain('synthetic-e2e-account-access')
        await updatedExport.dispose()
        const cleared = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
            '/api/account/batch/clear-error'
        )
        await bulk.getByRole('button', { name: 'More', exact: true }).click()
        await page
          .getByRole('menuitem', { name: 'Clear errors', exact: true })
          .click()
        expect((await cleared).ok()).toBe(true)
        await bulk.getByRole('button', { name: 'More', exact: true }).click()
        await expect(
          page.getByRole('menuitem', { name: 'Clear errors', exact: true })
        ).toBeEnabled()
        await page.keyboard.press('Escape')
        await bulk
          .getByRole('button', { name: 'Clear selection', exact: true })
          .click()
        await page.unroute(/\/api\/account\/batch\/refresh-usage(?:\?.*)?$/)
        await page.route(
          /\/api\/account\/batch\/refresh-usage(?:\?.*)?$/,
          (route) => {
            const body = route.request().postDataJSON() as { ids?: number[] }
            const items = (body.ids ?? []).map((id) => ({
              id,
              kind: 'local',
              success: true,
              usage_snapshot: {
                fetched_at: Math.floor(Date.now() / 1000) + 1200,
                error_class: 'auth',
                message: 'Access token expired',
              },
            }))
            return route.fulfill({ json: { success: true, data: items } })
          }
        )
        await row
          .getByRole('button', {
            name: `Refresh usage for ${name}`,
            exact: true,
          })
          .click()
        // The reason is one line that opens to the whole text.
        await expect(
          row.getByRole('button', { name: 'Access token expired', exact: true })
        ).toBeVisible()
        await expect(row).not.toContainText('CPA credential refresh failed')
        await expect(row).not.toContainText(`#${created!.id}`)
        await openRowMore(page, row, name)
        await expect(
          page.getByRole('menuitem', { name: 'Test', exact: true })
        ).toBeVisible()
        await page
          .getByRole('menuitem', { name: 'Delete', exact: true })
          .click()
        const deletion = page.getByRole('alertdialog', {
          name: 'Delete 1 accounts?',
        })
        await deletion
          .getByRole('button', { name: 'Delete', exact: true })
          .click()
        await verifyAccountAction(page, false)
        await expect(row).toHaveCount(0)
        ids.splice(ids.indexOf(created!.id), 1)
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth
          )
        ).toBe(true)
        const importedRow = page.getByRole(width === 390 ? 'group' : 'row', {
          name: `Details #${imported.find((item) => item.name === importedName)!.id}: ${importedName}`,
          exact: true,
        })
        await importedRow.getByRole('checkbox').check()
        await codexRow.getByRole('checkbox').check()
        await page
          .getByRole('toolbar', {
            name: 'Bulk actions for 2 selected records',
            exact: true,
          })
          .getByRole('button', { name: 'More', exact: true })
          .click()
        await page
          .getByRole('menuitem', {
            name: 'Delete selected accounts',
            exact: true,
          })
          .click()
        const batchDelete = page.getByRole('alertdialog', {
          name: 'Delete 2 accounts?',
          exact: true,
        })
        await batchDelete
          .getByRole('button', { name: 'Delete', exact: true })
          .click()
        await verifyAccountAction(page, false)
        await expect(importedRow).toHaveCount(0)
        await expect(codexRow).toHaveCount(0)
        ids.splice(0)
      } finally {
        if (ids.length) {
          const proof = await accountProof(page, 'delete', ids)
          await apiRequest(page, '/api/account/batch/delete', {
            method: 'POST',
            headers: { 'X-Security-Proof': proof },
            data: { ids },
          })
        }
      }
    })

    test(`accounts hide navigation and deny direct access to non-root users at ${width} in ${theme}`, async ({
      page,
      browser,
    }) => {
      test.setTimeout(180_000)
      await loginAsRoot(page)
      const suffix = randomUUID().slice(0, 8)
      const password = 'E2e-Account-Boundary-Passw0rd!'
      const createdUsers: { id: number; username: string }[] = []
      let accountID: number | undefined
      try {
        const account = await apiRequest<{ id: number }>(
          page,
          '/api/account/',
          {
            method: 'POST',
            data: {
              name: `synthetic-private-${suffix}`,
              platform: 'anthropic',
              type: 'apikey',
              credentials: { api_key: 'synthetic-root-only-credential' },
            },
          }
        )
        accountID = account.data?.id
        expect(accountID).toBeGreaterThan(0)
        for (const role of [1, 10]) {
          const username = `acct-${role}-${suffix}`
          let headers: Record<string, string> = {}
          if (role === 10) {
            const proof = await apiRequest<{ proof_token: string }>(
              page,
              '/api/verify',
              {
                method: 'POST',
                data: {
                  scope: 'admin.user.create',
                  context: { role },
                  method: 'password',
                  password:
                    process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
                },
              }
            )
            expect(proof.data?.proof_token).toBeTruthy()
            headers = { 'X-Security-Proof': proof.data!.proof_token }
          }
          await apiRequest(page, '/api/user/', {
            method: 'POST',
            headers,
            data: { username, password, role },
          })
          const users = await apiRequest<{
            items: { id: number; username: string }[]
          }>(page, '/api/user/search', { params: { keyword: username } })
          const user = users.data?.items.find(
            (entry) => entry.username === username
          )
          expect(user).toBeDefined()
          createdUsers.push(user!)
          const context = await browser.newContext({
            baseURL: new URL(page.url()).origin,
            viewport: { width, height: 1000 },
            colorScheme: theme,
          })
          try {
            const viewer = await context.newPage()
            await viewer.addInitScript(
              (mode) => localStorage.setItem('theme', mode),
              theme
            )
            if (role === 1) {
              await viewer.goto('/accounts')
              await expect(viewer).toHaveURL(/\/sign-in(?:[/?#]|$)/)
              const anonymous = await viewer.request.get('/api/account/')
              expect(anonymous.status()).toBe(401)
              expect(anonymous.headers()['cache-control']).toContain('no-store')
              expect(await anonymous.text()).not.toContain('synthetic-private-')
              await anonymous.dispose()
            }
            await loginAs(viewer, username, password)
            if (width === 390)
              await viewer
                .getByRole('button', { name: 'Toggle Sidebar', exact: true })
                .click()
            await expect(
              viewer.getByRole('link', { name: 'API Keys', exact: true })
            ).toBeVisible()
            await expect(
              viewer.getByRole('link', { name: 'Accounts', exact: true })
            ).toHaveCount(0)
            if (width === 390) await viewer.keyboard.press('Escape')
            const accountReads: string[] = []
            viewer.on('request', (request) => {
              if (new URL(request.url()).pathname.startsWith('/api/account/'))
                accountReads.push(request.url())
            })
            await viewer.goto('/accounts')
            await expect(viewer).toHaveURL(/\/403(?:[/?#]|$)/)
            await expect(
              viewer.getByRole('heading', { name: '403', exact: true })
            ).toBeVisible()
            await expect(
              viewer.getByRole('heading', { name: 'Accounts', exact: true })
            ).toHaveCount(0)
            expect(accountReads).toEqual([])
            for (const path of [
              '/api/account/',
              `/api/account/${accountID}`,
              `/api/account/export?ids=${accountID}`,
            ]) {
              const denied = await viewer.request.get(path, {
                headers: await sessionHeaders(viewer),
              })
              expect(denied.status()).toBe(403)
              expect(denied.headers()['cache-control']).toContain('no-store')
              const body = await denied.text()
              expect(body).not.toContain('synthetic-root-only-credential')
              expect(body).not.toContain(`synthetic-private-${suffix}`)
              expect(body).not.toContain('credentials_masked')
              await denied.dispose()
            }
          } finally {
            await context.close()
          }
        }
      } finally {
        const failures: unknown[] = []
        if (accountID) {
          try {
            const proof = await accountProof(page, 'delete', [accountID])
            await apiRequest(page, '/api/account/batch/delete', {
              method: 'POST',
              headers: { 'X-Security-Proof': proof },
              data: { ids: [accountID] },
            })
          } catch (error) {
            failures.push(error)
          }
        }
        for (const user of createdUsers) {
          try {
            const proof = await apiRequest<{ proof_token: string }>(
              page,
              '/api/verify',
              {
                method: 'POST',
                data: {
                  scope: 'admin.user.delete',
                  context: { user_id: user.id },
                  method: 'password',
                  password:
                    process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
                },
              }
            )
            expect(proof.data?.proof_token).toBeTruthy()
            await apiRequest(page, `/api/user/${user.id}`, {
              method: 'DELETE',
              headers: { 'X-Security-Proof': proof.data!.proof_token },
            })
          } catch (error) {
            failures.push(error)
          }
        }
        expect(failures).toEqual([])
      }
    })

    test(`accounts search filters pagination and session revocation at ${width} in ${theme}`, async ({
      page,
    }) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => {
        localStorage.setItem('theme', mode)
      }, theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      const prefix = `e2e-account-list-${width}-${theme}-`
      const fixture = Array.from({ length: 21 }, (_, index) => ({
        name: `${prefix}${String(index).padStart(2, '0')}`,
        platform: index < 12 ? 'anthropic' : 'openai',
        type: 'apikey',
        credentials: { api_key: 'synthetic-list-only-key' },
        concurrency: 3,
        priority: index,
        expires_at: 1900000000,
        auto_pause_on_expired: false,
      }))
      const imported = await apiRequest<{ account_created: number }>(
        page,
        '/api/account/import',
        {
          method: 'POST',
          data: {
            type: 'sub2api-data',
            version: 1,
            exported_at: '2026-01-02T03:04:05Z',
            proxies: [],
            accounts: fixture,
          },
        }
      )
      expect(imported.data?.account_created).toBe(21)
      const listed = await apiRequest<{
        items: { id: number; name: string }[]
      }>(page, '/api/account/', { params: { keyword: prefix, page_size: 100 } })
      const items = listed.data?.items ?? []
      expect(items).toHaveLength(21)
      const ids = items.map((item) => item.id)
      let revoked = false
      try {
        await page.goto(
          `/accounts?filter=${encodeURIComponent(prefix)}&pageSize=10`
        )
        const rowRole = width === 390 ? 'group' : 'row'
        const first = items.find((item) => item.name === fixture[0].name)!
        const secondPage = items.find((item) => item.name === fixture[10].name)!
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${first.id}: ${first.name}`,
            exact: true,
          })
        ).toBeVisible()
        await page
          .getByRole('button', { name: 'Go to next page', exact: true })
          .click()
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${secondPage.id}: ${secondPage.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${first.id}: ${first.name}`,
            exact: true,
          })
        ).toHaveCount(0)
        await page
          .getByRole('button', { name: 'Platform', exact: true })
          .click()
        await page.getByRole('option', { name: 'Codex', exact: true }).click()
        await page.keyboard.press('Escape')
        const codex = items.find((item) => item.name === fixture[12].name)!
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${codex.id}: ${codex.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${first.id}: ${first.name}`,
            exact: true,
          })
        ).toHaveCount(0)
        await expect(
          page.getByRole('button', { name: 'Go to next page', exact: true })
        ).toBeDisabled()
        const search = page.getByPlaceholder('Filter by name...', {
          exact: true,
        })
        await search.fill(`${prefix}missing`)
        await expect(
          page.getByText('No accounts found', { exact: true })
        ).toBeVisible()
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await search.fill(fixture[20].name)
        const last = items.find((item) => item.name === fixture[20].name)!
        const lastRow = page.getByRole(rowRole, {
          name: `Details #${last.id}: ${last.name}`,
          exact: true,
        })
        await expect(lastRow).toBeVisible()
        await lastRow.getByText(last.name, { exact: true }).click()
        const details = page.getByRole('dialog', {
          name: 'Account details',
          exact: true,
        })
        await expect(
          details.getByText('Expires at', { exact: true }).locator('..')
        ).toContainText('2030-03-17')
        await expect(
          details
            .getByText('Pause on account expiry', { exact: true })
            .locator('..')
        ).toContainText('Disabled')
        await page.keyboard.press('Escape')
        const sessions = await apiRequest<{ sid: string; current: boolean }[]>(
          page,
          '/api/user/sessions'
        )
        const current = sessions.data?.find((session) => session.current)
        expect(current).toBeDefined()
        const headers = await sessionHeaders(page)
        await apiRequest(page, `/api/user/sessions/${current!.sid}`, {
          method: 'DELETE',
        })
        revoked = true
        const denied = await page.request.get('/api/account/', { headers })
        expect(denied.status()).toBe(401)
        expect(await denied.text()).not.toContain('credentials_masked')
        await denied.dispose()
        await page.reload()
        await expect(page).toHaveURL(/\/sign-in(?:[/?#]|$)/)
        await expect(page.getByText(last.name, { exact: true })).toHaveCount(0)
      } finally {
        if (revoked) await loginAsRoot(page)
        const cleanup = await accountProof(page, 'delete', ids)
        await apiRequest(page, '/api/account/batch/delete', {
          method: 'POST',
          headers: { 'X-Security-Proof': cleanup },
          data: { ids },
        })
      }
    })

    test(`accounts metadata single and batch edits with filters reload hide restore and scheduler state at ${width} in ${theme}`, async ({
      page,
    }, testInfo) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript((mode) => {
        localStorage.setItem('theme', mode)
      }, theme)
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      const prefix = `e2e-meta-${width}-${theme}-`
      const groupName = `${prefix}group`
      const fixture = [
        { name: `${prefix}pinned`, priority: 0 },
        { name: `${prefix}plain`, priority: 0 },
        { name: `${prefix}grouped`, priority: 7 },
      ]
      const imported = await apiRequest<{ account_created: number }>(
        page,
        '/api/account/import',
        {
          method: 'POST',
          data: {
            type: 'sub2api-data',
            version: 1,
            exported_at: '2026-01-02T03:04:05Z',
            proxies: [],
            accounts: fixture.map(({ name, priority }) => ({
              name,
              platform: 'anthropic',
              type: 'apikey',
              credentials: { api_key: 'synthetic-meta-only-key' },
              concurrency: 3,
              priority,
              expires_at: 1900000000,
              auto_pause_on_expired: false,
            })),
          },
        }
      )
      expect(imported.data?.account_created).toBe(3)
      const listed = await apiRequest<{
        items: { id: number; name: string; priority: number; status: number }[]
      }>(page, '/api/account/', { params: { keyword: prefix, page_size: 100 } })
      const items = listed.data?.items ?? []
      expect(items).toHaveLength(3)
      const [pinnedItem, plainItem, groupedItem] = fixture.map((entry) =>
        items.find((item) => item.name === entry.name)!
      )
      expect(pinnedItem.priority).toBe(0)
      expect(plainItem.priority).toBe(0)
      const ids = items.map((item) => item.id)
      const rowRole = width === 390 ? 'group' : 'row'
      const rowOf = (item: { id: number; name: string }) =>
        page.getByRole(rowRole, {
          name: `Details #${item.id}: ${item.name}`,
          exact: true,
        })
      const expectedState = () =>
        new Map(
          ids.map((id) => {
            const item = items.find((entry) => entry.id === id)!
            return [
              id,
              { priority: item.priority, status: item.status, concurrency: 3 },
            ]
          })
        )
      const readNativeState = async () => {
        const again = await apiRequest<{
          items: {
            id: number
            name: string
            priority: number
            status: number
            concurrency: number
          }[]
        }>(page, '/api/account/', {
          params: { keyword: prefix, page_size: 100 },
        })
        expect(
          again.data?.items.map((item) => [
            item.id,
            {
              priority: item.priority,
              status: item.status,
              concurrency: item.concurrency,
            },
          ])
        ).toEqual([...expectedState()])
      }
      try {
        await page.goto(`/accounts?filter=${encodeURIComponent(prefix)}`)
        // Rule 9: at 390 the list has no table header and never scrolls
        // sideways; every row is a single-column card.
        if (width === 390) {
          await expect(page.getByRole('columnheader')).toHaveCount(0)
          expect(
            await page.evaluate(
              () => document.documentElement.scrollWidth <= innerWidth
            )
          ).toBe(true)
        }
        const pinnedRow = rowOf(pinnedItem)
        await expect(pinnedRow).toBeVisible()
        const pinButton = pinnedRow.getByRole('button', {
          name: `More actions for ${pinnedItem.name}`,
          exact: true,
        })
        await expect(pinButton).toHaveAttribute(
          'aria-label',
          `More actions for ${pinnedItem.name}`
        )
        await expect(pinButton).toHaveText('')
        await expect(
          pinnedRow.getByRole('button', {
            name: `Refresh usage for ${pinnedItem.name}`,
            exact: true,
          })
        ).toHaveAttribute('aria-label', `Refresh usage for ${pinnedItem.name}`)
        if (width === 390) {
          // Rule 9: card rows are one column — checkboxes, title, status, the
          // icon-only actions and usage all stay inside the card width.
          const cardBox = (await pinnedRow.boundingBox())!
          expect(cardBox.width).toBeLessThanOrEqual(width)
          expect(cardBox.x).toBeGreaterThanOrEqual(0)
          expect(cardBox.x + cardBox.width).toBeLessThanOrEqual(width)
          expect(
            await pinnedRow.evaluate(
              (element) => element.scrollWidth <= element.clientWidth
            )
          ).toBe(true)
          // An API key has no usage to show; its status stays inside the card.
          const status = pinnedRow.getByText('Healthy', { exact: true })
          await expect(status).toBeVisible()
          const statusBox = (await status.boundingBox())!
          expect(statusBox.width).toBeGreaterThan(0)
          expect(statusBox.x + statusBox.width).toBeLessThanOrEqual(
            cardBox.x + cardBox.width
          )
          const checkboxBox = (await pinnedRow
            .getByRole('checkbox')
            .first()
            .boundingBox())!
          const moreBox = (await pinButton.boundingBox())!
          expect(checkboxBox.x).toBeGreaterThanOrEqual(cardBox.x)
          expect(moreBox.x + moreBox.width).toBeLessThanOrEqual(
            cardBox.x + cardBox.width
          )
        }

        // Single-row pin toggle: sparse patch, explicit priority=0 preserved.
        const pinResponse = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              '/api/account/credentials/metadata' &&
            response.request().method() === 'PATCH'
        )
        await openRowMore(page, pinnedRow, pinnedItem.name)
        await page.getByRole('menuitem', { name: 'Pin', exact: true }).click()
        const pinBody = (await pinResponse).request().postDataJSON() as Record<
          string,
          unknown
        >
        expect(pinBody).toEqual({
          items: [{ kind: 'local', account_id: pinnedItem.id }],
          pinned: true,
        })
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth
          )
        ).toBe(true)
        // Pinned is a small icon in the Account cell; the row toggle lives in
        // the More menu and reads Unpin once the row is pinned.
        await expect(
          pinnedRow.getByRole('img', { name: 'Pinned', exact: true })
        ).toBeVisible()
        await openRowMore(page, pinnedRow, pinnedItem.name)
        await expect(
          page.getByRole('menuitem', { name: 'Unpin', exact: true })
        ).toBeVisible()
        await page.keyboard.press('Escape')

        // Single-row group edit.
        const groupResponse = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              '/api/account/credentials/metadata' &&
            response.request().method() === 'PATCH'
        )
        await openRowMore(page, pinnedRow, pinnedItem.name)
        await page
          .getByRole('menuitem', { name: 'Change group', exact: true })
          .click()
        const groupDialog = page.getByRole('dialog', {
          name: 'Change group',
          exact: true,
        })
        await groupDialog
          .getByLabel('Group name', { exact: true })
          .fill(groupName)
        await groupDialog
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        const groupBody = (await groupResponse)
          .request()
          .postDataJSON() as Record<string, unknown>
        expect(groupBody).toEqual({
          items: [{ kind: 'local', account_id: pinnedItem.id }],
          group_name: groupName,
        })
        await expect(groupDialog).toHaveCount(0)
        await expect(
          pinnedRow.getByText(groupName, { exact: true })
        ).toBeVisible()

        // Reload: pin and group survive; the server list carries the same metadata.
        await page.reload()
        const reloadedRow = rowOf(pinnedItem)
        await expect(reloadedRow).toBeVisible()
        await expect(
          reloadedRow.getByText(groupName, { exact: true })
        ).toBeVisible()
        await expect(
          reloadedRow.getByRole('img', { name: 'Pinned', exact: true })
        ).toBeVisible()
        await openRowMore(page, reloadedRow, pinnedItem.name)
        await expect(
          page.getByRole('menuitem', { name: 'Unpin', exact: true })
        ).toBeVisible()
        await page.keyboard.press('Escape')
        const refreshed = await apiRequest<{
          items: {
            id?: number
            kind: string
            row_id?: string
            pinned: boolean
            hidden: boolean
            group_name: string
            tags: string[]
            account?: { id: number; priority: number }
          }[]
        }>(page, '/api/account/credentials', {
          params: { keyword: prefix, page_size: 100 },
        })
        const pinnedCredential = refreshed.data?.items.find(
          (item) => item.kind === 'local' && item.account?.id === pinnedItem.id
        )
        expect(pinnedCredential).toMatchObject({
          kind: 'local',
          pinned: true,
          hidden: false,
          group_name: groupName,
          tags: [],
        })
        expect(pinnedCredential?.account?.priority).toBe(0)

        // The visibility filter trigger carries the selected option name once
        // the filter is active, so locate it by its selected state.
        const visibilityTrigger = () =>
          page.locator('button[aria-haspopup]', { hasText: /Visibility/ })
        const visibilityControl = () =>
          page.getByRole('button', { name: /Visibility/ })
        // Hide one row: default list excludes it, "All" shows it again, "Hidden" shows only hidden rows.
        await openRowMore(page, reloadedRow, pinnedItem.name)
        await page.getByRole('menuitem', { name: 'Hide', exact: true }).click()
        await expect(reloadedRow).toHaveCount(0)
        await showMoreFilters(page)
        await visibilityControl().click()
        await page.getByRole('option', { name: 'All', exact: true }).click()
        await page.keyboard.press('Escape')
        // The hidden row is visible again under "All" and can still be restored.
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(visibilityTrigger()).toContainText('All')
        await visibilityControl().click()
        await page
          .getByRole('option', { name: 'Hidden from list', exact: true })
          .click()
        await page.keyboard.press('Escape')
        await expect(visibilityTrigger()).toContainText('Hidden from list')
        const hiddenOnlyRow = page.getByRole(rowRole, {
          name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
          exact: true,
        })
        await expect(hiddenOnlyRow).toBeVisible()
        await expect(rowOf(plainItem)).toHaveCount(0)
        await expect(rowOf(groupedItem)).toHaveCount(0)

        // Restore the row: it leaves the Hidden-only view and reappears in the default list.
        const restoreResponse = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              '/api/account/credentials/metadata' &&
            response.request().method() === 'PATCH'
        )
        await openRowMore(page, hiddenOnlyRow, pinnedItem.name)
        await page
          .getByRole('menuitem', { name: 'Restore', exact: true })
          .click()
        const restoreBody = (await restoreResponse)
          .request()
          .postDataJSON() as Record<string, unknown>
        expect(restoreBody).toEqual({
          items: [{ kind: 'local', account_id: pinnedItem.id }],
          hidden: false,
        })
        await page.keyboard.press('Escape')
        await expect(hiddenOnlyRow).toHaveCount(0)
        await visibilityControl().click()
        await page.getByRole('option', { name: 'Visible', exact: true }).click()
        await page.keyboard.press('Escape')
        const visibleAgain = page.getByRole(rowRole, {
          name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
          exact: true,
        })
        await expect(visibleAgain).toBeVisible()
        await expect(
          visibleAgain.getByRole('img', { name: 'Pinned', exact: true })
        ).toBeVisible()

        // Single batch edit of tags across pinned + grouped rows (one request, one explicit list).
        const batchTagValue = `${prefix}tag`
        await visibleAgain.getByRole('checkbox').check()
        await rowOf(groupedItem).getByRole('checkbox').check()
        const bulk = page.getByRole('toolbar', {
          name: 'Bulk actions for 2 selected records',
          exact: true,
        })
        await attachPage(page, testInfo, `accounts-bulk-${width}-${theme}`)
        await bulk.getByRole('button', { name: 'More', exact: true }).click()
        await page
          .getByRole('menuitem', { name: 'Edit tags', exact: true })
          .click()
        const tagsDialog = page.getByRole('dialog', {
          name: 'Edit tags',
          exact: true,
        })
        await expect(
          tagsDialog.getByText('Applies to 2 selected accounts.', {
            exact: true,
          })
        ).toBeVisible()
        await expect(
          tagsDialog.getByLabel('Tag item 1', { exact: true })
        ).toHaveCount(0)
        await tagsDialog
          .getByRole('button', { name: 'Add tag', exact: true })
          .click()
        await tagsDialog
          .getByLabel('Tag item 1', { exact: true })
          .fill(batchTagValue)
        const tagsResponse = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              '/api/account/credentials/metadata' &&
            response.request().method() === 'PATCH'
        )
        await tagsDialog
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        const tagsBody = (await tagsResponse)
          .request()
          .postDataJSON() as Record<string, unknown>
        expect(tagsBody).toEqual({
          items: [
            { kind: 'local', account_id: pinnedItem.id },
            { kind: 'local', account_id: groupedItem.id },
          ],
          tags: [batchTagValue],
        })
        expect(tagsBody).not.toHaveProperty('priority')
        expect(tagsBody).not.toHaveProperty('weight')
        await expect(tagsDialog).toHaveCount(0)
        const taggedPinnedRow = page.getByRole(rowRole, {
          name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
          exact: true,
        })
        const taggedGroupedRow = page.getByRole(rowRole, {
          name: `Details #${groupedItem.id}: ${groupedItem.name}`,
          exact: true,
        })
        if (width === 390) {
          await expect(
            taggedPinnedRow.getByText(batchTagValue, { exact: true })
          ).toBeVisible()
        } else {
          // A list row keeps one badge, here the group; the rest open from it.
          await taggedPinnedRow
            .getByRole('button', { name: 'Show all tags', exact: true })
            .click()
          await expect(
            page
              .locator('[data-slot=popover-content]')
              .getByText(batchTagValue, { exact: true })
          ).toBeVisible()
          await page.keyboard.press('Escape')
        }
        await expect(
          taggedGroupedRow.getByText(batchTagValue, { exact: true })
        ).toBeVisible()
        await expect(
          rowOf(plainItem).getByText(batchTagValue, { exact: true })
        ).toHaveCount(0)

        // Single batch group edit over the same two rows.
        await taggedPinnedRow.getByRole('checkbox').check()
        await taggedGroupedRow.getByRole('checkbox').check()
        await page
          .getByRole('toolbar', {
            name: 'Bulk actions for 2 selected records',
            exact: true,
          })
          .getByRole('button', { name: 'More', exact: true })
          .click()
        await page
          .getByRole('menuitem', { name: 'Change group', exact: true })
          .click()
        const batchGroupDialog = page.getByRole('dialog', {
          name: 'Change group',
          exact: true,
        })
        await batchGroupDialog
          .getByLabel('Group name', { exact: true })
          .fill(groupName)
        const batchGroupResponse = page.waitForResponse(
          (response) =>
            new URL(response.url()).pathname ===
              '/api/account/credentials/metadata' &&
            response.request().method() === 'PATCH'
        )
        await batchGroupDialog
          .getByRole('button', { name: 'Save changes', exact: true })
          .click()
        const batchGroupBody = (await batchGroupResponse)
          .request()
          .postDataJSON() as Record<string, unknown>
        expect(batchGroupBody).toEqual({
          items: [
            { kind: 'local', account_id: pinnedItem.id },
            { kind: 'local', account_id: groupedItem.id },
          ],
          group_name: groupName,
        })
        await expect(batchGroupDialog).toHaveCount(0)
        await page
          .getByRole('toolbar', {
            name: 'Bulk actions for 2 selected records',
            exact: true,
          })
          .getByRole('button', { name: 'Clear selection', exact: true })
          .click()

        // Toolbar filters hit the server with the expected query keys.
        const groupFilter = page.waitForRequest(
          (request) =>
            new URL(request.url()).pathname === '/api/account/credentials' &&
            new URL(request.url()).searchParams.get('group_name') === groupName
        )
        await page.getByRole('button', { name: 'Group', exact: true }).click()
        await page.getByRole('option', { name: groupName, exact: true }).click()
        await page.keyboard.press('Escape')
        await groupFilter
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${groupedItem.id}: ${groupedItem.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(rowOf(plainItem)).toHaveCount(0)
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(rowOf(plainItem)).toBeVisible()
        await showMoreFilters(page)
        await page.getByRole('button', { name: 'Pinned', exact: true }).click()
        const pinnedOption = page.getByRole('option', {
          name: 'Pinned',
          exact: true,
        })
        const pinnedFilter = page.waitForRequest(
          (request) =>
            new URL(request.url()).pathname === '/api/account/credentials' &&
            new URL(request.url()).searchParams.get('pinned') === 'true'
        )
        await pinnedOption.click()
        await page.keyboard.press('Escape')
        await pinnedFilter
        await expect(
          page.getByRole(rowRole, {
            name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
            exact: true,
          })
        ).toBeVisible()
        await expect(rowOf(plainItem)).toHaveCount(0)
        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(rowOf(plainItem)).toBeVisible()

        // Scheduler state (explicit priority=0, status, concurrency) survives every metadata write.
        await readNativeState()
        await page.reload()
        await expect(
          page
            .getByRole(rowRole, {
              name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
              exact: true,
            })
            .getByText(groupName, { exact: true })
        ).toBeVisible()
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth
          )
        ).toBe(true)
        if (width === 390) {
          // Reload keeps the single-column card layout: no table header and no
          // horizontal scroll.
          await expect(page.getByRole('columnheader')).toHaveCount(0)
          await expect(
            page.getByRole('button', {
              name: `More actions for ${pinnedItem.name}`,
              exact: true,
            })
          ).toHaveAttribute('aria-label', `More actions for ${pinnedItem.name}`)
          const reloadedCard = (await page
            .getByRole(rowRole, {
              name: `Details #${pinnedItem.id}: ${pinnedItem.name}`,
              exact: true,
            })
            .boundingBox())!
          expect(reloadedCard.width).toBeLessThanOrEqual(width)
          expect(reloadedCard.x + reloadedCard.width).toBeLessThanOrEqual(width)
        }
      } finally {
        const cleanup = await accountProof(page, 'delete', ids)
        await apiRequest(page, '/api/account/batch/delete', {
          method: 'POST',
          headers: { 'X-Security-Proof': cleanup },
          data: { ids },
        })
      }
    })
  }
}
