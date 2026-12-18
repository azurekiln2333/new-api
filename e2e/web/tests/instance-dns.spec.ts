import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('Cloudflare rotation starts disabled and the root form never reloads a token', async ({ page }) => {
  await loginAsRoot(page)
  const { data } = await apiRequest<Record<string, unknown>>(
    page,
    '/api/system-info/cloudflare'
  )
  expect(data).toMatchObject({ enabled: false, token_configured: false })
  expect(data).not.toHaveProperty('token')
  await page.goto('/system-settings/operations/cloudflare')
  const token = page.getByLabel('Cloudflare API token', { exact: true })
  await expect(token).toHaveAttribute('type', 'password')
  await expect(page.getByRole('button', { name: 'Test connection', exact: true })).toBeVisible()
  await token.fill('unsaved-test-placeholder')
  await page.reload()
  await expect(token).toHaveValue('')
  await expect(page.getByText('Cloudflare Origin CA', { exact: true })).toBeVisible()
})

type SecretBoxStatus = {
  configured: boolean
  mismatched_nodes: string[]
  unreported_nodes: string[]
}

const SECRET_BOX_STATUS_PATH = '/api/system-info/secret-box/status'

async function openSystemInfo(page: Page) {
  await page.goto('/system-info')
  await expect(
    page.getByRole('heading', { name: 'Instances', exact: true })
  ).toBeVisible()
}

/** The instance section and its table render once its own reads settle. */
function loadedInstancePanel(page: Page) {
  const panel = page.locator('section[aria-busy="false"]')
  return panel.filter({ has: page.getByRole('columnheader', { name: 'Instances', exact: true }) })
}

async function fulfillSecretBoxStatus(
  page: Page,
  data: SecretBoxStatus
): Promise<void> {
  await page.route(`**${SECRET_BOX_STATUS_PATH}`, (route) =>
    route.fulfill({ json: { success: true, message: '', data } })
  )
}

test('secret-box status API is root-only, uncached and reports only node names', async ({
  page,
  browser,
}) => {
  await loginAsRoot(page)
  await expect
    .poll(async () => {
      const { data } = await apiRequest<{ node_name: string }[]>(
        page,
        '/api/system-info/instances'
      )
      return data?.length ?? 0
    })
    .toBeGreaterThan(0)

  const status = await apiRequest<SecretBoxStatus>(page, SECRET_BOX_STATUS_PATH)
  expect(status.data).not.toBeNull()
  expect(typeof status.data?.configured).toBe('boolean')
  expect(Array.isArray(status.data?.mismatched_nodes)).toBe(true)
  expect(Array.isArray(status.data?.unreported_nodes)).toBe(true)
  expect(Object.keys(status.data ?? {}).sort()).toEqual([
    'configured',
    'mismatched_nodes',
    'unreported_nodes',
  ])

  const responsePromise = page.waitForResponse(
    (response) =>
      new URL(response.url()).pathname === SECRET_BOX_STATUS_PATH &&
      response.request().resourceType() === 'xhr'
  )
  await openSystemInfo(page)
  const response = await responsePromise
  expect(response.status()).toBe(200)
  expect(response.headers()['cache-control']).toContain('no-store')
  const anonymous = await browser.newContext()
  try {
    const anonymousResponse = await anonymous.request.get(
      new URL(SECRET_BOX_STATUS_PATH, new URL(page.url()).origin).toString(),
      { maxRedirects: 0, timeout: 10_000 }
    )
    expect([401, 403, 307, 308]).toContain(anonymousResponse.status())
    expect(await anonymousResponse.text()).not.toContain('configured')
  } finally {
    await anonymous.close()
  }

  await expect(loadedInstancePanel(page)).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
  expect(await response.text()).not.toMatch(/fingerprint|secret_box|previous/i)
})

test('a healthy secret-box status shows no warning', async ({ page }) => {
  await loginAsRoot(page)
  await fulfillSecretBoxStatus(page, {
    configured: true,
    mismatched_nodes: [],
    unreported_nodes: [],
  })
  await openSystemInfo(page)
  await expect(loadedInstancePanel(page)).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('a disabled secret-box configuration shows no warning', async ({ page }) => {
  await loginAsRoot(page)
  await fulfillSecretBoxStatus(page, {
    configured: false,
    mismatched_nodes: [],
    unreported_nodes: [],
  })
  await openSystemInfo(page)
  await expect(loadedInstancePanel(page)).toBeVisible()
  await expect(page.getByRole('alert')).toHaveCount(0)
})

test('mismatched and unreported live nodes stay visible on desktop and mobile', async ({
  page,
}) => {
  await loginAsRoot(page)
  await fulfillSecretBoxStatus(page, {
    configured: true,
    mismatched_nodes: ['worker-mismatch', 'worker-other'],
    unreported_nodes: ['worker-legacy'],
  })
  await openSystemInfo(page)
  const alert = page
    .getByRole('alert')
    .filter({ hasText: 'Instance secret-box keys need attention' })
  await expect(alert).toBeVisible()
  await expect(alert).toContainText('Key mismatch (2)')
  await expect(alert).toContainText('worker-mismatch, worker-other')
  await expect(alert).toContainText('Not reported (1)')
  await expect(alert).toContainText('worker-legacy')

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(alert).toBeVisible()
  await expect(alert).toContainText('worker-mismatch, worker-other')
  await expect(alert).toContainText('worker-legacy')
})

test('a failed secret-box status read warns and the refresh button clears it', async ({
  page,
}) => {
  await loginAsRoot(page)
  let fail = true
  await page.route(`**${SECRET_BOX_STATUS_PATH}`, (route) =>
    route.fulfill({
      status: fail ? 500 : 200,
      contentType: 'application/json',
      json: fail
        ? { success: false, message: 'status unavailable', data: null }
        : {
            success: true,
            message: '',
            data: {
              configured: true,
              mismatched_nodes: ['worker-mismatch'],
              unreported_nodes: [],
            },
          },
    })
  )
  await page.goto('/system-info')
  const failed = page
    .getByRole('alert')
    .filter({ hasText: 'We could not load the secret-box key status.' })
  await expect(failed).toBeVisible()

  fail = false
  const refresh = page.getByRole('button', { name: 'Refresh', exact: true })
  await expect(refresh).toBeEnabled()
  await refresh.click()
  await expect(
    page.getByRole('alert').filter({ hasText: 'Instance secret-box keys need attention' })
  ).toBeVisible()
  await expect(failed).toHaveCount(0)
})
