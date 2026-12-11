import { readFile } from 'node:fs/promises'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const BASE = '/api/security-audit'
const TABS = [
  'Overview',
  'Audit log',
  'Authentication',
  'Sensitive changes',
  'Anomalies',
  'Interception log',
  'Risk control',
  'Settings',
] as const
const rootPassword = process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!'

type AuditListRow = {
  event_id: string
  action: string
  request_id: string
  username: string
  created_at: number
}
type AuditList = { items: AuditListRow[]; total: number }
type SavedOption = { key: string; value: string }
type AuditSettings = {
  retention_days: number
  chain: {
    supported: boolean
    verifiable: boolean
    partial: boolean
    reason?: string
    verified_rows: number
    total_rows: number
  }
}

async function openAuditPage(page: Page) {
  await page.goto('/security-audit')
  await expect(
    page.getByRole('heading', { name: 'Security audit', exact: true })
  ).toBeVisible()
}

async function setTheme(page: Page, theme: 'light' | 'dark') {
  await page.getByRole('button', { name: 'Open theme settings', exact: true }).click()
  const drawer = page.getByRole('dialog', { name: 'Theme Settings', exact: true })
  await drawer.getByRole('radio', { name: `Select ${theme}`, exact: true }).click()
  if (theme === 'dark') {
    await expect(page.locator('html')).toHaveClass(/dark/)
  } else {
    await expect(page.locator('html')).not.toHaveClass(/dark/)
  }
  await page.keyboard.press('Escape')
  await expect(drawer).toHaveCount(0)
}

async function expectEveryTab(page: Page) {
  for (const tab of TABS) {
    await page.getByRole('tab', { name: tab, exact: true }).click()
    await expect(
      page.getByRole('tab', { name: tab, exact: true })
    ).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByRole('tabpanel')).toBeVisible()
  }
}

/**
 * Create one real audit record through a real management endpoint, then wait
 * for it to reach the audit store. Delivery is asynchronous, so the wait polls
 * the console API instead of sleeping.
 */
async function seedAuditRow(
  page: Page
): Promise<{ eventId: string; restore: () => Promise<void> }> {
  const original = await apiRequest<SavedOption[]>(page, '/api/option/')
  const key = 'log_setting.request_content_max_bytes'
  const restore = (original.data ?? []).filter((option) => option.key === key)
  expect(restore).toHaveLength(1)
  const current = Number(restore[0].value)
  const next = current === 8192 ? 4096 : 8192
  const startedAt = Math.floor(Date.now() / 1000)
  const before = await apiRequest<AuditList>(page, `${BASE}/logs`, {
    params: { action: 'option.update', p: 1, page_size: 100 },
  })
  const previousIds = new Set(before.data?.items.map((item) => item.event_id))
  let eventId = ''
  await apiRequest(page, '/api/option/batch', {
    method: 'PUT',
    data: { options: [{ key, value: next }] },
  })
  await expect
    .poll(
      async () => {
        const list = await apiRequest<AuditList>(page, `${BASE}/logs`, {
          params: {
            action: 'option.update',
            start_timestamp: startedAt - 5,
            p: 1,
            page_size: 50,
          },
        })
        eventId = list.data?.items.find(
          (item) => item.username === 'root' && !previousIds.has(item.event_id)
        )?.event_id ?? ''
        return eventId
      },
      { timeout: 30_000, message: 'the option update audit row must reach the audit store' }
    )
    .not.toBe('')
  return {
    eventId,
    restore: async () => {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: restore },
      })
    },
  }
}

async function submitRootVerification(page: Page, title: string) {
  const dialog = page.getByRole('dialog', { name: title, exact: true })
  await expect(dialog).toBeVisible()
  await dialog.getByLabel('Password', { exact: true }).fill(rootPassword)
  await dialog.getByRole('button', { name: 'Verify', exact: true }).click()
  await expect(dialog).toHaveCount(0)
}

