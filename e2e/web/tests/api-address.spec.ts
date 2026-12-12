import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type SystemOption = { key: string; value: string }
type ApiEntry = {
  id: number
  url: string
  route: string
  description: string
  color: string
  node_name?: string
  hidden?: boolean
}
type ResourceSummary = {
  instances: {
    name: string
    entry_ids: number[]
    domains: string[]
    resources: {
      cpu_percent: number | null
      memory_percent: number | null
      storage_percent: number | null
    }
  }[]
}

const viewports = [
  { name: 'desktop', width: 1600, height: 1000, columns: 3 },
  { name: 'tablet', width: 900, height: 1000, columns: 2 },
  { name: 'mobile', width: 390, height: 844, columns: 1 },
] as const

test('API address cards preserve compact lines, details and visibility across desktop, tablet and mobile', async ({
  page,
  context,
  browser,
  baseURL,
}) => {
  await page.setViewportSize({ width: 1600, height: 1000 })
  await loginAsRoot(page)
  const options = await apiRequest<SystemOption[]>(page, '/api/option/')
  const original = options.data?.filter((option) =>
    ['console_setting.api_info', 'console_setting.api_info_enabled'].includes(
      option.key
    )
  )
  if (!original || original.length !== 2) {
    throw new Error('API address options are missing from the isolated system')
  }

  await expect
    .poll(async () => {
      const result = await apiRequest<{ node_name: string }[]>(
        page,
        '/api/system-info/instances'
      )
      return result.data?.length ?? 0
    })
    .toBeGreaterThan(0)
  const instanceResponse = await apiRequest<{ node_name: string }[]>(
    page,
    '/api/system-info/instances'
  )
  const node = instanceResponse.data?.[0]
  if (!node) {
    throw new Error('The isolated application has no reporting instance')
  }

  const origin = new URL(page.url()).origin
  const primary = Array.from({ length: 4 }, (_, index): ApiEntry => ({
    id: index + 1,
    url: `${origin}/v1/e2e-line-${index + 1}`,
    route: index === 0 ? 'E2E primary instance' : `E2E line ${index + 1}`,
    description: `E2E private-to-details description ${index + 1}`,
    color: 'blue',
    node_name: node.node_name,
  }))
  const secondary: ApiEntry[] = Array.from({ length: 3 }, (_, index) => ({
    id: index + 5,
    url: `${origin}/v1/e2e-secondary-${index + 1}`,
    route: `E2E secondary line ${index + 1}`,
    description: `E2E secondary details ${index + 1}`,
    color: 'green',
    node_name: 'e2e-non-reporting-instance',
  }))
  const unbound: ApiEntry[] = [
    {
      id: 8,
      url: primary[0].url,
      route: 'E2E unbound route',
      description: 'E2E unbound details',
      color: 'purple',
    },
    {
      id: 9,
      url: `${origin}/v1/e2e-other`,
      route: 'E2E long route '.repeat(6).trim(),
      description: 'E2E long route details',
      color: 'purple',
    },
  ]
  const hidden: ApiEntry = {
    id: 10,
    url: `${origin}/v1/e2e-hidden`,
    route: 'E2E hidden route',
    description: 'E2E hidden description',
    color: 'red',
    node_name: node.node_name,
    hidden: true,
  }
  const entries = [
    primary[0],
    secondary[0],
    unbound[0],
    ...primary.slice(1),
    ...secondary.slice(1),
    unbound[1],
    hidden,
  ]
  const anonymous = await browser.newContext({ baseURL })

  try {
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: {
        options: [
          { key: 'console_setting.api_info', value: JSON.stringify(entries) },
          { key: 'console_setting.api_info_enabled', value: true },
        ],
      },
    })

    const publicResponse = await anonymous.request.get('/api/status')
    expect(publicResponse.ok()).toBe(true)
    const publicStatus = (await publicResponse.json()) as {
      success: boolean
      data: { api_info: ApiEntry[] }
    }
    expect(publicStatus.success).toBe(true)
    expect(publicStatus.data.api_info.map((entry) => entry.id)).toEqual(
      entries.filter((entry) => !entry.hidden).map((entry) => entry.id)
    )
    for (const entry of publicStatus.data.api_info) {
      expect(entry).not.toHaveProperty('node_name')
      expect(entry).not.toHaveProperty('hidden')
    }
    for (const secret of [hidden.url, hidden.route, hidden.description]) {
      expect(JSON.stringify(publicStatus)).not.toContain(secret)
    }
    await publicResponse.dispose()

    const summary = await apiRequest<ResourceSummary>(
      page,
      '/api/status/instances'
    )
    expect(
      summary.data?.instances.map((instance) => instance.entry_ids)
    ).toEqual([primary.map((entry) => entry.id), secondary.map((entry) => entry.id)])
    expect(JSON.stringify(summary)).not.toContain(hidden.url)
    expect(JSON.stringify(summary)).not.toContain(hidden.route)
    expect(JSON.stringify(summary)).not.toContain(node.node_name)
    expect(summary.data?.instances[1].resources).toEqual({
      cpu_percent: null,
      memory_percent: null,
      storage_percent: null,
    })

    const anonymousSummary = await anonymous.request.get(
      '/api/status/instances'
    )
    expect(anonymousSummary.status()).toBe(401)
    await anonymousSummary.dispose()

    for (const viewport of viewports) {
      await page.setViewportSize({ width: viewport.width, height: viewport.height })
      await page.goto('/dashboard/overview')
      // Reload after fixture writes to discard the five-minute shared status cache.
      await page.reload()
      // Instance polling starts only when this panel intersects the viewport.
      await page.getByText('API Info', { exact: true }).scrollIntoViewIfNeeded()

      const apiPanel = page
        .getByText('API Info', { exact: true })
        .locator('xpath=ancestor::div[contains(@class, "rounded-2xl")][1]')
      const cards = apiPanel.getByRole('article')
      await expect(cards).toHaveCount(3)
      const large = apiPanel.getByRole('article', {
        name: primary[0].route,
        exact: true,
      })
      const small = apiPanel.getByRole('article', {
        name: secondary[0].route,
        exact: true,
      })
      const other = apiPanel.getByRole('article', {
        name: 'Other',
        exact: true,
      })
      for (const label of ['CPU', 'Memory', 'Storage']) {
        await expect(
          large.getByRole('group', { name: label, exact: true })
        ).toBeVisible()
        await expect(
          small.getByRole('group', { name: label, exact: true })
        ).toContainText('Unknown')
      }
      await expect(
        other.getByRole('group', { name: 'CPU', exact: true })
      ).toHaveCount(0)
      await expect(other.getByRole('button', { name: /^Routes:/ })).toHaveAttribute('aria-expanded', 'false')
      for (const entry of entries) {
        await expect(cards.getByText(entry.url, { exact: true })).toHaveCount(0)
        await expect(cards.getByText(entry.description, { exact: true })).toHaveCount(0)
      }
      await expect(cards.getByText(hidden.route, { exact: true })).toHaveCount(0)
      await expect(cards.getByText(node.node_name, { exact: true })).toHaveCount(0)

      const toggle = large.getByRole('button', { name: /^Routes:/ })
      await expect(toggle).toHaveAttribute('aria-expanded', 'false')
      const smallToggle = small.getByRole('button', { name: /^Routes:/ })
      const otherToggle = other.getByRole('button', { name: /^Routes:/ })
      await expect(smallToggle).toHaveAttribute('aria-expanded', 'false')
      await expect(otherToggle).toHaveAttribute('aria-expanded', 'false')
      await smallToggle.click()
      await otherToggle.click()
      for (const entry of unbound) {
        await expect(other.getByRole('button', { name: entry.route, exact: true })).toBeVisible()
      }
      for (const entry of secondary) {
        await expect(
          small.getByRole('button', { name: entry.route, exact: true })
        ).toBeVisible()
      }
      await expect(
        large.getByRole('button', { name: primary[1].route, exact: true })
      ).toHaveCount(0)
      const collapsedLargeBounds = await large.boundingBox()
      const otherBoundsBefore = await other.boundingBox()
      expect(collapsedLargeBounds).not.toBeNull()
      expect(otherBoundsBefore).not.toBeNull()

      await toggle.click()
      await expect(toggle).toHaveAttribute('aria-expanded', 'true')
      for (const entry of primary) {
        const entryLine = large.getByRole('group', {
          name: entry.route,
          exact: true,
        })
        await expect(
          entryLine.getByRole('button', { name: entry.route, exact: true })
        ).toBeVisible()
        await expect(
          entryLine.getByRole('button', {
            name: 'Test Latency',
            exact: true,
          })
        ).toBeEnabled()
        await expect(
          entryLine.getByRole('button', {
            name: 'External Speed Test',
            exact: true,
          })
        ).toBeEnabled()
        await expect(
          entryLine.getByRole('button', { name: 'Copy URL', exact: true })
        ).toBeEnabled()
      }
      const expandedLargeBounds = await large.boundingBox()
      const otherBoundsAfter = await other.boundingBox()
      expect(expandedLargeBounds).not.toBeNull()
      expect(otherBoundsAfter).not.toBeNull()
      expect(expandedLargeBounds!.height).toBeGreaterThan(
        collapsedLargeBounds!.height
      )
      expect(otherBoundsAfter!.height).toBeCloseTo(otherBoundsBefore!.height, 2)

      const grid = await large.evaluate((card) => {
        const style = getComputedStyle(card.parentElement!)
        return {
          alignment: style.alignItems,
          columns: style.gridTemplateColumns.split(' ').length,
        }
      })
      expect(grid.alignment).toBe('flex-start')
      expect(grid.columns).toBeGreaterThanOrEqual(1)
      // Columns follow the panel width, not the full viewport: the overview
      // now shares its desktop row with Performance health.
      expect(grid.columns).toBeLessThanOrEqual(viewport.columns)
      expect(
        await page.evaluate(
          () => document.documentElement.scrollWidth <= window.innerWidth
        )
      ).toBe(true)
      await apiPanel.screenshot({
        path: test.info().outputPath(`api-address-${viewport.name}.png`),
        animations: 'disabled',
      })

      const line = large.getByRole('group', {
        name: primary[1].route,
        exact: true,
      })
      const details = line.getByRole('button', {
        name: primary[1].route,
        exact: true,
      })
      await expect(details).toHaveAttribute('title', 'View details')
      await details.focus()
      await page.keyboard.press('Enter')
      const dialog = page.getByRole('dialog', {
        name: primary[1].route,
        exact: true,
      })
      await expect(dialog).toBeVisible()
      await expect(dialog.getByText(primary[1].url, { exact: true })).toBeVisible()
      await expect(
        dialog.getByText(primary[1].description, { exact: true })
      ).toBeVisible()
      await expect(dialog.getByText(hidden.url, { exact: true })).toHaveCount(0)
      await page.keyboard.press('Escape')
      await expect(dialog).toHaveCount(0)
      await expect(details).toBeFocused()

      await context.grantPermissions(['clipboard-read', 'clipboard-write'])
      await line.getByRole('button', { name: 'Copy URL', exact: true }).click()
      await expect
        .poll(() => page.evaluate(() => navigator.clipboard.readText()))
        .toBe(primary[1].url)
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await line.getByRole('button', { name: 'Test Latency', exact: true }).click()
      await expect(
        line.getByRole('button', { name: 'Test Latency', exact: true })
      ).toBeEnabled()
      await expect(line.getByText(/^\d+ms$/)).toBeVisible()
      // The exact external URL and noopener contract are covered by the React
      // suite; the hosted browser need not navigate to a third-party service.
      await expect(
        line.getByRole('button', { name: 'External Speed Test', exact: true })
      ).toBeEnabled()
      await expect(page.getByRole('dialog')).toHaveCount(0)
      await toggle.click()
      await expect(toggle).toHaveAttribute('aria-expanded', 'false')
      await expect(details).toHaveCount(0)
      await expect(
        large.getByRole('group', { name: 'CPU', exact: true })
      ).toBeVisible()
      await expect(
        small.getByRole('button', {
          name: secondary[0].route,
          exact: true,
        })
      ).toBeVisible()

      await page.goto('/keys')
      await page.getByRole('button', { name: 'API Addresses', exact: true }).click()
      await expect(page.getByText(primary[1].url, { exact: true })).toBeVisible()
      await expect(page.getByText(hidden.url, { exact: true })).toHaveCount(0)
      await expect(page.getByText(hidden.route, { exact: true })).toHaveCount(0)
      await page.goto('/system-settings/content/api-info')
      await expect(page.getByText(hidden.url, { exact: true })).toBeVisible()
      await expect(page.getByText('Hidden', { exact: true })).toBeVisible()
      await expect(
        page.getByText(node.node_name, { exact: true }).first()
      ).toBeVisible()
      const saved = await apiRequest<SystemOption[]>(page, '/api/option/')
      const savedEntries = saved.data?.find(
        (option) => option.key === 'console_setting.api_info'
      )
      expect(JSON.parse(savedEntries?.value ?? 'null')).toEqual(entries)
    }
  } finally {
    await anonymous.close()
    await apiRequest(page, '/api/option/batch', {
      method: 'PUT',
      data: { options: original },
    })
    const restored = await apiRequest<SystemOption[]>(page, '/api/option/')
    for (const option of original) {
      expect(restored.data?.find((entry) => entry.key === option.key)).toEqual(
        option
      )
    }
  }
})
