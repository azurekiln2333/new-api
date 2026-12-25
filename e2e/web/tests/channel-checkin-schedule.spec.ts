import { randomUUID } from 'node:crypto'

import { expect, test, type Locator, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot, sessionHeaders } from './helpers/auth'

type CheckinSummary = {
  channel_id: number
  account_id?: number
  daily_time?: string
  time_zone?: string
  jitter_minutes?: number
  paused?: boolean
  next_run_at?: number
  result?: string
  human_reason?: string
}

async function openCheckinPanel(
  page: Page,
  channelId: number,
  channelName: string,
  expectSchedule: boolean
): Promise<Locator> {
  const row = page.locator(`[data-sortable-id="channel:${channelId}"]`)
  await expect(row).toBeVisible()
  await row.getByRole('button', { name: channelName, exact: true }).click()
  const details = page.getByRole('dialog', { name: channelName, exact: true })
  await expect(details).toBeVisible()
  const checkin = details.getByRole('region', {
    name: 'Channel check-in',
    exact: true,
  })
  await expect(checkin).toBeVisible()
  if (expectSchedule) {
    await expect(
      checkin.getByLabel('Daily check-in time', { exact: true }),
      'The check-in panel must offer the schedule editor to a bound channel.'
    ).toBeVisible()
  }
  return checkin
}

async function getSummary(
  page: Page,
  channelId: number
): Promise<CheckinSummary | null> {
  const response = await page.request.get(
    new URL(`/api/channel/${channelId}/checkin`, page.url()).toString(),
    { headers: await sessionHeaders(page), maxRedirects: 0, maxRetries: 0 }
  )
  if (response.status() === 409) {
    await response.dispose()
    return null
  }
  expect(response.ok()).toBe(true)
  const body = (await response.json()) as {
    success: boolean
    data?: CheckinSummary
  }
  await response.dispose()
  return body.success ? (body.data ?? null) : null
}

async function createSiteChannel(
  page: Page,
  prefix: string,
  site: string
): Promise<number> {
  const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
    method: 'POST',
    data: {
      mode: 'single',
      channel: {
        name: `${prefix}-channel`,
        type: 1,
        key: `r73-schedule-key-${prefix}`,
        base_url: site,
        models: 'gpt-4o-mini',
        group: 'default',
        site_type: 'newapi',
      },
    },
  })
  const channelId = created.data?.ids?.[0] ?? 0
  expect(channelId).toBeGreaterThan(0)
  return channelId
}

async function bindAccount(
  page: Page,
  channelId: number,
  prefix: string,
  site: string
): Promise<number> {
  const existing = await getSummary(page, channelId)
  if (existing && (existing.account_id ?? 0) > 0) {
    return existing.account_id ?? 0
  }
  const account = await apiRequest<{ id?: number }>(page, '/api/account/', {
    method: 'POST',
    data: {
      name: `${prefix}-account`,
      platform: 'newapi',
      type: 'apikey',
      status: 'active',
      credentials: {
        site_url: site,
        access_token: `r73-schedule-token-${prefix}`,
        user_id: '73',
        auth_mode: 'token',
      },
    },
  })
  const accountId = account.data?.id ?? 0
  expect(accountId).toBeGreaterThan(0)
  const bound = await apiRequest<{ summary?: CheckinSummary }>(
    page,
    `/api/channel/${channelId}/checkin/status`,
    {
      method: 'POST',
      params: { account_id: accountId },
      data: {},
    }
  )
  if (!bound.data?.summary) {
    throw new Error('The check-in binding did not return a summary')
  }
  return accountId
}

