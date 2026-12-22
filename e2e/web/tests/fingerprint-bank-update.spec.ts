import { expect, test, type Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

type BankStatus = {
  source: string
  built_at: string
  model_count: number
  bank_sha256: string
  detector_sha256: string
  directory_override: boolean
  disabled_reason?: string
  last_error?: string
  stored_bank_id?: number
}

type BankCheck = BankStatus & {
  up_to_date: boolean
  added_models: number
  removed_models: number
  latest?: BankStatus
}

const builtin: BankStatus = {
  source: 'builtin',
  built_at: '2026-11-19T05:26:09.347356+00:00',
  model_count: 75,
  bank_sha256: 'a'.repeat(64),
  detector_sha256: 'b'.repeat(64),
  directory_override: false,
}

const official: BankStatus = {
  source: 'official',
  built_at: '2026-12-22T02:55:47Z',
  model_count: 80,
  bank_sha256: 'c'.repeat(64),
  detector_sha256: 'd'.repeat(64),
  directory_override: false,
}

/** The console renders timestamps in the viewer's local time zone. */
function localStamp(iso: string): string {
  const date = new Date(iso)
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())} ${pad(date.getHours())}:${pad(date.getMinutes())}:${pad(date.getSeconds())}`
}

/**
 * The official release is stubbed at the browser boundary: the gateway's own
 * download, checksum and SDK load run in the backend tests. Here the console's
 * button, dialog, diff and refresh behavior is what gets exercised.
 */
async function stubBankApi(page: Page, options: { upToDate: boolean; initial?: BankStatus }) {
  let current: BankStatus = options.initial ?? builtin
  const calls = { check: 0, update: 0, reset: 0 }
  await page.route('**/api/option/fingerprint_bank**', async (route) => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (path === '/api/option/fingerprint_bank' && request.method() === 'GET') {
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true, data: current }) })
      return
    }
    if (path === '/api/option/fingerprint_bank/check' && request.method() === 'POST') {
      calls.check += 1
      const check: BankCheck = {
        ...current,
        up_to_date: options.upToDate,
        added_models: 7,
        removed_models: 2,
        latest: official,
      }
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true, data: check }) })
      return
    }
    if (path === '/api/option/fingerprint_bank/update' && request.method() === 'POST') {
      calls.update += 1
      if (request.postDataJSON()?.detector_sha256 !== official.detector_sha256) {
        await route.fulfill({ status: 409, contentType: 'application/json', body: JSON.stringify({ success: false, message: 'the published reference bank changed; check again before updating' }) })
        return
      }
      current = official
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true, data: current }) })
      return
    }
    if (path === '/api/option/fingerprint_bank/reset' && request.method() === 'POST') {
      calls.reset += 1
      current = builtin
      await route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ success: true, data: current }) })
      return
    }
    await route.fulfill({ status: 404, contentType: 'application/json', body: JSON.stringify({ success: false, message: 'not found' }) })
  })
  return calls
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000 },
  { name: 'mobile', width: 390, height: 844 },
] as const) {
  test.describe(`fingerprint bank update ${viewport.name}`, () => {
    test.use({ viewport: { width: viewport.width, height: viewport.height } })

    // The confirm dialog repeats the trigger's label, so every page-level
    // control is scoped to <main>: the dialog is portalled outside it.
    const pageAction = (page: Page, name: string) =>
      page.locator('main').getByRole('button', { name, exact: true })

    test('shows the active bank, confirms the published diff and keeps every control inside the viewport', async ({ page }, testInfo) => {
      await loginAsRoot(page)
      const calls = await stubBankApi(page, { upToDate: false })
      await page.goto('/service-status/fingerprint')

      const update = pageAction(page, 'Update fingerprint bank')
      await expect(update).toBeVisible()
      await expect(update).toBeEnabled()
      // The panel renders the summary as a paragraph; its definition list is
      // the nearest one, which stays unique even if a result card appears.
      const summary = page.getByText(/^Reference bank · Built-in · /)
      await expect(summary).toBeVisible()
      const facts = summary.locator('xpath=..').locator('dl')
      await expect(facts.locator('dt').filter({ hasText: 'Reference bank built' })).toBeVisible()
      await expect(facts.locator('dt').filter({ hasText: 'Reference models' })).toBeVisible()

      const updateBox = await update.boundingBox()
      expect(updateBox).not.toBeNull()
      expect(updateBox!.x + updateBox!.width).toBeLessThanOrEqual(viewport.width + 1)

      await update.click()
      const dialog = page.getByRole('alertdialog')
      await expect(dialog).toBeVisible()
      // The page behind the dialog keeps its own definition list, so the diff
      // values are scoped to the dialog.
      const diffTerms = dialog.locator('dt')
      await expect(diffTerms.filter({ hasText: 'Added models' })).toBeVisible()
      await expect(diffTerms.filter({ hasText: 'Removed models' })).toBeVisible()
      const diffValues = dialog.locator('dd')
      await expect(diffValues.getByText('7', { exact: true })).toBeVisible()
      await expect(diffValues.getByText('2', { exact: true })).toBeVisible()

      const dialogBox = await dialog.boundingBox()
      expect(dialogBox).not.toBeNull()
      expect(dialogBox!.x).toBeGreaterThanOrEqual(0)
      expect(dialogBox!.x + dialogBox!.width).toBeLessThanOrEqual(viewport.width + 1)

      const updated = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/option/fingerprint_bank/update' &&
        response.request().method() === 'POST'
      )
      await dialog.getByRole('button', { name: 'Update fingerprint bank', exact: true }).click()
      const answered = await updated
      expect(answered.ok()).toBe(true)
      expect(calls.update).toBe(1)
      expect(calls.check).toBe(1)
      await expect(dialog).toHaveCount(0)
      await expect(
        page.getByText(
          `Reference bank · Official · ${localStamp(official.built_at)} · 80 models`,
          { exact: true }
        )
      ).toBeVisible()
      await expect(pageAction(page, 'Use built-in bank')).toBeVisible()

      await page.screenshot({ path: testInfo.outputPath(`fingerprint-bank-${viewport.width}.png`), fullPage: true })
    })

    test('reports an up-to-date bank without confirming and can restore the built-in bank', async ({ page }) => {
      await loginAsRoot(page)
      const calls = await stubBankApi(page, { upToDate: true, initial: official })
      await page.goto('/service-status/fingerprint')

      await pageAction(page, 'Update fingerprint bank').click()
      await expect(page.getByText('The fingerprint reference bank is already up to date', { exact: true })).toBeVisible()
      await expect(page.getByRole('alertdialog')).toHaveCount(0)
      expect(calls.update).toBe(0)

      await pageAction(page, 'Use built-in bank').click()
      const resetDialog = page.getByRole('alertdialog')
      await expect(resetDialog).toBeVisible()
      await resetDialog.getByRole('button', { name: 'Use built-in bank', exact: true }).click()
      await expect(page.getByText('Restored the built-in fingerprint reference bank', { exact: true })).toBeVisible()
      await expect(pageAction(page, 'Use built-in bank')).toHaveCount(0)
      expect(calls.reset).toBe(1)
    })
  })
}

test('a non-root administrator never sees the bank controls', async ({ page }) => {
  await loginAsRoot(page)
  await page.route('**/api/user/self', async (route) => {
    const response = await route.fetch()
    const body = (await response.json()) as { success: boolean; data: Record<string, unknown> }
    if (body.success && body.data) {
      body.data.role = 70
      body.data.permissions = { admin_permissions: { channel: { read: true, operate: true } } }
    }
    await route.fulfill({ response, body: JSON.stringify(body) })
  })
  await page.goto('/service-status/fingerprint')
  await expect(page.getByRole('heading', { name: 'Channel fingerprint', exact: true })).toBeVisible()
  await expect(page.getByRole('button', { name: 'Update fingerprint bank', exact: true })).toHaveCount(0)
})