test.describe('security audit console', () => {
  test.describe.configure({ mode: 'serial' })

  test('renders every tab with the real audit rows at 1440 in light and dark', async ({ page }, testInfo) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const seeded = await seedAuditRow(page)

    try {
      const list = await apiRequest<AuditList>(page, `${BASE}/logs`, {
        params: { action: 'option.update', p: 1, page_size: 5 },
      })
      const row = list.data!.items.find((item) => item.event_id === seeded.eventId)!
      expect(row.action).toBe('option.update')

      await openAuditPage(page)
      for (const tab of TABS) {
        await expect(
          page.getByRole('tab', { name: tab, exact: true })
        ).toBeVisible()
      }
      await setTheme(page, 'light')
      await expectEveryTab(page)
      await page.getByRole('tab', { name: 'Audit log', exact: true }).click()
      await page.screenshot({
        path: testInfo.outputPath('security-audit-light-1440.png'),
        fullPage: true,
      })

      await setTheme(page, 'dark')
      await expectEveryTab(page)
      await page.screenshot({
        path: testInfo.outputPath('security-audit-dark-1440.png'),
        fullPage: true,
      })
    } finally {
      await seeded.restore()
    }
  })

  test('filters the log list server-side and opens the detail by event id', async ({ page }) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const seeded = await seedAuditRow(page)

    try {
      const list = await apiRequest<AuditList>(page, `${BASE}/logs`, {
        params: { action: 'option.update', p: 1, page_size: 20 },
      })
      const row = list.data!.items.find((item) => item.event_id === seeded.eventId)!
      expect(typeof row.event_id).toBe('string')
      expect(row.event_id).not.toBe('')
      await openAuditPage(page)
      await setTheme(page, 'dark')

      const filtered = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return (
          url.pathname === `${BASE}/logs` &&
          url.searchParams.get('action') === 'option.update' &&
          url.searchParams.get('p') === '1'
        )
      })
      await page.getByLabel('Action', { exact: true }).fill('option.update')
      await page.getByRole('button', { name: 'Search', exact: true }).click()
      const filteredResponse = await filtered
      expect(filteredResponse.ok()).toBe(true)
      const filteredBody = await filteredResponse.json() as { data: AuditList }
      const detailRow = filteredBody.data.items[0]
      expect(typeof detailRow.event_id).toBe('string')
      expect(detailRow.event_id).not.toBe('')
      await expect(
        page.getByRole('cell', { name: 'option.update' }).first()
      ).toBeVisible()

      const detail = page.waitForResponse((response) => {
        const url = new URL(response.url())
        return (
          url.pathname === `${BASE}/logs/${encodeURIComponent(detailRow.event_id)}` &&
          url.searchParams.get('include_raw') === '1'
        )
      })
      await page.getByRole('button', { name: 'Details', exact: true }).first().click()
      expect((await detail).ok()).toBe(true)
      const dialog = page.getByRole('dialog')
      await expect(dialog.getByText(detailRow.event_id, { exact: true })).toBeVisible()
      await page.keyboard.press('Escape')
      await expect(dialog).toHaveCount(0)
    } finally {
      await seeded.restore()
    }
  })

  test('exports the filtered rows from the real server and records the export', async ({ page }) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const seeded = await seedAuditRow(page)

    try {
      await openAuditPage(page)
      await page.getByLabel('Action', { exact: true }).fill('option.update')
      await page.getByRole('button', { name: 'Search', exact: true }).click()

      const downloadPromise = page.waitForEvent('download')
      const exported = page.waitForResponse((response) =>
        new URL(response.url()).pathname === `${BASE}/export` &&
        response.request().method() === 'POST'
      )
      await page.getByRole('button', { name: 'Export', exact: true }).click()
      await page.getByRole('menuitem', { name: 'CSV', exact: true }).click()
      await submitRootVerification(page, 'Export audit records')
      const exportResponse = await exported
      expect(exportResponse.ok()).toBe(true)
      expect(exportResponse.request().headers()['x-security-proof']).toBeTruthy()
      expect(exportResponse.request().postDataJSON()).toMatchObject({
        format: 'csv',
        filters: { action: 'option.update' },
      })
      const download = await downloadPromise
      expect(download.suggestedFilename()).toMatch(/^security-audit-\d{14}\.csv$/)
      const path = await download.path()
      expect(path).not.toBeNull()
      const csv = await readFile(path!, 'utf8')
      expect(csv.split('\n')[0]).toContain('event_id')
      expect(csv).toContain('option.update')

      // The server writes its own export audit event; nothing is fabricated.
      await expect
        .poll(
          async () => {
            const list = await apiRequest<AuditList>(page, `${BASE}/logs`, {
              params: { action: 'audit.export', p: 1, page_size: 5 },
            })
            return list.data?.total ?? 0
          },
          { timeout: 30_000 }
        )
        .toBeGreaterThan(0)
    } finally {
      await seeded.restore()
    }
  })

  test('saves the retention through the real proof flow and reloads the saved value', async ({ page }) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const before = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
    const original = before.data!.retention_days
    const target = original === 14 ? 21 : 14

    try {
      await openAuditPage(page)
      await page.getByRole('tab', { name: 'Settings', exact: true }).click()
      const input = page.getByRole('spinbutton', { name: 'Retention days' })
      await expect(input).toHaveValue(String(original))
      await input.fill(String(target))
      const saved = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `${BASE}/settings/retention` &&
          response.request().method() === 'PUT'
      )
      await page.getByRole('button', { name: 'Save retention', exact: true }).click()
      await submitRootVerification(page, 'Change audit retention')
      const response = await saved
      expect(response.ok()).toBe(true)
      expect(JSON.parse(response.request().postData() ?? '{}')).toEqual({
        retention_days: target,
      })
      expect(response.request().headers()['x-security-proof']).toBeTruthy()
      await expect(page.getByText('Retention updated')).toBeVisible()

      await page.reload()
      await page.getByRole('tab', { name: 'Settings', exact: true }).click()
      await expect(
        page.getByRole('spinbutton', { name: 'Retention days' })
      ).toHaveValue(String(target))
      const persisted = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
      expect(persisted.data?.retention_days).toBe(target)
      expect(persisted.data?.chain.supported).toBe(true)
    } finally {
      await openAuditPage(page)
      await page.getByRole('tab', { name: 'Settings', exact: true }).click()
      await page
        .getByRole('spinbutton', { name: 'Retention days' })
        .fill(String(original))
      await page.getByRole('button', { name: 'Save retention', exact: true }).click()
      await submitRootVerification(page, 'Change audit retention')
      await expect
        .poll(async () => {
          const restored = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
          return restored.data?.retention_days
        })
        .toBe(original)
    }
  })

  test('renders every tab at 375px in light and dark', async ({ page }, testInfo) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 375, height: 812 })
    await openAuditPage(page)

    await setTheme(page, 'light')
    await expectEveryTab(page)
    await page.getByRole('tab', { name: 'Audit log', exact: true }).click()
    await page.screenshot({
      path: testInfo.outputPath('security-audit-light-375.png'),
      fullPage: true,
    })

    await setTheme(page, 'dark')
    await expectEveryTab(page)
    await page.getByRole('tab', { name: 'Audit log', exact: true }).click()
    await page.screenshot({
      path: testInfo.outputPath('security-audit-dark-375.png'),
      fullPage: true,
    })
  })

  test('opens the center from the legacy audit entry', async ({ page }) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    await page.goto('/usage-logs/audit')
    await expect(
      page.getByRole('heading', { name: 'Audit Logs', exact: true })
    ).toBeVisible()
    await expect(page.getByRole('table')).toHaveCount(0)
    await page.getByRole('link', { name: 'Open security audit' }).click()
    await expect(page).toHaveURL(/\/security-audit$/)
    await expect(
      page.getByRole('heading', { name: 'Security audit', exact: true })
    ).toBeVisible()
  })

  // Runs last: a full clear removes every business audit row and keeps exactly
  // one tombstone, so this test re-seeds afterwards to leave the store usable.
  test('clears every audit row behind a real re-authentication and keeps one tombstone', async ({ page }) => {
    test.setTimeout(120_000)
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const seeded = await seedAuditRow(page)
    const before = await apiRequest<AuditList>(page, `${BASE}/logs`, {
      params: { p: 1, page_size: 1 },
    })
    expect(before.data!.total).toBeGreaterThan(0)

    await openAuditPage(page)
    await page.getByRole('tab', { name: 'Settings', exact: true }).click()
    let clearRequests = 0
    page.on('request', (request) => {
      if (new URL(request.url()).pathname === `${BASE}/clear`) clearRequests += 1
    })
    await page.getByRole('button', { name: 'Clear audit records' }).click()
    const confirm = page.getByRole('alertdialog')
    await expect(confirm).toBeVisible()
    await confirm.getByRole('button', { name: 'Clear audit records' }).click()
    // Nothing may be deleted before the operator proves their identity.
    await expect(page.getByRole('dialog', { name: 'Clear audit records', exact: true })).toBeVisible()
    expect(clearRequests).toBe(0)

    const cleared = page.waitForResponse(
      (response) =>
        new URL(response.url()).pathname === `${BASE}/clear` &&
        response.request().method() === 'POST'
    )
    await submitRootVerification(page, 'Clear audit records')
    const response = await cleared
    expect(response.ok()).toBe(true)
    expect(response.request().postDataJSON()).toEqual({ confirm: true })
    expect(response.request().headers()['x-security-proof']).toBeTruthy()
    const body = (await response.json()) as {
      success: boolean
      data: { deleted: number; tombstone_event_id: string }
    }
    expect(body.success).toBe(true)
    expect(body.data.deleted).toBeGreaterThan(0)
    expect(body.data.tombstone_event_id).not.toBe('')

    // Every business row is gone; the tombstone is the only survivor and it is
    // listed as a normal audit row, so the total is exactly 1.
    const remaining = await apiRequest<AuditList>(page, `${BASE}/logs`, {
      params: { p: 1, page_size: 10 },
    })
    expect(remaining.data!.total).toBe(1)
    expect(remaining.data!.items[0].event_id).toBe(body.data.tombstone_event_id)
    expect(remaining.data!.items[0].action).toBe('audit.clear')
    await expect(page.getByText('Audit records cleared')).toBeVisible()

    // Re-seed so later specs and manual inspection still have audit history.
    await seedAuditRow(page).then((next) => next.restore())
    await seeded.restore()
  })
})
