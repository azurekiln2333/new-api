import { randomUUID } from 'node:crypto'
import path from 'node:path'

import { expect, test, type Locator, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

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

type BankTask = {
  task_id: string
  status: 'pending' | 'running' | 'succeeded' | 'failed'
  active: boolean
  error?: string
  created?: boolean
  bank_status?: BankStatus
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
 * button, popover, dialog, diff and background-task polling are what get
 * exercised.
 */
async function stubBankApi(
  page: Page,
  options: { upToDate: boolean; initial?: BankStatus }
) {
  let current: BankStatus = options.initial ?? builtin
  const calls = { check: 0, update: 0, reset: 0 }
  let task: BankTask | null = null
  // The task stays running until the test calls finish(), independent of how
  // many times the page polls it (the initial load also polls once).
  const finish = () => {
    if (task === null) throw new Error('no bank update task is running')
    current = official
    task = {
      task_id: task.task_id,
      status: 'succeeded',
      active: false,
      bank_status: current,
    }
  }
  await page.route('**/api/option/fingerprint_bank**', async (route) => {
    const request = route.request()
    const pathname = new URL(request.url()).pathname
    const method = request.method()
    if (pathname === '/api/option/fingerprint_bank' && method === 'GET') {
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: current }),
      })
      return
    }
    if (
      pathname === '/api/option/fingerprint_bank/check' &&
      method === 'POST'
    ) {
      calls.check += 1
      const check: BankCheck = {
        ...current,
        up_to_date: options.upToDate,
        added_models: 7,
        removed_models: 2,
        latest: official,
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: check }),
      })
      return
    }
    if (
      pathname === '/api/option/fingerprint_bank/update' &&
      method === 'POST'
    ) {
      calls.update += 1
      if (
        request.postDataJSON()?.detector_sha256 !== official.detector_sha256
      ) {
        await route.fulfill({
          status: 409,
          contentType: 'application/json',
          body: JSON.stringify({
            success: false,
            message:
              'the published reference bank changed; check again before updating',
          }),
        })
        return
      }
      // The queue answers at once; the download continues on the server.
      task = {
        task_id: 'task-1',
        status: 'running',
        active: true,
        created: true,
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: task }),
      })
      return
    }
    if (
      pathname === '/api/option/fingerprint_bank/update' &&
      method === 'GET'
    ) {
      if (task === null) {
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ success: true, data: null }),
        })
        return
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: task }),
      })
      return
    }
    if (
      pathname === '/api/option/fingerprint_bank/reset' &&
      method === 'POST'
    ) {
      calls.reset += 1
      current = builtin
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ success: true, data: current }),
      })
      return
    }
    await route.fulfill({
      status: 404,
      contentType: 'application/json',
      body: JSON.stringify({ success: false, message: 'not found' }),
    })
  })
  return { calls, finish }
}

// The confirm dialog repeats the page trigger's label, so every page-level
// control is scoped to <main>: the dialog is portalled outside it.
function pageAction(page: Page, name: string) {
  return page.locator('main').getByRole('button', { name, exact: true })
}

/** A rendered control must have a layout box before its bounds are asserted. */
async function layoutBox(locator: Locator, label: string) {
  const box = await locator.boundingBox()
  if (!box) throw new Error(`${label} has no layout box`)
  return box
}

