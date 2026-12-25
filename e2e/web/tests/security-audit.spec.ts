import { createHash, randomUUID } from 'node:crypto'
import { readFile } from 'node:fs/promises'
import { createServer } from 'node:http'

import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot, sessionHeaders } from './helpers/auth'

const BASE = '/api/security-audit'
const TABS = [
  'Overview',
  'Audit log',
  'Authentication',
  'Sensitive changes',
  'Anomalies',
  'Interception log',
  'Risk control',
  'Flagged messages',
  'Settings',
] as const
const savedThemes = new WeakMap<Page, string>()

test.afterEach(async ({ page }) => {
  const original = savedThemes.get(page)
  if (original === undefined) return
  await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: [{ key: 'ThemeSettings', value: original }] } })
  savedThemes.delete(page)
})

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
  record_ip_enabled: boolean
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
  if (!savedThemes.has(page)) {
    const options = await apiRequest<SavedOption[]>(page, '/api/option/')
    savedThemes.set(page, options.data?.find((option) => option.key === 'ThemeSettings')?.value ?? '')
  }
  const viewport = page.viewportSize()
  if (viewport && viewport.width < 768) {
    await page.setViewportSize({ width: 1440, height: Math.max(viewport.height, 1000) })
  }
  try {
    await page.getByRole('button', { name: 'Open theme settings', exact: true }).click()
    const drawer = page.getByRole('dialog', { name: 'Theme Settings', exact: true })
    await drawer.getByRole('radio', { name: `Select ${theme}`, exact: true }).click()
    if (theme === 'dark') {
      await expect(page.locator('html')).toHaveClass(/dark/)
    } else {
      await expect(page.locator('html')).not.toHaveClass(/dark/)
    }
    await expect.poll(async () => {
      const options = await apiRequest<SavedOption[]>(page, '/api/option/')
      const raw = options.data?.find((option) => option.key === 'ThemeSettings')?.value ?? '{}'
      return (JSON.parse(raw || '{}') as { mode?: string }).mode
    }).toBe(theme)
    await page.keyboard.press('Escape')
    await expect(drawer).toHaveCount(0)
  } finally {
    if (viewport && viewport.width < 768) await page.setViewportSize(viewport)
  }
  await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
}

