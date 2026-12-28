import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Download, Page } from '@playwright/test'

import { addCredential, openAccountExport } from './helpers/accounts'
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
  if (!result.data?.proof_token)
    throw new Error('Account fixture verification failed')
  return result.data.proof_token
}

async function verifyCredentialAction(
  page: Page,
  interactive: boolean
): Promise<void> {
  const verification = page.getByRole('dialog').filter({
    has: page
      .getByLabel('Password', { exact: true })
      .and(page.locator('input')),
  })
  if (!interactive) {
    await expect(verification).toHaveCount(0)
    return
  }
  await expect(verification).toBeVisible()
  await verification
    .getByLabel('Password', { exact: true })
    .and(page.locator('input'))
    .fill(process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!')
  const proof = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/api/verify' &&
      request.method() === 'POST'
  )
  await expect(
    verification.getByRole('button', { name: 'Verify', exact: true })
  ).toBeEnabled()
  await verification
    .getByRole('button', { name: 'Verify', exact: true })
    .click()
  // Frozen v3 overrides v1/v2: selected IDs belong to the attachment query,
  // never to either source-file proof context.
  const request = await proof
  expect(request.postDataJSON().scope).toBe('admin.account.manage')
  expect(request.postDataJSON().context).toEqual({
    action: 'export-credentials',
    ids: [],
  })
  await expect(verification).toHaveCount(0)
}

async function downloadBytes(download: Download): Promise<Buffer> {
  const stream = await download.createReadStream()
  if (!stream)
    throw new Error('The credential attachment stream was not returned')
  const chunks: Buffer[] = []
  for await (const chunk of stream) chunks.push(Buffer.from(chunk))
  return Buffer.concat(chunks)
}