for (const viewport of [
  { name: 'desktop', width: 1440, height: 1000 },
  { name: 'mobile', width: 390, height: 844 },
]) {
  test(`${viewport.name} channel check-in schedule edits, survives reload, pauses and resumes`, async ({
    page,
  }, testInfo) => {
    test.setTimeout(180_000)
    await page.setViewportSize({
      width: viewport.width,
      height: viewport.height,
    })
    await loginAsRoot(page)
    const prefix = `r73-schedule-${randomUUID().slice(0, 8)}`
    const name = `${prefix}-channel`
    const site = `https://${prefix}.example.invalid`
    let channelId = 0
    let accountId = 0

    try {
      channelId = await createSiteChannel(page, prefix, site)
      await page.evaluate(() => {
        localStorage.setItem('channels:view-mode', 'table')
        localStorage.setItem('channel-status-filter', 'all')
        localStorage.setItem('enable-tag-mode', 'false')
      })
      accountId = await bindAccount(page, channelId, prefix, site)

      await page.goto(`/channels/?filter=${prefix}`)
      const panel = await openCheckinPanel(page, channelId, name, true)
      await expect(panel.getByText('Check-in schedule')).toBeVisible()
      const timeInput = panel.getByLabel('Daily check-in time', { exact: true })
      const jitterInput = panel.getByLabel('Random delay (minutes)', {
        exact: true,
      })
      const zoneSelect = panel.getByLabel('Time zone', { exact: true })
      const pausedSwitch = panel.getByRole('switch', {
        name: 'Pause automatic check-ins',
        exact: true,
      })
      await expect(timeInput).toBeVisible()
      await expect(zoneSelect).toBeVisible()
      await expect(jitterInput).toBeVisible()
      await expect(pausedSwitch).toBeVisible()

      const saveButton = panel.getByRole('button', {
        name: 'Save schedule',
        exact: true,
      })
      await expect(saveButton).toBeDisabled()

      await timeInput.fill('09:30')
      await jitterInput.fill('15')
      await zoneSelect.selectOption('Asia/Shanghai')
      await expect(
        panel.getByText('Unsaved changes', { exact: true })
      ).toBeVisible()
      await saveButton.click()
      await expect(
        panel.getByText('Schedule saved', { exact: true })
      ).toBeVisible()

      const saved = await getSummary(page, channelId)
      expect(saved).toMatchObject({
        daily_time: '09:30',
        time_zone: 'Asia/Shanghai',
        jitter_minutes: 15,
        paused: false,
      })

      // Pause: only automatic check-ins stop; the summary carries the flag.
      await pausedSwitch.click()
      await saveButton.click()
      await expect(
        panel.getByText('Schedule saved', { exact: true })
      ).toBeVisible()
      await expect(
        panel.getByText('Check-in paused', { exact: true })
      ).toBeVisible()
      expect(await getSummary(page, channelId)).toMatchObject({ paused: true })
      await testInfo.attach(`checkin-schedule-paused-${viewport.width}.png`, {
        body: await page.screenshot(),
        contentType: 'image/png',
      })

      await page.keyboard.press('Escape')
      await page.reload()
      const reopened = await openCheckinPanel(page, channelId, name, true)
      await expect(
        reopened.getByLabel('Daily check-in time', { exact: true })
      ).toHaveValue('09:30')
      await expect(
        reopened.getByLabel('Random delay (minutes)', { exact: true })
      ).toHaveValue('15')
      await expect(
        reopened.getByLabel('Time zone', { exact: true })
      ).toHaveValue('Asia/Shanghai')
      await expect(
        reopened.getByRole('switch', {
          name: 'Pause automatic check-ins',
          exact: true,
        })
      ).toHaveAttribute('aria-checked', 'true')
      await expect(
        reopened.getByText('Check-in paused', { exact: true })
      ).toBeVisible()

      // Resume.
      await reopened
        .getByRole('switch', { name: 'Pause automatic check-ins', exact: true })
        .click()
      await reopened
        .getByRole('button', { name: 'Save schedule', exact: true })
        .click()
      await expect(
        reopened.getByText('Schedule saved', { exact: true })
      ).toBeVisible()
      expect(await getSummary(page, channelId)).toMatchObject({ paused: false })
      await expect(
        reopened.getByText('Check-in paused', { exact: true })
      ).toHaveCount(0)
      await testInfo.attach(`checkin-schedule-${viewport.width}.png`, {
        body: await page.screenshot(),
        contentType: 'image/png',
      })
    } finally {
      if (channelId > 0) {
        try {
          await apiRequest(page, `/api/channel/${channelId}`, {
            method: 'DELETE',
          })
        } catch {
          // The channel may already be gone; nothing else to clean here.
        }
      }
      if (accountId > 0 && !page.isClosed()) {
        const ids = [accountId]
        const proof = await apiRequest<{ proof_token: string }>(
          page,
          '/api/verify',
          {
            method: 'POST',
            data: {
              method: 'password',
              password: process.env.E2E_ROOT_PASSWORD ?? 'E2e-Root-Passw0rd!',
              scope: 'admin.account.manage',
              context: { action: 'delete', ids },
            },
          }
        )
        await apiRequest(page, '/api/account/batch/delete', {
          method: 'POST',
          headers: { 'X-Security-Proof': proof.data?.proof_token ?? '' },
          data: { ids },
        })
      }
    }
  })
}