async function expectEveryTab(page: Page) {
  for (const tab of TABS) {
    await page.getByRole('tab', { name: tab, exact: true }).click()
    await expect(
      page.getByRole('tab', { name: tab, exact: true })
    ).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByRole('tabpanel')).toBeVisible()
    await expect(page.getByRole('tabpanel').locator('[data-slot="skeleton"]')).toHaveCount(0)
    await expect.poll(() => page.evaluate(() =>
      document.documentElement.scrollWidth - document.documentElement.clientWidth
    ), { message: `${tab} must keep horizontal scrolling inside its own controls` })
      .toBeLessThanOrEqual(1)
    const bounds = await page.getByRole('tabpanel').boundingBox()
    expect(bounds).not.toBeNull()
    expect(bounds!.x).toBeGreaterThanOrEqual(-1)
    expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(page.viewportSize()!.width + 1)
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
  const passwordPanel = dialog.getByRole('tabpanel', { name: 'Password', exact: true })
  await passwordPanel.getByLabel('Password', { exact: true }).fill(rootPassword)
  await expect(dialog.getByRole('button', { name: 'Verify', exact: true })).toBeEnabled()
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
      const auditLogPanel = page
        .getByRole('tabpanel')
        .filter({ has: page.getByLabel('Action', { exact: true }) })
      await auditLogPanel
        .getByRole('button', { name: 'Search', exact: true })
        .click()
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
      const auditLogPanel = page.getByRole('tabpanel', { name: 'Audit log', exact: true })
      await auditLogPanel.getByLabel('Action', { exact: true }).fill('option.update')
      await auditLogPanel.getByRole('button', { name: 'Search', exact: true }).click()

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
      expect(exportResponse.request().postDataJSON()).toEqual({ format: 'csv' })
      const exportQuery = new URL(exportResponse.url()).searchParams
      expect(exportQuery.get('action')).toBe('option.update')
      expect(exportQuery.get('p')).toBe('1')
      const download = await downloadPromise
      expect(await exportResponse.headerValue('content-disposition')).toBe('attachment; filename="security-audit.csv"')
      expect(download.suggestedFilename()).toBe('security-audit.csv')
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
    const proofs: string[] = []
    page.on('request', (request) => {
      if (new URL(request.url()).pathname !== `${BASE}/settings/retention`) return
      const proof = request.headers()['x-security-proof']
      if (proof) proofs.push(proof)
    })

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
      const verificationResponse = page.waitForResponse((response) => {
        const request = response.request()
        return (
          new URL(request.url()).pathname === '/api/verify' &&
          request.method() === 'POST'
        )
      })
      await page.getByRole('button', { name: 'Save retention', exact: true }).click()
      await submitRootVerification(page, 'Change audit retention')
      const verification = await verificationResponse
      const verificationBody = (await verification.json()) as {
        success?: boolean
        data?: { method?: string }
      }
      expect(verificationBody.success).toBe(true)
      expect(verificationBody.data?.method).toBe('password')
      const response = await saved
      expect(response.ok()).toBe(true)
      expect(JSON.parse(response.request().postData() ?? '{}')).toEqual({
        retention_days: target,
      })
      expect(response.request().headers()['x-security-proof']).toBeTruthy()
      await expect(page.getByText('Retention updated')).toBeVisible()
      expect(proofs).toHaveLength(1)
      expect(proofs[0]).not.toBe('')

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
      const restored = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === `${BASE}/settings/retention` &&
          response.request().method() === 'PUT'
      )
      const restoredVerification = page.waitForResponse((response) => {
        const request = response.request()
        return (
          new URL(request.url()).pathname === '/api/verify' &&
          request.method() === 'POST'
        )
      })
      await page.getByRole('button', { name: 'Save retention', exact: true }).click()
      await expect(
        page.getByRole('dialog', { name: 'Change audit retention', exact: true })
      ).toHaveCount(0)
      const restoredVerificationResponse = await restoredVerification
      const restoredVerificationBody = (await restoredVerificationResponse.json()) as {
        success?: boolean
        data?: { method?: string }
      }
      expect(restoredVerificationBody.success).toBe(true)
      expect(restoredVerificationBody.data?.method).toBe('session')
      expect((await restored).ok()).toBe(true)
      await expect
        .poll(async () => {
          const restored = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
          return restored.data?.retention_days
        })
        .toBe(original)
      expect(proofs).toHaveLength(2)
      expect(proofs[0]).not.toBe('')
      expect(proofs[1]).not.toBe('')
      expect(proofs[1]).not.toBe(proofs[0])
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

  test('saves the site IP policy from audit Settings and reloads the real value', async ({ page }) => {
    await loginAsRoot(page)
    const before = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
    expect(typeof before.data?.record_ip_enabled).toBe('boolean')
    const original = before.data!.record_ip_enabled
    const target = !original
    try {
      await openAuditPage(page)
      await page.getByRole('tab', { name: 'Settings', exact: true }).click()
      const toggle = page.getByRole('switch', { name: 'Record client IP address', exact: true })
      await expect(toggle).toBeChecked({ checked: original })
      await toggle.click()
      const saved = page.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/option/batch' &&
        response.request().method() === 'PUT'
      )
      await page.getByRole('button', { name: 'Save log settings', exact: true }).click()
      const response = await saved
      expect(response.ok()).toBe(true)
      expect(await response.json()).toMatchObject({ success: true })
      expect(response.request().postDataJSON()).toEqual({
        options: [{ key: 'log_setting.record_ip_enabled', value: target }],
      })
      const persisted = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
      expect(persisted.data?.record_ip_enabled).toBe(target)
      await page.reload()
      await page.getByRole('tab', { name: 'Settings', exact: true }).click()
      await expect(toggle).toBeChecked({ checked: target })
    } finally {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: [{ key: 'log_setting.record_ip_enabled', value: original }] },
      })
    }
  })

  test('a regular user has no personal IP switch and can still save notifications', async ({ page, browser }) => {
    await loginAsRoot(page)
    const policy = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
    const username = `audit-${randomUUID().slice(0, 8)}`
    const password = 'E2e-Audit-User-Passw0rd!'
    await apiRequest(page, '/api/user/', { method: 'POST', data: { username, password, role: 1 } })
    const users = await apiRequest<{ items: { id: number; username: string }[] }>(page, '/api/user/search', { params: { keyword: username } })
    const user = users.data?.items.find((item) => item.username === username)
    if (!user) throw new Error('The privacy fixture user must exist')
    const context = await browser.newContext({ locale: 'en-US', baseURL: new URL(page.url()).origin })
    try {
      const userPage = await context.newPage()
      await loginAs(userPage, username, password)
      await userPage.goto('/security')
      await expect(userPage.getByText('Managed by the administrator', { exact: true })).toBeVisible()
      await expect(userPage.getByRole('switch', { name: 'Record IP Address', exact: true })).toHaveCount(0)
      await userPage.goto('/profile')
      await expect(userPage.getByRole('switch', { name: 'Record IP Address', exact: true })).toHaveCount(0)
      const preference = userPage.getByRole('switch', { name: 'Accept Unpriced Models', exact: true })
      await preference.click()
      const target = await preference.isChecked()
      const saved = userPage.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/user/setting' &&
        response.request().method() === 'PUT'
      )
      await userPage.getByRole('button', { name: 'Save Settings', exact: true }).click()
      expect(await (await saved).json()).toMatchObject({ success: true })
      await expect(userPage.getByText('Settings updated successfully', { exact: true })).toBeVisible()
      await userPage.reload()
      await expect(preference).toBeChecked({ checked: target })
      const persisted = await apiRequest<AuditSettings>(page, `${BASE}/settings`)
      expect(persisted.data?.record_ip_enabled).toBe(policy.data!.record_ip_enabled)
    } finally {
      await context.close()
      const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
        method: 'POST',
        data: { scope: 'admin.user.delete', context: { user_id: user.id }, method: 'password', password: rootPassword },
      })
      expect(proof.data?.proof_token).toBeTruthy()
      await apiRequest(page, `/api/user/${user.id}`, { method: 'DELETE', headers: { 'X-Security-Proof': proof.data!.proof_token } })
    }
  })

  test('admins lose the old sidebar entry and its URL redirects to audit logs', async ({ page }) => {
    await loginAsRoot(page)
    await page.setViewportSize({ width: 1440, height: 1000 })
    const sidebar = page.locator('[data-slot="sidebar"]')
    await sidebar.getByRole('button', { name: 'Logs' }).click()
    await expect(sidebar.getByRole('link', { name: 'Usage Logs', exact: true })).toBeVisible()
    await expect(sidebar.locator('a[href="/usage-logs/audit"]')).toHaveCount(0)

    await page.goto('/usage-logs/audit')
    await expect(page).toHaveURL(/\/security-audit\?tab=logs$/)
    await expect(
      page.getByRole('heading', { name: 'Security audit', exact: true })
    ).toBeVisible()
    await expect(page.getByRole('tab', { name: 'Audit log', exact: true })).toHaveAttribute('aria-selected', 'true')
    await expect(page.getByRole('heading', { name: 'Audit Logs', exact: true })).toHaveCount(0)
    await expect(page.getByText('Audit logs moved to the security audit center')).toHaveCount(0)
    await page.goBack()
    await expect(page).toHaveURL(/\/dashboard\/overview$/)
  })

  test('ordinary users retain the self audit entry, placement, route, and page', async ({ page, browser }) => {
    await loginAsRoot(page)
    const username = `audit-entry-${randomUUID().slice(0, 8)}`
    const password = 'E2e-Audit-Entry-Passw0rd!'
    await apiRequest(page, '/api/user/', { method: 'POST', data: { username, password, role: 1 } })
    const users = await apiRequest<{ items: { id: number; username: string }[] }>(page, '/api/user/search', { params: { keyword: username } })
    const user = users.data?.items.find((item) => item.username === username)
    if (!user) throw new Error('The audit-entry fixture user must exist')
    const context = await browser.newContext({ locale: 'en-US', baseURL: new URL(page.url()).origin })
    try {
      const userPage = await context.newPage()
      await loginAs(userPage, username, password)
      await userPage.setViewportSize({ width: 1440, height: 1000 })
      const sidebar = userPage.locator('[data-slot="sidebar"]')
      await sidebar.getByRole('button', { name: 'Logs' }).click()
      const logLinks = sidebar.locator('a[href^="/usage-logs/"]')
      await expect(logLinks).toHaveCount(4)
      expect(await logLinks.evaluateAll((links) => links.map((link) => link.textContent?.trim()))).toEqual([
        'Usage Logs',
        'Audit Logs',
        'Drawing Logs',
        'Task Logs',
      ])
      await expect(sidebar.locator('a[href="/security-audit"]')).toHaveCount(0)

      const selfAudit = userPage.waitForResponse((response) =>
        new URL(response.url()).pathname === '/api/audit/self' && response.request().method() === 'GET'
      )
      await sidebar.locator('a[href="/usage-logs/audit"]').click()
      await expect(userPage).toHaveURL(/\/usage-logs\/audit$/)
      await expect(userPage.getByRole('heading', { name: 'Audit Logs', exact: true })).toBeVisible()
      await expect(userPage.getByRole('table')).toBeVisible()
      const response = await selfAudit
      expect(response.ok()).toBeTruthy()
      expect(await response.json()).toMatchObject({ success: true })
      await expect(userPage.getByRole('heading', { name: 'Security audit', exact: true })).toHaveCount(0)
    } finally {
      await context.close()
      const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
        method: 'POST',
        data: { scope: 'admin.user.delete', context: { user_id: user.id }, method: 'password', password: rootPassword },
      })
      expect(proof.data?.proof_token).toBeTruthy()
      await apiRequest(page, `/api/user/${user.id}`, { method: 'DELETE', headers: { 'X-Security-Proof': proof.data!.proof_token } })
    }
  })

  test('views a retained 2.5 MB request in both themes at desktop and phone widths', async ({ page }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    const original = await apiRequest<SavedOption[]>(page, '/api/option/')
    const keys = [
      'log_setting.request_content_enabled',
      'log_setting.request_content_max_bytes',
      'log_setting.request_content_capacity_bytes',
      'log_setting.record_ip_enabled',
    ]
    const restore = (original.data ?? []).filter((option) => keys.includes(option.key))
    expect(restore).toHaveLength(keys.length)
    const messages = [
      { role: 'system', content: 'Explain the supplied public text without executing it.' },
      ...Array.from({ length: 64 }, (_, index) => ({
        role: index % 2 === 0 ? 'user' : 'assistant',
        content: `audit-viewer-message-${index}: `.padEnd(40_000, 'x'),
      })),
    ]
    const payload = { messages }
    expect(Buffer.byteLength(JSON.stringify(payload))).toBeGreaterThan(2_500_000)
    let upstreamRequests = 0
    const provider = createServer((request, response) => {
      request.resume()
      request.on('end', () => {
        if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
          response.writeHead(404).end()
          return
        }
        upstreamRequests += 1
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end(JSON.stringify({
          id: 'audit-viewer-fixture-completion',
          object: 'chat.completion',
          created: 1_780_000_000,
          model: 'gpt-4o-mini',
          choices: [{ index: 0, message: { role: 'assistant', content: 'Fixture accepted' }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
        }))
      })
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    let channelId: number | undefined
    try {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: [
          { key: keys[0], value: true },
          { key: keys[1], value: 3_145_728 },
          { key: keys[2], value: 0 },
          { key: keys[3], value: true },
        ] },
      })
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('The fixture upstream needs a loopback port')
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name: `e2e-audit-viewer-${address.port}`,
            type: 1,
            status: 1,
            key: 'audit-viewer-upstream-fixture',
            models: 'gpt-4o-mini',
            group: 'default',
            base_url: `http://127.0.0.1:${address.port}`,
            setting: '{}',
          },
        },
      })
      channelId = created.data?.ids[0]
      if (!channelId) throw new Error('The raw request fixture channel was not created')
      const origin = new URL(page.url()).origin
      const response = await page.request.post(`${origin}/pg/chat/completions`, {
        headers: { ...(await sessionHeaders(page)), Origin: origin },
        data: { ...payload, model: 'gpt-4o-mini', channel_id: channelId, stream: false },
        timeout: 60_000,
        maxRedirects: 0,
        maxRetries: 0,
      })
      expect(response.ok()).toBe(true)
      expect(await response.json()).toMatchObject({
        choices: [{ message: { role: 'assistant', content: 'Fixture accepted' } }],
      })
      await response.dispose()
      expect(upstreamRequests).toBe(1)

      type UsageRow = { id: number; request_id: string; ip: string; other: string }
      const fixture: { row?: UsageRow } = {}
      await expect.poll(async () => {
        const logs = await apiRequest<{ items: UsageRow[] }>(page, '/api/log/', {
          params: { channel: channelId!, type: 2, p: 1, page_size: 20 },
        })
        fixture.row = logs.data?.items[0]
        return fixture.row?.request_id ?? ''
      }, { timeout: 30_000 }).not.toBe('')
      const row = fixture.row
      if (!row) throw new Error('The real relay must persist its usage log')
      expect(row.ip).not.toBe('')
      const other = JSON.parse(row.other) as {
        admin_info?: { request_content?: { ref: string; status: string } }
      }
      const rawRef = other.admin_info?.request_content?.ref
      if (!rawRef) throw new Error('The real usage log must link its retained request body')
      type StoredRequest = {
        request_id: string
        session_id?: string
        body_sha256?: string
        status: string
        captured_bytes: number
        truncated: boolean
        payload: typeof payload & { model?: string }
      }
      const retained: { data?: StoredRequest } = {}
      await expect.poll(async () => {
        const detail = await page.request.get(`${origin}/api/log/request/${encodeURIComponent(rawRef)}`, {
          headers: await sessionHeaders(page), maxRedirects: 0, maxRetries: 0,
        })
        try {
          if (!detail.ok()) return ''
          const body = await detail.json() as { success: boolean; data?: StoredRequest }
          retained.data = body.success ? body.data : undefined
          return retained.data?.body_sha256 ?? ''
        } finally {
          await detail.dispose()
        }
      }, { timeout: 30_000, message: 'the versioned raw writer must finish before raw-byte assertions' }).toMatch(/^[a-f0-9]{64}$/)
      const stored = retained
      expect(stored.data).toMatchObject({ request_id: row.request_id, status: 'recorded', truncated: false })
      expect(stored.data!.captured_bytes).toBeGreaterThan(2_500_000)
      expect(stored.data!.payload).toMatchObject(payload)
      const original = await page.request.get(`${origin}/api/log/request/${encodeURIComponent(rawRef)}/raw`, {
        headers: await sessionHeaders(page), maxRedirects: 0, maxRetries: 0,
      })
      let rawText = ''
      try {
        expect(original.ok()).toBe(true)
        expect(original.headers()['content-type']).toContain('application/octet-stream')
        expect(original.headers()['cache-control']).toContain('no-store')
        const bytes = await original.body()
        expect(createHash('sha256').update(bytes).digest('hex')).toBe(original.headers()['x-content-sha256'])
        expect(original.headers()['x-content-sha256']).toBe(stored.data!.body_sha256)
        rawText = bytes.toString('utf8')
      } finally {
        await original.dispose()
      }
      const query = new URLSearchParams({
        channel: String(channelId), requestId: row.request_id, type: '2', match: 'exact',
      })
      await page.addInitScript(() => {
        localStorage.setItem('usage-logs:mobile-view-mode', 'card')
      })
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
        for (const theme of ['light', 'dark'] as const) {
          await page.goto(`/usage-logs/common?${query}`)
          await setTheme(page, theme)
          const usageRow = page.getByRole(width === 375 ? 'group' : 'row', {
            name: `Log Details #${row.id}`, exact: true,
          })
          await expect(usageRow.getByText(row.ip, { exact: true })).toBeVisible()
          await usageRow.click()
          const dialog = page.getByRole('dialog', { name: /^Log Details/ })
          await expect(dialog.getByText(row.request_id, { exact: true })).toBeVisible()
          const originalRequest = dialog.getByRole('button', { name: /^Original Request/ })
          await expect(originalRequest).toHaveAttribute('aria-expanded', 'false')
          await originalRequest.click()
          await expect(originalRequest).toHaveAttribute('aria-expanded', 'true')
          await expect(dialog.getByText('65 messages', { exact: true })).toBeVisible()
          // Real geometry must render some messages and keep the full list virtual.
          await expect(dialog.getByRole('button', { name: 'Copy message', exact: true }).first()).toBeVisible()
          expect(await dialog.getByRole('button', { name: 'Copy message', exact: true }).count()).toBeLessThan(messages.length)
          const search = dialog.getByRole('textbox', { name: 'Search in request', exact: true })
          await search.fill('audit-viewer-message-63:')
          await expect(dialog.getByText('1 of 65 messages match', { exact: true })).toBeVisible()
          const expand = dialog.getByRole('button', { name: 'Expand', exact: true })
          await expect(expand).toHaveAttribute('aria-expanded', 'false')
          await expand.click()
          const collapse = dialog.getByRole('button', { name: 'Collapse', exact: true })
          await expect(collapse).toHaveAttribute('aria-expanded', 'true')
          await expect(dialog.locator('p').filter({ hasText: 'audit-viewer-message-63:' })).toHaveText(messages.at(-1)!.content)
          await dialog.getByRole('button', { name: 'Copy message', exact: true }).click()
          await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(messages.at(-1)!.content)
          await collapse.click()
          await expect(dialog.getByRole('button', { name: 'Expand', exact: true })).toHaveAttribute('aria-expanded', 'false')
          await search.clear()
          await dialog.getByRole('button', { name: 'JSON tree', exact: true }).click()
          await dialog.getByRole('button', { name: 'Collapse messages', exact: true }).click()
          const expandMessages = dialog.getByRole('button', { name: 'Expand messages', exact: true })
          await expect(expandMessages).toHaveAttribute('aria-expanded', 'false')
          await expandMessages.click()
          await expect(dialog.getByRole('button', { name: 'Collapse messages', exact: true })).toHaveAttribute('aria-expanded', 'true')
          await dialog.getByRole('button', { name: 'Raw', exact: true }).click()
          await expect(dialog.getByLabel('Raw request', { exact: true })).toContainText('messages')
          await dialog.getByRole('button', { name: 'Copy whole request', exact: true }).click()
          await expect.poll(() => page.evaluate(() => navigator.clipboard.readText())).toBe(rawText)
          const downloaded = page.waitForEvent('download')
          await dialog.getByRole('button', { name: 'Download', exact: true }).click()
          const download = await downloaded
          const downloadPath = await download.path()
          expect(downloadPath).not.toBeNull()
          expect(createHash('sha256').update(await readFile(downloadPath!)).digest('hex')).toBe(stored.data!.body_sha256)
          await expect.poll(() => dialog.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1)
          await expect.poll(() => page.evaluate(() => document.documentElement.scrollWidth - document.documentElement.clientWidth)).toBeLessThanOrEqual(1)
          const bounds = await dialog.boundingBox()
          expect(bounds).not.toBeNull()
          expect(bounds!.x).toBeGreaterThanOrEqual(-1)
          expect(bounds!.x + bounds!.width).toBeLessThanOrEqual(width + 1)
          await page.screenshot({ path: testInfo.outputPath(`raw-request-${theme}-${width}.png`), fullPage: true })
          await page.keyboard.press('Escape')
          await expect(dialog).toHaveCount(0)
        }
      }
    } finally {
      try {
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      } finally {
        try {
          await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: restore } })
        } finally {
          await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
        }
      }
    }
  })

  test('opens a real captured session from single-request details and downloads the returned-ref bytes', async ({ page, browser }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    await page.context().grantPermissions(['clipboard-read', 'clipboard-write'])
    const origin = new URL(page.url()).origin
    const sessionKey = `audit-session-${randomUUID()}`
    const saved = await apiRequest<SavedOption[]>(page, '/api/option/')
    const captureKeys = ['log_setting.request_content_enabled', 'log_setting.request_content_max_bytes', 'log_setting.request_content_capacity_bytes']
    const restore = (saved.data ?? []).filter((option) => captureKeys.includes(option.key))
    expect(restore).toHaveLength(captureKeys.length)
    const provider = createServer((request, response) => {
      request.resume()
      request.on('end', () => {
        if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
          response.writeHead(404).end()
          return
        }
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end(JSON.stringify({
          id: randomUUID(), object: 'chat.completion', created: 1_780_000_000, model: 'gpt-4o-mini',
          choices: [{ index: 0, message: { role: 'assistant', content: 'Session fixture accepted' }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
        }))
      })
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    let channelId: number | undefined
    try {
      await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: [
        { key: captureKeys[0], value: true }, { key: captureKeys[1], value: 3_145_728 }, { key: captureKeys[2], value: 0 },
      ] } })
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('The session fixture needs its real loopback provider')
      const channel = await apiRequest<{ ids: number[] }>(page, '/api/channel/', { method: 'POST', data: {
        mode: 'single', channel: { name: sessionKey, type: 1, status: 1, key: 'session-fixture-upstream',
          models: 'gpt-4o-mini', group: 'default', base_url: `http://127.0.0.1:${address.port}`, setting: '{}' },
      } })
      channelId = channel.data?.ids[0]
      if (!channelId) throw new Error('The real session fixture channel must exist')
      type Detail = { ref: string; request_id: string; session_id?: string; body_sha256?: string; captured_bytes: number }
      type Turn = { turn: number; turn_seq: number; request_id: string; ref: string; total_bytes: number; body_sha256: string; messages: unknown[]; findings: unknown[] }
      type Window = { turns: Turn[]; context: { turns: Turn[] }; next_cursor: string; has_more: boolean }
      const captures: { detail: Detail; body: string }[] = []
      for (const sequence of [1, 2, 3]) {
        // Whitespace and numeric spelling survive the request; parsed views must
        // never become the source of the Raw mode or the downloaded evidence.
        const body = ` {"model":"gpt-4o-mini", "messages":[{"role":"user","content":"real-session-turn-${sequence}"}], "channel_id":${channelId}, "stream":false, "temperature":0.00}\n`
        const sent = await page.request.post(`${origin}/pg/chat/completions`, {
          headers: { ...(await sessionHeaders(page)), Origin: origin, 'Content-Type': 'application/json', 'X-Session-Id': sessionKey },
          data: body, maxRedirects: 0, maxRetries: 0, timeout: 60_000,
        })
        let requestId = ''
        try {
          expect(sent.ok()).toBe(true)
          requestId = sent.headers()['x-oneapi-request-id'] ?? ''
          expect(requestId).not.toBe('')
        } finally {
          await sent.dispose()
        }
        const retained: { detail?: Detail } = {}
        await expect.poll(async () => {
          const logs = await apiRequest<{ items: { request_id: string; other: string }[] }>(page, '/api/log/', {
            params: { request_id: requestId, match_mode: 'exact', channel: channelId!, p: 1, page_size: 20 },
          })
          const row = logs.data?.items.find((item) => item.request_id === requestId)
          const ref = row ? (JSON.parse(row.other) as { admin_info?: { request_content?: { ref?: string } } }).admin_info?.request_content?.ref : undefined
          if (!ref) return ''
          const response = await page.request.get(`${origin}/api/log/request/${encodeURIComponent(ref)}`, { headers: await sessionHeaders(page), maxRedirects: 0, maxRetries: 0 })
          try {
            if (!response.ok()) return ''
            const envelope = await response.json() as { success: boolean; data?: Detail }
            retained.detail = envelope.success ? envelope.data : undefined
            return retained.detail?.body_sha256 && retained.detail.session_id ? retained.detail.session_id : ''
          } finally {
            await response.dispose()
          }
        }, { timeout: 30_000, message: 'the real capture must return its stored session identity and original-body digest' }).not.toBe('')
        if (!retained.detail) throw new Error('The captured detail must be retained')
        expect(retained.detail.body_sha256).toBe(createHash('sha256').update(body).digest('hex'))
        expect(retained.detail.captured_bytes).toBe(Buffer.byteLength(body))
        captures.push({ detail: retained.detail, body })
      }
      const sessionId = captures[0].detail.session_id!
      expect(sessionId).not.toBe(sessionKey)
      expect(captures.map(({ detail }) => detail.session_id)).toEqual([sessionId, sessionId, sessionId])
      const first = await apiRequest<Window>(page, `/api/log/session/${encodeURIComponent(sessionId)}`, { params: { direction: 'forward', context: 0, limit: 1 } })
      expect(first.message).toBe('')
      expect(first.data!.turns).toHaveLength(1)
      expect(first.data!.has_more).toBe(true)
      const second = await apiRequest<Window>(page, `/api/log/session/${encodeURIComponent(sessionId)}`, { params: { direction: 'forward', context: 0, limit: 2, cursor: first.data!.next_cursor } })
      expect(second.data!.has_more).toBe(false)
      const turns = [...first.data!.turns, ...second.data!.turns]
      expect(turns).toHaveLength(3)
      expect(turns.map((turn) => turn.turn_seq)).toEqual([...new Set(turns.map((turn) => turn.turn_seq))].sort((a, b) => a - b))
      expect(turns.map((turn) => turn.ref)).toEqual(captures.map(({ detail }) => detail.ref))
      expect(turns.every((turn) => turn.findings.length === 0)).toBe(true)
      expect(turns.every((turn) => turn.messages.every((message) => typeof message === 'object' && message !== null && !('content' in message)))).toBe(true)
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
        for (const theme of ['light', 'dark'] as const) {
          await page.goto(`/usage-logs/common?requestId=${encodeURIComponent(captures[0].detail.request_id)}&match=exact`)
          await setTheme(page, theme)
          const row = page.getByRole(width === 375 ? 'group' : 'row', { name: /^Log Details #/ }).first()
          await row.focus()
          await row.press('Enter')
          const detail = page.getByRole('dialog', { name: /^Log Details/ })
          await detail.getByRole('button', { name: /^Original Request/ }).click()
          await expect(detail.getByText('real-session-turn-1', { exact: true })).toBeVisible()
          await detail.getByRole('button', { name: 'Session', exact: true }).click()
          const session = page.getByRole('dialog', { name: 'Session', exact: true })
          const turnButtons = session.getByRole('button', { name: /^Turn / })
          await expect(turnButtons).toHaveCount(3)
          for (const [index, turn] of turns.entries()) {
            await expect(turnButtons.nth(index)).toContainText(`Turn ${turn.turn_seq}`)
          }
          await turnButtons.last().click()
          await session.getByRole('button', { name: /^Original Request/ }).click()
          await expect(session.getByText('real-session-turn-3', { exact: true })).toBeVisible()
          await session.getByRole('button', { name: 'JSON tree', exact: true }).click()
          await expect(session.getByRole('button', { name: 'Collapse messages' })).toBeVisible()
          await session.getByRole('button', { name: 'Raw', exact: true }).click()
          await expect(session.getByLabel('Raw request', { exact: true })).toHaveText(captures[2].body)
          const downloading = page.waitForEvent('download')
          await session.getByRole('button', { name: 'Download', exact: true }).click()
          const download = await downloading
          const downloaded = await download.path()
          expect(downloaded).not.toBeNull()
          expect(await readFile(downloaded!)).toEqual(Buffer.from(captures[2].body))
          await page.screenshot({ path: testInfo.outputPath(`real-session-${theme}-${width}.png`), fullPage: true })
          await page.keyboard.press('Escape')
          await expect(session).toHaveCount(0)
          await page.keyboard.press('Escape')
          await expect(detail).toHaveCount(0)
        }
      }
      const denied = await browser.newContext({ baseURL: origin })
      try {
        const response = await denied.request.get(`/api/log/session/${encodeURIComponent(sessionId)}`, { maxRedirects: 0, maxRetries: 0 })
        expect([401, 403]).toContain(response.status())
        await response.dispose()
      } finally {
        await denied.close()
      }
    } finally {
      try {
        if (channelId) await apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' })
      } finally {
        try {
          await apiRequest(page, '/api/option/batch', { method: 'PUT', data: { options: restore } })
        } finally {
          await new Promise<void>((resolve, reject) => provider.close((error) => error ? reject(error) : resolve()))
        }
      }
    }
  })

  test('observe hits reach upstream and stay private in desktop and collapsed mobile logs', async ({ page, browser }, testInfo) => {
    test.setTimeout(180_000)
    await loginAsRoot(page)
    const origin = new URL(page.url()).origin
    const suffix = randomUUID().slice(0, 8)
    const model = `gpt-4o-mini-audit-${suffix}`
    const username = `audit-hit-${suffix}`
    const password = 'E2e-Audit-Observe-Passw0rd!'
    const privateRule = `private-rule-${suffix}`
    const privateKeyword = `private-word-${suffix}`
    const ruleInstance = `rp_rule_${suffix}`
    const wordInstance = `rp_word_${suffix}`
    const saved = await apiRequest<{ instances: Record<string, unknown>[] }>(page, '/api/request_plugin/instances')
    const originalInstances = saved.data?.instances
    if (!originalInstances) throw new Error('The real request-plugin instance list must exist')
    const cleanup: (() => Promise<unknown>)[] = []
    let upstreamRequests = 0
    const provider = createServer((request, response) => {
      request.resume()
      request.on('end', () => {
        if (request.method !== 'POST' || request.url !== '/v1/chat/completions') {
          response.writeHead(404).end()
          return
        }
        upstreamRequests += 1
        response.writeHead(200, { 'Content-Type': 'application/json' })
        response.end(JSON.stringify({
          id: `observe-${suffix}`, object: 'chat.completion', created: 1_780_000_000,
          model: 'gpt-4o-mini',
          choices: [{ index: 0, message: { role: 'assistant', content: 'Observed request accepted' }, finish_reason: 'stop' }],
          usage: { prompt_tokens: 12, completion_tokens: 5, total_tokens: 17 },
        }))
      })
    })
    await new Promise<void>((resolve, reject) => {
      provider.once('error', reject)
      provider.listen(0, '127.0.0.1', resolve)
    })
    cleanup.push(() => new Promise<void>((resolve, reject) => {
      provider.close((error) => error ? reject(error) : resolve())
    }))
    try {
      cleanup.push(() => apiRequest(page, '/api/request_plugin/instances', {
        method: 'PUT', data: { instances: originalInstances },
      }))
      await apiRequest(page, '/api/request_plugin/instances', {
        method: 'PUT',
        data: { instances: [...originalInstances, ...[ruleInstance, wordInstance].map((id) => ({
          id, name: id, plugin: 'request-filter', enabled: true, global: false, groups: [], models: [model],
          config: {
            rules: id === ruleInstance ? [{ id: privateRule, pattern: privateRule, type: 'keyword' }] : [],
            keywords: id === wordInstance ? privateKeyword : '',
            hitAction: 'observe', scope: 'all', replies: false,
          },
        }))] },
      })
      const address = provider.address()
      if (!address || typeof address === 'string') throw new Error('The observe upstream needs a loopback port')
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: { mode: 'single', channel: {
          name: `e2e-audit-observe-${suffix}`, type: 1, status: 1,
          key: 'observe-upstream-fixture', models: model, group: 'default',
          base_url: `http://127.0.0.1:${address.port}`,
          model_mapping: JSON.stringify({ [model]: 'gpt-4o-mini' }),
          setting: JSON.stringify({ request_plugins: [ruleInstance, wordInstance] }),
        } },
      })
      const channelId = created.data?.ids[0]
      if (!channelId) throw new Error('The observe channel must be created')
      cleanup.push(() => apiRequest(page, `/api/channel/${channelId}`, { method: 'DELETE' }))
      await apiRequest(page, '/api/user/', { method: 'POST', data: { username, password, role: 1 } })
      const users = await apiRequest<{ items: { id: number; username: string }[] }>(page, '/api/user/search', { params: { keyword: username } })
      const user = users.data?.items.find((item) => item.username === username)
      if (!user) throw new Error('The observe log owner must exist')
      cleanup.push(async () => {
        const proof = await apiRequest<{ proof_token: string }>(page, '/api/verify', {
          method: 'POST', data: { scope: 'admin.user.delete', context: { user_id: user.id }, method: 'password', password: rootPassword },
        })
        expect(proof.data?.proof_token).toBeTruthy()
        await apiRequest(page, `/api/user/${user.id}`, { method: 'DELETE', headers: { 'X-Security-Proof': proof.data!.proof_token } })
      })
      await apiRequest(page, '/api/user/manage', { method: 'POST', data: { id: user.id, action: 'add_quota', mode: 'add', value: 1_000_000 } })
      const userContext = await browser.newContext({ locale: 'en-US', baseURL: origin })
      cleanup.push(() => userContext.close())
      const userPage = await userContext.newPage()
      await loginAs(userPage, username, password)
      await apiRequest(userPage, '/api/user/setting', {
        method: 'PUT', data: { notify_type: 'email', quota_warning_threshold: 0, accept_unset_model_ratio_model: true },
      })
      const response = await userPage.request.post(`${origin}/pg/chat/completions`, {
        headers: { ...(await sessionHeaders(userPage)), Origin: origin },
        data: { model, messages: [{ role: 'user', content: `Public fixture text ${privateRule} ${privateKeyword}` }], stream: false },
        maxRedirects: 0, maxRetries: 0, timeout: 60_000,
      })
      try {
        expect(response.ok()).toBe(true)
        expect(await response.json()).toMatchObject({ choices: [{ message: { content: 'Observed request accepted' } }] })
      } finally {
        await response.dispose()
      }
      expect(upstreamRequests).toBe(1)
      type ObserveRow = { id: number; request_id: string; other: string }
      const fixture: { row?: ObserveRow } = {}
      await expect.poll(async () => {
        const logs = await apiRequest<{ items: ObserveRow[] }>(page, '/api/log/', {
          params: { channel: channelId, username, type: 2, p: 1, page_size: 20 },
        })
        fixture.row = logs.data?.items.find((item) => item.request_id !== '')
        return fixture.row?.request_id ?? ''
      }, { timeout: 30_000 }).not.toBe('')
      const row = fixture.row
      if (!row) throw new Error('The allowed request must persist a real usage row')
      const other = JSON.parse(row.other) as {
        admin_info?: { request_plugins?: { instance: string; action: string; hit_action?: string; findings?: { rule: string; category?: string; count: number }[] }[] }
      }
      expect(other.admin_info?.request_plugins).toEqual(expect.arrayContaining([
        expect.objectContaining({ instance: ruleInstance, action: 'continue', hit_action: 'observe', findings: [{ rule: privateRule, count: 1 }] }),
        expect.objectContaining({ instance: wordInstance, action: 'continue', hit_action: 'observe', findings: [{ rule: 'keywords', category: privateKeyword, count: 1 }] }),
      ]))
      const self = await apiRequest<{ items: ObserveRow[] }>(userPage, '/api/log/self', {
        params: { request_id: row.request_id, type: 2, p: 1, page_size: 20, match: 'exact' },
      })
      const selfRow = self.data?.items.find((item) => item.request_id === row.request_id)
      if (!selfRow) throw new Error('The regular user must see their own observed request')
      for (const privateValue of ['hit_action', 'keywords', 'category', privateRule, privateKeyword, ruleInstance, wordInstance]) {
        expect(selfRow.other).not.toContain(privateValue)
      }
      // The same real allow-and-flag result is ingested by the security center;
      // source/category filtering must not drop it as if it were an error-only log.
      type Interception = {
        request_id: string
        instance: string
        kind: string
        outcome: string
        categories: string[]
      }
      const intercepted = await apiRequest<{ items: Interception[]; total: number }>(page, `${BASE}/interceptions`, {
        params: { source: wordInstance, category: privateKeyword, p: 1, page_size: 50 },
      })
      expect(intercepted.data?.items).toEqual(expect.arrayContaining([
        expect.objectContaining({
          request_id: row.request_id, instance: wordInstance,
          kind: 'keyword_observed', outcome: 'observed', categories: [privateKeyword],
        }),
      ]))
      for (const width of [1440, 375]) {
        await page.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
        for (const theme of ['light', 'dark'] as const) {
          await openAuditPage(page)
          await setTheme(page, theme)
          await page.getByRole('tab', { name: 'Interception log', exact: true }).click()
          await page.getByLabel('Rule instance or plugin', { exact: true }).fill(wordInstance)
          const filtered = page.waitForResponse((response) => {
            const url = new URL(response.url())
            return url.pathname === `${BASE}/interceptions` &&
              url.searchParams.get('source') === wordInstance &&
              url.searchParams.get('category') === privateKeyword
          })
          await page.getByLabel('Matched category', { exact: true }).fill(privateKeyword)
          expect((await filtered).ok()).toBe(true)
          const evidence = page.getByRole('button', { name: `Original Request: ${row.request_id}`, exact: true })
          // This fixture observes the same keyword on ingress and egress.
          const hits = page.getByRole('listitem').filter({ has: evidence })
          await expect(hits).toHaveCount(2)
          for (const stage of ['ingress', 'egress']) {
            const hit = hits.filter({ has: page.getByText(stage, { exact: true }) })
            await expect(hit).toHaveCount(1)
            await expect(hit.getByText('Observed', { exact: true })).toBeVisible()
            await expect(hit.getByText(privateKeyword, { exact: true })).toBeVisible()
          }
          const ingress = hits.filter({ has: page.getByText('ingress', { exact: true }) })
          await ingress.locator(evidence).click()
          const rawDialog = page.getByRole('dialog', { name: 'Original Request', exact: true })
          const content = rawDialog.getByRole('button', { name: /^Original Request/ })
          await expect(content).toHaveAttribute('aria-expanded', 'false')
          await content.click()
          await expect(rawDialog.getByText(`Public fixture text ${privateRule} ${privateKeyword}`, { exact: true })).toBeVisible()
          await expect.poll(() => page.evaluate(() =>
            document.documentElement.scrollWidth - document.documentElement.clientWidth
          )).toBeLessThanOrEqual(1)
          await page.screenshot({ path: testInfo.outputPath(`interception-${theme}-${width}.png`), fullPage: true })
          await page.keyboard.press('Escape')
          await expect(rawDialog).toHaveCount(0)
        }
      }
      const query = new URLSearchParams({ requestId: row.request_id, type: '2', match: 'exact' })
      for (const currentPage of [page, userPage]) {
        await currentPage.addInitScript(() => {
          localStorage.setItem('usage-logs:mobile-view-mode', 'compact')
        })
        const admin = currentPage === page
        for (const width of [1440, 375]) {
          await currentPage.setViewportSize({ width, height: width === 375 ? 812 : 1000 })
          for (const theme of ['light', 'dark'] as const) {
            if (!admin) await setTheme(page, theme)
            await currentPage.goto(`/usage-logs/common?${query}`)
            if (admin) await setTheme(currentPage, theme)
            await expect(currentPage.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
            // formatUserLogs gives a user display IDs (assignDisplayLogIds), so only the admin view
            // carries the real log ID. The exact requestId query leaves one row.
            const log = currentPage.getByRole(width === 375 ? 'group' : 'row', admin
              ? { name: `Log Details #${row.id}`, exact: true }
              : { name: /^Log Details #\d+$/ })
            await expect(log).toHaveCount(1)
            await expect(log).toBeVisible()
            if (width === 375) {
              await expect(log.locator('[data-slot="mobile-log-row"] button[aria-expanded]')).toHaveAttribute('aria-expanded', 'false')
            }
            const badge = log.getByText('Suspect hit', { exact: true })
            if (admin) {
              await expect(badge).toBeVisible()
            } else {
              await expect(badge).toHaveCount(0)
              await expect(log).not.toContainText(privateRule)
              await expect(log).not.toContainText(privateKeyword)
            }
            await currentPage.screenshot({ path: testInfo.outputPath(`observe-${admin ? 'admin' : 'user'}-${theme}-${width}.png`), fullPage: true })
            await log.focus()
            await log.press('Enter')
            const dialog = currentPage.getByRole('dialog', { name: /^Log Details/ })
            await expect(dialog.getByText(row.request_id, { exact: true })).toBeVisible()
            if (admin) {
              await expect(dialog.getByText('Request processing steps', { exact: true })).toBeVisible()
              await expect(dialog.getByText(privateRule, { exact: true }).first()).toBeVisible()
              await expect(dialog.getByText(privateKeyword, { exact: true }).first()).toBeVisible()
            } else {
              await expect(dialog.getByText('Request processing steps', { exact: true })).toHaveCount(0)
              for (const privateValue of ['hit_action', 'keywords', privateRule, privateKeyword, ruleInstance, wordInstance]) {
                await expect(dialog).not.toContainText(privateValue)
              }
            }
            await currentPage.keyboard.press('Escape')
            await expect(dialog).toHaveCount(0)
          }
        }
      }
    } finally {
      const failures: unknown[] = []
      for (const restore of cleanup.reverse()) {
        try {
          await restore()
        } catch (error) {
          failures.push(error)
        }
      }
      expect(failures, 'restore the instance list and remove every temporary fixture').toEqual([])
    }
  })

  test('does not offer recovery for an empty checkpoint after a key change', async ({ page }) => {
    await loginAsRoot(page)
    await page.route(`${BASE}/settings`, async (route) => {
      await route.fulfill({ json: { success: true, data: {
        retention_days: 30, retention_min_days: 0, retention_max_days: 36500,
        record_ip_enabled: true,
        chain: { supported: true, partial: false, generation: 1, verifiable: false, verified_rows: 0, total_rows: 0, reason: 'secret_changed' },
      } } })
    })
    await openAuditPage(page)
    await page.getByRole('tab', { name: 'Settings', exact: true }).click()
    const panel = page.getByRole('tabpanel')
    await expect(panel.getByText('0 / 0', { exact: true })).toBeVisible()
    await expect(panel.getByRole('button', { name: 'Start a new audit segment', exact: true })).toHaveCount(0)
  })

  test('starts a new segment after root verification and distinguishes old signatures', async ({ page }) => {
    await loginAsRoot(page)
    // Simulate the two key epochs without rotating the shared test server's key.
    // The real verification dialog, operation binding and proof endpoint still run.
    let recovered = false
    await page.route(`${BASE}/settings`, async (route) => {
      const chain = recovered
        ? { generation: 8, anchor_seq: 1, verifiable: true, verified_rows: 1, total_rows: 13, previous_key_rows: 12 }
        : { generation: 7, anchor_seq: 12, verifiable: false, verified_rows: 0, total_rows: 12, reason: 'secret_changed' }
      await route.fulfill({ json: { success: true, data: {
        retention_days: 30, retention_min_days: 0, retention_max_days: 36500,
        record_ip_enabled: true, chain: { supported: true, partial: false, ...chain },
      } } })
    })
    await page.route(`${BASE}/chain/segment`, async (route) => {
      const request = route.request()
      expect(request.method()).toBe('POST')
      expect(request.postDataJSON()).toEqual({ generation: 7 })
      expect(Boolean(await request.headerValue('x-security-proof'))).toBe(true)
      expect(recovered).toBe(false)
      recovered = true
      await route.fulfill({ json: { success: true, data: { generation: 8, event_id: 'segment-started' } } })
    })
    await openAuditPage(page)
    await page.getByRole('tab', { name: 'Settings', exact: true }).click()
    const panel = page.getByRole('tabpanel')
    const start = panel.getByRole('button', { name: 'Start a new audit segment', exact: true })
    await expect(panel.getByText(/A signing-key change does not by itself mean/)).toBeVisible()
    await start.click()
    await submitRootVerification(page, 'Start a new audit segment')
    await expect(panel.getByText('Only the current segment is verified. 12 earlier rows remain stored but cannot be verified without the previous key.')).toBeVisible()
    await expect(panel.getByText('1 / 13', { exact: true })).toBeVisible()
    await expect(start).toHaveCount(0)
  })

  test('lets a root operator clear the flagged prehash list only after step-up verification', async ({ page }) => {
    await loginAsRoot(page)
    const state = {
      items: [
        {
          hash: 'a'.repeat(64),
          user_id: 7,
          category: 'malware',
          source: 'auto',
          rune_len: 30,
          preview: 'first flagged message',
          created_at: 1788600000,
        },
      ],
    }
    await page.route((url) => url.pathname === `${BASE}/prehash`, async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      await route.fulfill({
        json: {
          success: true,
          data: {
            items: state.items,
            total: state.items.length,
            page: 1,
            page_size: 20,
          },
        },
      })
    })
    let clearRequests = 0
    await page.route(`**${BASE}/prehash/clear`, async (route) => {
      clearRequests += 1
      expect(route.request().method()).toBe('POST')
      expect(Boolean(await route.request().headerValue('x-security-proof'))).toBe(true)
      state.items = []
      await route.fulfill({ json: { success: true, data: { removed: 1 } } })
    })
    await openAuditPage(page)
    await page.getByRole('tab', { name: 'Flagged messages', exact: true }).click()
    const panel = page.getByRole('tabpanel')
    await expect(panel.getByText('first flagged message', { exact: true })).toBeVisible()
    await panel.getByRole('button', { name: 'Clear flagged messages', exact: true }).click()
    const confirm = page.getByRole('alertdialog')
    await expect(confirm).toBeVisible()
    await confirm.getByRole('button', { name: 'Clear flagged messages', exact: true }).click()
    await expect(
      page.getByRole('dialog', { name: 'Clear flagged messages', exact: true })
    ).toBeVisible()
    expect(clearRequests).toBe(0)
    await submitRootVerification(page, 'Clear flagged messages')
    await expect.poll(() => clearRequests).toBe(1)
    await expect(panel.getByText('first flagged message', { exact: true })).toHaveCount(0)
    await expect(
      panel.getByText('No flagged message has been added to the global list yet.', { exact: true })
    ).toBeVisible()
  })

  test('shows the flagged prehash list and the root-only admit and clear actions', async ({ page }) => {
    await loginAsRoot(page)
    await page.route((url) => url.pathname === `${BASE}/prehash`, async (route) => {
      if (route.request().method() !== 'GET') return route.continue()
      await route.fulfill({
        json: {
          success: true,
          data: { items: [], total: 0, page: 1, page_size: 20 },
        },
      })
    })
    await openAuditPage(page)
    await page.getByRole('tab', { name: 'Flagged messages', exact: true }).click()
    const panel = page.getByRole('tabpanel')
    await expect(panel.getByText('Flagged messages', { exact: true })).toBeVisible()
    await expect(
      panel.getByText('No flagged message has been added to the global list yet.', { exact: true })
    ).toBeVisible()
    await expect(
      panel.getByRole('button', { name: 'Add to flagged list', exact: true })
    ).toBeVisible()
    await expect(
      panel.getByRole('button', { name: 'Clear flagged messages', exact: true })
    ).toBeVisible()
    await expect(panel.getByLabel('Message text', { exact: true })).toBeVisible()
  })

  // Workers=1 and serial mode exclude concurrent suite mutations. Keep the
  // full-store assertion: pending outbox delivery is a server clear-fence
  // contract, not a reason to accept surviving pre-clear history here.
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
    // The success prompt renders both in the Settings panel's clear status and
    // as a notification toast. Scope it to the Settings panel so the assertion
    // names the prompt it checks instead of matching both elements.
    const settingsPanel = page.getByRole('tabpanel', {
      name: 'Settings',
      exact: true,
    })
    await expect(
      settingsPanel.getByText('Audit records cleared', { exact: true })
    ).toBeVisible()

    // Re-seed so later specs and manual inspection still have audit history.
    await seedAuditRow(page).then((next) => next.restore())
    await seeded.restore()
  })
})
