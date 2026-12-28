import { expect, test, type Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }

// Worker proxy settings live under Operations. The e2e gateway has no worker
// configured, so the saved settings report the concrete not-configured reason.
// The test button is routed against the real backend route; screenshots use
// testInfo.attach so they land in the report at both widths.
async function openWorkerSettings(page: Page): Promise<void> {
  await page.goto('/system-settings/operations/worker')
  await expect(
    page.getByRole('heading', { name: 'Worker Proxy', exact: true })
  ).toBeVisible()
}

test('worker proxy test connection: unsaved changes block the test, the saved state reports not configured (1440 and 390)', async ({
  page,
}, testInfo) => {
  await loginAsRoot(page)
  const options = await apiRequest<SystemOption[]>(page, '/api/option/')
  const original = options.data?.filter((option) =>
    ['WorkerUrl', 'WorkerValidKey'].includes(option.key)
  )
  if (!original || original.length !== 2) {
    throw new Error('Worker options are missing from the isolated system')
  }

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: [
          { key: 'WorkerUrl', value: '' },
          { key: 'WorkerValidKey', value: '' },
        ],
      },
    })

    for (const width of [1440, 390]) {
      await page.setViewportSize({ width, height: 900 })
      await openWorkerSettings(page)

      const testButton = page.getByRole('button', {
        name: 'Test connection',
        exact: true,
      })
      await expect(testButton).toBeEnabled()
      await expect(
        page.getByText('Save changes to test the connection', { exact: true })
      ).toHaveCount(0)

      // An unsaved edit disables the test with an inline explanation.
      await page
        .getByLabel('Worker URL', { exact: true })
        .fill('https://unsaved-worker.example.workers.dev')
      await expect(testButton).toBeDisabled()
      await expect(
        page.getByText('Save changes to test the connection', { exact: true })
      ).toBeVisible()
      await page.getByRole('button', { name: 'Reset', exact: true }).click()
      await expect(testButton).toBeEnabled()

      // The saved (empty) configuration reports the concrete reason inline.
      await testButton.click()
      await expect(
        page.getByText('Worker URL is not configured', { exact: true })
      ).toBeVisible()
      await expect(page.getByRole('dialog')).toHaveCount(0)

      await testInfo.attach(`worker-proxy-test-${width}`, {
        body: await page.screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })
    }
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: original },
    })
  }
})