test('channel check-in verification-code sign-in posts only the typed code', async ({
  page,
}, testInfo) => {
  test.setTimeout(180_000)
  await page.setViewportSize({ width: 1440, height: 1000 })
  await loginAsRoot(page)
  const prefix = `r73-login-${randomUUID().slice(0, 8)}`
  const name = `${prefix}-channel`
  const site = `https://${prefix}.example.invalid`
  let channelId = 0

  try {
    channelId = await createSiteChannel(page, prefix, site)
    let loginRequest: { code?: string } | null = null
    await page.route(`**/api/channel/${channelId}/checkin`, async (route) => {
      if (route.request().method() !== 'GET') {
        await route.fallback()
        return
      }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          success: true,
          message: '',
          data: {
            channel_id: channelId,
            pending_action: '',
            request_id: 'e2e-code-required',
            result: 'requires_human',
            human_reason: 'code_required',
            last_checked_at: 1_700_000_100,
            last_confirmed_at: 0,
            next_run_at: 1_700_100_000,
            daily_time: '08:00',
            time_zone: 'UTC',
            jitter_minutes: 0,
            paused: false,
          },
        }),
      })
    })
    await page.route(
      `**/api/channel/${channelId}/checkin/login`,
      async (route) => {
        loginRequest = route.request().postDataJSON() as { code?: string }
        await route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({
            success: true,
            message: '',
            data: {
              channel_id: channelId,
              pending_action: '',
              request_id: 'e2e-code-accepted',
              result: 'eligible',
              human_reason: '',
              last_checked_at: 1_700_000_100,
              last_confirmed_at: 0,
              next_run_at: 1_700_100_000,
              daily_time: '08:00',
              time_zone: 'UTC',
              jitter_minutes: 0,
              paused: false,
            },
          }),
        })
      }
    )

    await page.goto(`/channels/?filter=${prefix}`)
    const panel = await openCheckinPanel(page, channelId, name, false)
    await expect(
      panel.getByText(
        'This account needs a verification code to sign in again.'
      )
    ).toBeVisible()
    const codeInput = panel.getByLabel('Verification code', { exact: true })
    const signIn = panel.getByRole('button', {
      name: 'Sign in again',
      exact: true,
    })
    await expect(signIn).toBeDisabled()
    await codeInput.fill('123456')
    await expect(signIn).toBeEnabled()
    await signIn.click()
    await expect(
      panel.getByText('Ready to check in', { exact: true })
    ).toBeVisible()
    expect(loginRequest).toEqual({ code: '123456' })
    await testInfo.attach('checkin-login-1440.png', {
      body: await page.screenshot(),
      contentType: 'image/png',
    })

    await page.setViewportSize({ width: 390, height: 844 })
    await testInfo.attach('checkin-login-390.png', {
      body: await page.screenshot(),
      contentType: 'image/png',
    })
  } finally {
    if (channelId > 0) {
      try {
        await apiRequest(page, `/api/channel/${channelId}`, {
          method: 'DELETE',
        })
      } catch {
        // The channel may already be gone; nothing else to clean here.
      }
    }
  }
})