/** Screenshots land in the handoff directory when one is configured. */
function screenshotPath(
  testInfo: { outputPath: (name: string) => string },
  name: string
) {
  const dir = process.env.E2E_FINGERPRINT_BANK_SHOT_DIR
  return dir ? path.join(dir, name) : testInfo.outputPath(name)
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000 },
  { name: 'mobile', width: 390, height: 844 },
] as const) {
  test.describe(`fingerprint bank update ${viewport.name}`, () => {
    test.use({ viewport: { width: viewport.width, height: viewport.height } })

    test('shows the active bank in the popover, confirms the diff and finishes the background update after leaving the page', async ({
      page,
    }, testInfo) => {
      await loginAsRoot(page)
      const { calls, finish } = await stubBankApi(page, { upToDate: false })
      await page.goto('/service-status/fingerprint')

      // The header row shows the bank once as a popover trigger, next to the
      // update button; nothing else repeats the build time or checksum there.
      const trigger = pageAction(page, 'Reference bank: Built-in')
      const update = pageAction(page, 'Update fingerprint bank')
      await expect(trigger).toBeVisible()
      await expect(trigger).toBeEnabled()
      await expect(update).toBeVisible()
      await expect(update).toBeEnabled()
      await expect(page.getByText(/^Reference bank · Built-in · /)).toHaveCount(
        0
      )
      await expect(
        page.getByText(builtin.bank_sha256.slice(0, 12))
      ).toHaveCount(0)

      await trigger.click()
      const popover = page.getByRole('dialog')
      await expect(popover).toBeVisible()
      await expect(
        popover.locator('dt').filter({ hasText: 'Reference bank built' })
      ).toBeVisible()
      await expect(
        popover.locator('dt').filter({ hasText: 'Reference models' })
      ).toBeVisible()
      await expect(
        popover.locator('dt').filter({ hasText: 'Bank checksum' })
      ).toBeVisible()
      await expect(
        popover.getByText(builtin.bank_sha256.slice(0, 12), { exact: true })
      ).toBeVisible()
      await expect(
        popover.getByText(
          'Results are ranked against the reference bank active when they were scored.',
          { exact: true }
        )
      ).toBeVisible()
      const triggerBox = await layoutBox(trigger, 'the bank trigger')
      const updateBox = await layoutBox(update, 'the update control')
      expect(updateBox.x + updateBox.width).toBeLessThanOrEqual(
        viewport.width + 1
      )
      expect(triggerBox.x).toBeGreaterThanOrEqual(0)
      await page.keyboard.press('Escape')
      await expect(popover).toHaveCount(0)

      await update.click()
      const dialog = page.getByRole('alertdialog')
      await expect(dialog).toBeVisible()
      const diffTerms = dialog.locator('dt')
      await expect(diffTerms.filter({ hasText: 'Added models' })).toBeVisible()
      await expect(
        diffTerms.filter({ hasText: 'Removed models' })
      ).toBeVisible()
      const diffValues = dialog.locator('dd')
      await expect(diffValues.getByText('7', { exact: true })).toBeVisible()
      await expect(diffValues.getByText('2', { exact: true })).toBeVisible()
      const dialogBox = await layoutBox(dialog, 'the confirmation dialog')
      expect(dialogBox.x).toBeGreaterThanOrEqual(0)
      expect(dialogBox.x + dialogBox.width).toBeLessThanOrEqual(
        viewport.width + 1
      )

      const queued = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname ===
            '/api/option/fingerprint_bank/update' &&
          response.request().method() === 'POST'
      )
      await dialog
        .getByRole('button', { name: 'Update fingerprint bank', exact: true })
        .click()
      const answered = await queued
      expect(answered.ok()).toBe(true)
      expect(calls.update).toBe(1)
      expect(calls.check).toBe(1)
      // The dialog is gone at once and the button reports the running task.
      await expect(dialog).toHaveCount(0)
      const updating = pageAction(page, 'Updating…')
      await expect(updating).toBeVisible()
      await expect(updating).toBeDisabled()
      await page.screenshot({
        path: screenshotPath(
          testInfo,
          `fingerprint-bank-updating-${viewport.width}.png`
        ),
        fullPage: true,
      })

      // Leaving the page and coming back still shows the running task,
      // because its state lives on the server.
      await page.goto('/service-status')
      await page.goto('/service-status/fingerprint')
      await expect(pageAction(page, 'Updating…')).toBeDisabled()
      await expect(pageAction(page, 'Reference bank: Built-in')).toBeVisible()

      // The test finishes the task; the button recovers, the bank switches and
      // the updated toast is shown exactly once.
      finish()
      await expect(updating).toHaveCount(0)
      await expect(pageAction(page, 'Update fingerprint bank')).toBeEnabled()
      await expect(pageAction(page, 'Reference bank: Official')).toBeVisible()
      const updatedToast = page.getByText(
        'Fingerprint reference bank updated',
        { exact: true }
      )
      await expect(updatedToast).toHaveCount(1)

      await pageAction(page, 'Reference bank: Official').click()
      const officialPopover = page.getByRole('dialog')
      await expect(
        officialPopover.locator('dt').filter({ hasText: 'Reference bank' })
      ).toBeVisible()
      await expect(
        officialPopover.getByText('Official', { exact: true })
      ).toBeVisible()
      await expect(
        officialPopover.getByText(localStamp(official.built_at), {
          exact: true,
        })
      ).toBeVisible()
      await expect(
        officialPopover.getByText('80', { exact: true })
      ).toBeVisible()
      await expect(
        officialPopover.getByRole('button', {
          name: 'Use built-in bank',
          exact: true,
        })
      ).toBeVisible()
      await page.keyboard.press('Escape')

      await page.screenshot({
        path: screenshotPath(
          testInfo,
          `fingerprint-bank-${viewport.width}.png`
        ),
        fullPage: true,
      })
    })

    test('reports an up-to-date bank without confirming and can restore the built-in bank', async ({
      page,
    }) => {
      await loginAsRoot(page)
      const { calls } = await stubBankApi(page, {
        upToDate: true,
        initial: official,
      })
      await page.goto('/service-status/fingerprint')

      await pageAction(page, 'Update fingerprint bank').click()
      await expect(
        page.getByText('The fingerprint reference bank is already up to date', {
          exact: true,
        })
      ).toBeVisible()
      await expect(page.getByRole('alertdialog')).toHaveCount(0)
      expect(calls.update).toBe(0)

      await pageAction(page, 'Reference bank: Official').click()
      const popover = page.getByRole('dialog')
      await popover
        .getByRole('button', { name: 'Use built-in bank', exact: true })
        .click()
      const resetDialog = page.getByRole('alertdialog')
      await expect(resetDialog).toBeVisible()
      await resetDialog
        .getByRole('button', { name: 'Use built-in bank', exact: true })
        .click()
      await expect(
        page.getByText('Restored the built-in fingerprint reference bank', {
          exact: true,
        })
      ).toBeVisible()
      await expect(pageAction(page, 'Reference bank: Built-in')).toBeVisible()
      expect(calls.reset).toBe(1)
    })
  })
}