for (const width of [1440, 390]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`credential files import and verified source downloads at ${width} in ${theme}`, async ({
      page,
    }) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.addInitScript(
        (mode) => localStorage.setItem('theme', mode),
        theme
      )
      await page.emulateMedia({ colorScheme: theme })
      await loginAsRoot(page)
      await page.route(
        /\/api\/account\/batch\/refresh-usage(?:\?.*)?$/,
        (route) => route.fulfill({ json: { success: true, data: [] } })
      )
      const prefix = `credential-${width}-${theme}-${randomUUID().slice(0, 8)}`
      const ids: number[] = []
      try {
        await page.goto('/accounts')
        await addCredential(page, 'Import accounts')
        let dialog = page.getByRole('dialog', {
          name: 'Import accounts',
          exact: true,
        })
        await dialog
          .getByRole('combobox', { name: 'Import source', exact: true })
          .selectOption('cliproxy-auth-files')
        await dialog
          .getByLabel('Credential files', { exact: true })
          .setInputFiles([
            {
              name: `${prefix}-one.json`,
              mimeType: 'application/json',
              buffer: Buffer.from(
                '{"type":"claude","access_token":"synthetic-one","large":9007199254740993}'
              ),
            },
            {
              name: `${prefix}-two.json`,
              mimeType: 'application/json',
              buffer: Buffer.from(
                '{"type":"codex","access_token":"synthetic-two","account_id":"synthetic-id"}'
              ),
            },
          ])
        await expect(
          dialog.getByText('2 files selected', { exact: true })
        ).toBeVisible()
        await dialog
          .getByRole('button', { name: 'Import credential files', exact: true })
          .click()
        await expect(dialog.getByRole('status')).toContainText(
          'Imported 2 credentials; 0 failed'
        )
        await expect(dialog).not.toContainText('synthetic-one')
        await expect(dialog).not.toContainText(`${prefix}-one.json`)
        await dialog
          .locator('[data-slot=dialog-footer]')
          .getByRole('button', { name: 'Close', exact: true })
          .click()

        const listed = await apiRequest<{
          items: { id: number; name: string }[]
        }>(page, '/api/account/', {
          params: { keyword: prefix, page_size: 100 },
        })
        const accounts = listed.data?.items ?? []
        ids.push(...accounts.map((account) => account.id))
        expect(accounts).toHaveLength(2)
        await page.goto(`/accounts?filter=${encodeURIComponent(prefix)}`)
        for (const account of accounts) {
          const row = page.getByRole(width === 390 ? 'group' : 'row', {
            name: `Details #${account.id}: ${account.name}`,
            exact: true,
          })
          await row.getByRole('checkbox').check()
        }
        await openAccountExport(page)
        const exportDialog = page.getByRole('dialog', {
          name: 'Export credential files',
          exact: true,
        })
        await exportDialog
          .getByRole('combobox', {
            name: 'Credential export format',
            exact: true,
          })
          .selectOption('cliproxy-auth-files')
        await exportDialog
          .getByRole('button', { name: 'Export credentials', exact: true })
          .click()
        const confirmation = page.getByRole('alertdialog', {
          name: 'Export account credentials?',
          exact: true,
        })
        // Cancel secret disclosure without requesting any proof or attachment.
        const downloads: Download[] = []
        page.on('download', (download) => downloads.push(download))
        await confirmation
          .getByRole('button', { name: 'Cancel', exact: true })
          .click()
        await expect(exportDialog.getByRole('combobox')).toHaveValue(
          'cliproxy-auth-files'
        )
        expect(downloads).toHaveLength(0)
        await exportDialog
          .getByRole('button', { name: 'Export credentials', exact: true })
          .click()
        const download = page.waitForEvent('download')
        const request = page.waitForRequest(
          (item) =>
            new URL(item.url()).pathname === '/api/account/export/credentials'
        )
        await confirmation
          .getByRole('button', { name: 'Download', exact: true })
          .click()
        await verifyCredentialAction(page, true)
        const query = new URL((await request).url()).searchParams
        expect(query.get('source')).toBe('cliproxy-auth-files')
        expect(query.get('ids')).toBe([...ids].sort((a, b) => a - b).join(','))
        const attachment = await download
        expect(attachment.suggestedFilename()).toMatch(/\.zip$/)
        expect(
          (await downloadBytes(attachment)).subarray(0, 2).toString()
        ).toBe('PK')
        await expect(exportDialog).toHaveCount(0)
        expect(downloads).toHaveLength(1)

        await addCredential(page, 'Import accounts')
        dialog = page.getByRole('dialog', {
          name: 'Import accounts',
          exact: true,
        })
        await dialog
          .getByRole('combobox', { name: 'Import source', exact: true })
          .selectOption('native-account-json')
        await expect(
          dialog.getByLabel('Credential files', { exact: true })
        ).toHaveAttribute('accept', '.json,application/json')
        await expect(
          dialog.getByLabel('Credential files', { exact: true })
        ).not.toHaveAttribute('multiple')
        await dialog
          .getByLabel('Credential files', { exact: true })
          .setInputFiles({
            name: 'native.json',
            mimeType: 'application/json',
            buffer: Buffer.from(
              JSON.stringify({
                name: `${prefix}-native`,
                platform: 'anthropic',
                type: 'apikey',
                credentials: { api_key: 'synthetic-native' },
                concurrency: 0,
                schedulable: false,
              })
            ),
          })
        await dialog
          .getByRole('button', { name: 'Import credential files', exact: true })
          .click()
        await expect(dialog.getByRole('status')).toContainText(
          'Imported 1 credentials; 0 failed'
        )
        await dialog
          .locator('[data-slot=dialog-footer]')
          .getByRole('button', { name: 'Close', exact: true })
          .click()
        const nativeRows = await apiRequest<{
          items: { id: number; name: string }[]
        }>(page, '/api/account/', { params: { keyword: `${prefix}-native` } })
        const native = nativeRows.data?.items[0]
        expect(native).toBeDefined()
        ids.push(native!.id)
        await page.goto(
          `/accounts?filter=${encodeURIComponent(`${prefix}-native`)}`
        )
        await openAccountExport(page)
        await page
          .getByRole('combobox', {
            name: 'Credential export format',
            exact: true,
          })
          .selectOption('native-account-json')
        await page
          .getByRole('button', { name: 'Export credentials', exact: true })
          .click()
        const nativeDownload = page.waitForEvent('download')
        await page
          .getByRole('alertdialog')
          .getByRole('button', { name: 'Download', exact: true })
          .click()
        await verifyCredentialAction(page, false)
        const nativeJSON = JSON.parse(
          (await downloadBytes(await nativeDownload)).toString()
        ) as Record<string, unknown>
        expect(nativeJSON).toMatchObject({
          name: `${prefix}-native`,
          credentials: { api_key: 'synthetic-native' },
          concurrency: 0,
          schedulable: false,
        })
        expect(
          await page.evaluate(
            () => document.documentElement.scrollWidth <= innerWidth
          )
        ).toBe(true)
        // The document must fit its own viewport at both widths.
        expect(
          await page.evaluate(() => document.documentElement.scrollWidth)
        ).toBeLessThanOrEqual(width)
      } finally {
        // Include already-created rows even if a later assertion interrupted the
        // success path; fixture cleanup uses a separate legacy delete proof.
        const remaining = await apiRequest<{ items: { id: number }[] }>(
          page,
          '/api/account/',
          { params: { keyword: prefix, page_size: 100 } }
        )
        const cleanupIDs = [
          ...new Set([
            ...ids,
            ...(remaining.data?.items ?? []).map((item) => item.id),
          ]),
        ].sort((a, b) => a - b)
        if (cleanupIDs.length) {
          const proof = await accountProof(page, 'delete', cleanupIDs)
          await apiRequest(page, '/api/account/batch/delete', {
            method: 'POST',
            headers: { 'X-Security-Proof': proof },
            data: { ids: cleanupIDs },
          })
        }
      }
    })
  }
}

