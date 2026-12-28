import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

const totalCapacityKey = 'log_setting.total_capacity_bytes'
const totalCapacityLabel = 'Total log capacity (GB)'

type SavedOption = { key: string; value: string }
type LogStorageSummary = {
  total_capacity: {
    used_bytes: number | null
    disk_bytes: number | null
    limit_bytes: number
    measured_at: number
    last_sweep_at: number
    reason: string
    blocked_rows: number
    deleted_logs: number
    deleted_events: number
    deleted_contents: number
    target_percent: number
    engine: string
  }
}

test('total log capacity saves, reloads and renders estimated and disk usage', async ({
  page,
}) => {
  await loginAsRoot(page)
  const original = await apiRequest<SavedOption[]>(page, '/api/option/')
  const restore = (original.data ?? []).filter(
    (option) => option.key === totalCapacityKey
  )

  try {
    await page.goto('/system-settings/operations/logs')
    const input = page.getByRole('spinbutton', {
      name: totalCapacityLabel,
      exact: true,
    })
    const save = page.getByRole('button', {
      name: 'Save log settings',
      exact: true,
    })

    for (const value of [
      { gb: '5.25', bytes: 5250000000, display: '5.3 GB' },
      { gb: '0', bytes: 0, display: 'Unlimited' },
    ]) {
      await input.fill(value.gb)
      const savedResponse = page.waitForResponse(
        (response) =>
          new URL(response.url()).pathname === '/api/option/batch' &&
          response.request().method() === 'PUT'
      )
      await save.click()
      const saved = await savedResponse
      expect(saved.ok()).toBe(true)
      const payload = saved.request().postDataJSON() as {
        options: SavedOption[]
      }
      const update = payload.options.find(
        (option) => option.key === totalCapacityKey
      )
      expect(update).toEqual({ key: totalCapacityKey, value: value.bytes })
      await expect(save).toBeEnabled()

      await page.reload()
      await expect(input).toHaveValue(value.gb)
      await expect(
        page.getByText(`Total log capacity: ${value.display}`, { exact: true })
      ).toBeVisible()
      const storage = await apiRequest<LogStorageSummary>(
        page,
        '/api/option/log_storage'
      )
      expect(storage.data?.total_capacity.limit_bytes).toBe(value.bytes)
    }

    // The summary labels estimated usage separately from database disk size.
    // Usage is measured by the minute sweep while a limit is set, so a fresh
    // server still reports that it has no measurement.
    await expect(
      page.getByText(/^Estimated usage(: | has not been measured yet)/).first()
    ).toBeVisible()
    await expect(
      page.getByText('Database disk size: ', { exact: false }).first()
    ).toBeVisible()
    await expect(
      page
        .getByText(
          'Deleted space is reused by the database instead of shrinking the database file immediately.'
        )
        .first()
    ).toBeVisible()
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options:
          restore.length > 0 ? restore : [{ key: totalCapacityKey, value: 0 }],
      },
    })
  }
})

test('total log capacity validation rejects invalid values', async ({
  page,
}) => {
  await loginAsRoot(page)
  const original = await apiRequest<SavedOption[]>(page, '/api/option/')
  const restore = (original.data ?? []).filter(
    (option) => option.key === totalCapacityKey
  )

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [{ key: totalCapacityKey, value: 1000000000 }] },
    })
    let saves = 0
    page.on('request', (request) => {
      if (
        new URL(request.url()).pathname === '/api/option/batch' &&
        request.method() === 'PUT'
      ) {
        saves += 1
      }
    })
    await page.goto('/system-settings/operations/logs')
    const input = page.getByRole('spinbutton', {
      name: totalCapacityLabel,
      exact: true,
    })
    await expect(input).toHaveValue('1')
    for (const invalid of ['-1', '-0.0000000001', '9007200']) {
      await input.fill(invalid)
      await page
        .getByRole('button', { name: 'Save log settings', exact: true })
        .click()
      await expect(input).toHaveAttribute('aria-invalid', 'true')
      expect(saves).toBe(0)
      await page.reload()
      await expect(input).toHaveValue('1')
    }
  } finally {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options:
          restore.length > 0 ? restore : [{ key: totalCapacityKey, value: 0 }],
      },
    })
  }
})

for (const width of [1440, 390]) {
  test(`total log capacity summary fits the ${width}px viewport`, async ({
    page,
  }) => {
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: [{ key: totalCapacityKey, value: 1000000000 }] },
    })
    try {
      await page.goto('/system-settings/operations/logs')
      const input = page.getByRole('spinbutton', {
        name: totalCapacityLabel,
        exact: true,
      })
      await expect(input).toBeVisible()
      const summary = page.getByText('Total log capacity: 1 GB', {
        exact: true,
      })
      await expect(summary).toBeVisible()
      const overflow = await page.evaluate(
        () =>
          document.documentElement.scrollWidth -
          document.documentElement.clientWidth
      )
      expect(overflow).toBeLessThanOrEqual(1)
      // The settings scroll inside the page, so bring the summary into view.
      await summary.evaluate((element) =>
        element.scrollIntoView({ block: 'center' })
      )
      await test.info().attach(`log-total-capacity-${width}`, {
        body: await page.screenshot({ animations: 'disabled' }),
        contentType: 'image/png',
      })
    } finally {
      await apiRequest(page, '/api/option/batch', {
        method: 'PUT',
        data: { options: [{ key: totalCapacityKey, value: 0 }] },
      })
    }
  })
}