// A real account without system_setting write, not a rewritten /api/user/self
// response: the console reads its identity from the session it signed in with,
// and the server must refuse the same write this account never sees.
test('an administrator without system_setting write neither sees nor can call the bank controls', async ({
  page,
  browser,
}) => {
  await loginAsRoot(page)
  const suffix = randomUUID().slice(0, 8)
  const username = `bank-${suffix}`
  const password = `E2e-Bank-${randomUUID()}!`
  const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
    method: 'POST',
    data: {
      scope: 'admin.user.create',
      context: { role: 70 },
      method: 'password',
      password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
    },
  })
  const creationProof = proof.data?.proof_token
  if (!creationProof) {
    throw new Error('the root session could not authorize user creation')
  }
  await apiRequest(page, '/api/user/', {
    method: 'POST',
    headers: { 'X-Security-Proof': creationProof },
    data: { username, password, role: 70 },
  })
  const found = await apiRequest<{ items: { id: number; username: string }[] }>(
    page,
    '/api/user/search',
    {
      params: { keyword: username },
    }
  )
  const userId = found.data?.items.find(
    (entry) => entry.username === username
  )?.id
  expect(userId).toBeGreaterThan(0)

  const context = await browser.newContext({
    baseURL: new URL(page.url()).origin,
    viewport: { width: 1440, height: 1000 },
  })
  try {
    const viewer = await context.newPage()
    await loginAs(viewer, username, password)
    await viewer.goto('/service-status/fingerprint')
    await expect(
      viewer.getByRole('heading', { name: 'Channel fingerprint', exact: true })
    ).toBeVisible()
    await expect(pageAction(viewer, 'Update fingerprint bank')).toHaveCount(0)
    await expect(pageAction(viewer, 'Reference bank: Built-in')).toHaveCount(0)

    // Real server authorization: the same account is refused by the endpoint.
    for (const path of [
      '/api/option/fingerprint_bank/update',
      '/api/option/fingerprint_bank/reset',
    ]) {
      const denied = await viewer.request.post(
        new URL(path, viewer.url()).toString(),
        {
          headers: {
            ...(await sessionHeaders(viewer)),
            Origin: new URL(viewer.url()).origin,
          },
          data: {},
          maxRedirects: 0,
          maxRetries: 0,
        }
      )
      try {
        expect(denied.status()).toBe(403)
        expect(await denied.json()).toMatchObject({ success: false })
      } finally {
        await denied.dispose()
      }
    }
  } finally {
    await context.close()
  }
  const deletion = await apiRequest<{ proof_token: string }>(
    page,
    '/api/verify',
    {
      method: 'POST',
      data: {
        scope: 'admin.user.delete',
        context: { user_id: userId },
        method: 'password',
        password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
      },
    }
  )
  const deletionProof = deletion.data?.proof_token
  if (!deletionProof) {
    throw new Error('the root session could not authorize user deletion')
  }
  await apiRequest(page, `/api/user/${userId}`, {
    method: 'DELETE',
    headers: { 'X-Security-Proof': deletionProof },
  })
})