test('credential source ZIP rejection, verification cancellation and failed download retry stay isolated', async ({
  page,
}) => {
  await loginAsRoot(page)
  const proofs: string[] = []
  const exports: string[] = []
  const downloads: Download[] = []
  let releaseLate!: () => void
  let finishLate!: () => void
  let enterLate!: () => void
  const lateResponse = new Promise<void>((resolve) => {
    releaseLate = resolve
  })
  const lateFinished = new Promise<void>((resolve) => {
    finishLate = resolve
  })
  const lateEntered = new Promise<void>((resolve) => {
    enterLate = resolve
  })
  page.on('download', (download) => downloads.push(download))
  // The unified Accounts table lists from /api/account/credentials; the
  // legacy /api/account/ list shape no longer drives the page.
  await page.route(/\/api\/account\/credentials(?:\?.*)?$/, (route) =>
    route.fulfill({
      json: {
        success: true,
        data: {
          items: [
            {
              kind: 'local',
              row_id: 'local:4101',
              source_key: 'local',
              source_label: 'Local',
              name: 'Synthetic source account',
              platform: 'codearts',
              type: 'oauth',
              status: 'active',
              pinned: false,
              hidden: false,
              group_name: '',
              tags: [],
              account: {
                id: 4101,
                name: 'Synthetic source account',
                notes: '',
                platform: 'codearts',
                type: 'oauth',
                credentials_masked: {},
                extra: {},
                extra_json: '{}',
                proxy_id: null,
                proxy_pending: false,
                concurrency: 0,
                priority: 0,
                rate_multiplier: 1,
                status: 'active',
                error_message: '',
                schedulable: true,
                expires_at: 0,
                auto_pause_on_expired: false,
                usage_snapshot: null,
                usage_fetched_at: 1,
                created_time: 1,
                updated_time: 1,
              },
            },
          ],
          total: 1,
          page: 1,
          page_size: 20,
          groups: [],
          errors: [],
        },
      },
    })
  )
  await page.route('**/api/account/groups**', (route) =>
    route.fulfill({ json: { success: true, data: { items: [] } } })
  )
  await page.route('**/api/account/export/credentials**', async (route) => {
    exports.push(new URL(route.request().url()).searchParams.get('ids') ?? '')
    proofs.push(route.request().headers()['x-security-proof'] ?? '')
    if (exports.length === 1) {
      await route.fulfill({
        status: 400,
        json: { success: false, message: 'Invalid credential file' },
      })
      return
    }
    if (exports.length === 3) {
      enterLate()
      await lateResponse
      try {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          headers: {
            'content-disposition': 'attachment; filename="codearts-4101.json"',
          },
          body: '{"cloud_dragon_token":"synthetic-late-export"}',
        })
      } catch {
        // Aborting the browser request closes the route before fulfillment.
      } finally {
        finishLate()
      }
      return
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      headers: {
        'content-disposition': 'attachment; filename="codearts-4101.json"',
      },
      body: '{"cloud_dragon_token":"synthetic-export"}',
    })
  })
  await page.goto('/accounts')
  await addCredential(page, 'Import accounts')
  const importDialog = page.getByRole('dialog', {
    name: 'Import accounts',
    exact: true,
  })
  for (const source of ['native-account-json', 'cnb2api-panel', 'zcode2api']) {
    await importDialog.getByRole('combobox').selectOption(source)
    await importDialog
      .getByLabel('Credential files', { exact: true })
      .setInputFiles({
        name: 'not-supported.zip',
        mimeType: 'application/zip',
        buffer: Buffer.from('synthetic ZIP'),
      })
    await expect(importDialog.getByRole('alert')).toHaveText(
      'This file type is not supported for the selected source.'
    )
    await expect(
      importDialog.getByRole('button', {
        name: 'Import credential files',
        exact: true,
      })
    ).toBeDisabled()
  }
  await importDialog.getByRole('combobox').selectOption('cliproxy-auth-files')
  await expect(
    importDialog.getByLabel('Credential files', { exact: true })
  ).toHaveValue('')
  await importDialog
    .locator('[data-slot=dialog-footer]')
    .getByRole('button', { name: 'Close', exact: true })
    .click()
  await openAccountExport(page)
  let dialog = page.getByRole('dialog', {
    name: 'Export credential files',
    exact: true,
  })
  await dialog.getByRole('combobox').selectOption('codearts2api')
  await dialog
    .getByRole('button', { name: 'Export credentials', exact: true })
    .click()
  await page
    .getByRole('alertdialog')
    .getByRole('button', { name: 'Download', exact: true })
    .click()
  const verification = page.getByRole('dialog').filter({
    has: page
      .getByLabel('Password', { exact: true })
      .and(page.locator('input')),
  })
  await verification
    .getByRole('button', { name: 'Cancel', exact: true })
    .click()
  dialog = page.getByRole('dialog', {
    name: 'Export credential files',
    exact: true,
  })
  await expect(dialog.getByRole('combobox')).toHaveValue('codearts2api')
  expect(exports).toHaveLength(0)
  await dialog
    .getByRole('button', { name: 'Export credentials', exact: true })
    .click()
  await page
    .getByRole('alertdialog')
    .getByRole('button', { name: 'Download', exact: true })
    .click()
  await verifyCredentialAction(page, true)
  await expect(dialog.getByRole('alert')).toHaveText('Invalid credential file')
  expect(downloads).toHaveLength(0)
  const retried = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/api/account/export/credentials'
  )
  await dialog
    .getByRole('button', { name: 'Export credentials', exact: true })
    .click()
  const download = page.waitForEvent('download')
  await page
    .getByRole('alertdialog')
    .getByRole('button', { name: 'Download', exact: true })
    .click()
  await verifyCredentialAction(page, false)
  await retried
  expect((await download).suggestedFilename()).toBe('codearts-4101.json')
  await expect(dialog).toHaveCount(0)
  expect(exports).toEqual(['4101', '4101'])
  expect(proofs).toHaveLength(2)
  expect(proofs[0]).not.toBe('')
  expect(proofs[1]).not.toBe('')
  expect(proofs[1] !== proofs[0]).toBe(true)
  expect(downloads).toHaveLength(1)
  await openAccountExport(page)
  await page
    .getByRole('combobox', { name: 'Credential export format', exact: true })
    .selectOption('codearts2api')
  await page
    .getByRole('button', { name: 'Export credentials', exact: true })
    .click()
  const lateRequest = page.waitForRequest(
    (request) =>
      new URL(request.url()).pathname === '/api/account/export/credentials'
  )
  await page
    .getByRole('alertdialog')
    .getByRole('button', { name: 'Download', exact: true })
    .click()
  await verifyCredentialAction(page, false)
  await lateRequest
  await lateEntered
  expect(proofs).toHaveLength(3)
  expect(proofs[2]).not.toBe('')
  expect(new Set(proofs).size).toBe(3)
  await page
    .getByRole('dialog', { name: 'Export credential files', exact: true })
    .getByRole('button', { name: 'Cancel', exact: true })
    .click()
  await openAccountExport(page)
  await expect(
    page.getByRole('combobox', {
      name: 'Credential export format',
      exact: true,
    })
  ).toHaveValue('sub2api-data')
  releaseLate()
  await lateFinished
  expect(downloads).toHaveLength(1)
})
