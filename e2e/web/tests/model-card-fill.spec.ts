import { expect, test } from '@playwright/test'
import type { Locator } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

// Synthetic success-rate summary fixture for the model-card status strip.
// Only the perf summary is mocked; the catalog and channel fixtures are real.
function perfSummaryFixture(names: string[]) {
  return {
    success: true,
    data: {
      window_start: 1760000000,
      window_end: 1760086400,
      models: names.map((name, index) => ({
        model_name: name,
        avg_latency_ms: 1200,
        avg_tps: 42,
        success_rate: index === names.length - 1 ? 50 : 99.5,
        success_rate_windows: {
          '24h': index === names.length - 1 ? 50 : 99.5,
          '12h': index === names.length - 1 ? 95 : 100,
          '6h': index === names.length - 1 ? 80 : 100,
          '1h': index === names.length - 1 ? 0 : 100,
        },
        request_count: 10,
      })),
      recent_success_series: {},
    },
  }
}

for (const width of [1440, 375]) {
  test(`model cards fill rows without placeholders and expose five status windows at ${width}px`, async ({ browser, baseURL, page }) => {
    test.setTimeout(120_000)
    await loginAsRoot(page)
    const prefix = `e2e-card-fill-${width}-`
    // 23 fixtures exceed one 20-card page, so pagination and the pre-pagination
    // success-rate sort are both exercised on real catalog data.
    const names = Array.from({ length: 23 }, (_, index) => `${prefix}${String(index + 1).padStart(2, '0')}`)
    const channels: number[] = []
    const visitor = await browser.newContext({ baseURL, viewport: { width, height: 1000 }, locale: 'en-US' })
    try {
      const created = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: {
          mode: 'single',
          channel: {
            name: `e2e-card-fill ${width}`,
            type: 1,
            key: 'e2e-card-fill-fixture',
            base_url: 'http://127.0.0.1:1',
            group: 'default',
            models: names.join(','),
            status: 1,
          },
        },
      })
      channels.push(...(created.data?.ids ?? []))
      expect(channels).toHaveLength(1)

      const viewer = await visitor.newPage()
      await viewer.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
      await viewer.route(/\/api\/perf-metrics\/summary(?:\?.*)?$/, (route) =>
        route.fulfill({ json: perfSummaryFixture(names) })
      )

      await viewer.goto('/pricing')
      await expect(viewer.getByRole('heading', { name: 'Model Square', exact: true })).toBeVisible()
      const search = viewer.getByRole('textbox', { name: 'Search models', exact: true })
      await search.fill(prefix)
      await search.press('Enter')

      const cards = names.map((name) => viewer.getByRole('button', { name: `Model details: ${name}`, exact: true }))
      await expect(cards[0]).toBeVisible()
      // Second page holds the incomplete last row (23 = 20 + 3).
      await viewer.getByRole('button', { name: 'Next page', exact: true }).click()
      await expect(cards[20]).toBeVisible()
      await expect(cards[0]).toHaveCount(0)

      // Every card shares one flex row container; the incomplete last row has
      // no placeholder cards, so the rendered children equal the page size.
      const grid = cards[20].locator('..')
      await expect(grid).toHaveClass(/(^|\s)flex(\s|$)/)
      await expect(grid).toHaveClass(/(^|\s)flex-wrap(\s|$)/)
      await expect(grid.locator(':scope > *')).toHaveCount(3)
      const sourceOrder = await grid.locator(':scope > *').evaluateAll((children) =>
        children.map((child) => child.getAttribute('aria-label')?.replace('Model details: ', ''))
      )
      expect(sourceOrder).toEqual([names[20], names[21], names[22]])

      // Rows are measured individually; the 23-fixture page 2 holds complete
      // rows and an incomplete last row (23 = 20 + 3: desktop page 2 = 3 fills
      // one complete row, so also exercise page 1's 20 cards: 6 rows of 3 plus
      // 2? no — 20 = 6 full rows of 3 + incomplete row of 2 on desktop).
      const perRow = width >= 1280 ? 3 : width >= 768 ? 2 : 1
      const measureRows = async (container: Locator) =>
        container.locator(':scope > *').evaluateAll((children) =>
          children.map((child) => {
            const rect = child.getBoundingClientRect()
            return { x: Math.round(rect.x), y: Math.round(rect.y), width: Math.round(rect.width), height: Math.round(rect.height) }
          })
        )
      const assertRowsFill = (
        boxes: { x: number; y: number; width: number; height: number }[],
        containerRight: number,
        containerLeft: number
      ) => {
        const rowTops = [...new Set(boxes.map((box) => box.y))]
        expect(rowTops.length).toBe(Math.ceil(boxes.length / perRow))
        const rows = rowTops.map((top) => boxes.filter((box) => box.y === top))
        // Every complete row occupies the full perRow slots with equal widths.
        for (const row of rows.slice(0, -1)) {
          expect(row).toHaveLength(perRow)
          expect(new Set(row.map((box) => box.width)).size).toBe(1)
        }
        // The last row has an incomplete count on at least one page, is
        // stretched so its right edge meets the container's right edge, and
        // each of its cards is wider than a complete-row card (fills the gap).
        const last = rows[rows.length - 1]
        const firstRow = rows[0]
        expect(last).toHaveLength(boxes.length - perRow * (rows.length - 1))
        expect(last.length).toBeLessThanOrEqual(perRow)
        const lastRight = Math.max(...last.map((box) => box.x + box.width))
        expect(Math.abs(lastRight - containerRight)).toBeLessThanOrEqual(2)
        expect(Math.min(...last.map((box) => box.x))).toBeGreaterThanOrEqual(containerLeft - 2)
        if (last.length < perRow) {
          expect(last.length).toBeLessThan(perRow)
          expect(Math.min(...last.map((box) => box.width))).toBeGreaterThan(firstRow[0].width)
          expect(new Set(last.map((box) => box.width)).size).toBe(1)
        }
        expect(new Set(boxes.map((box) => box.height)).size).toBe(1)
      }
      const gridRect = await grid.evaluate((el) => {
        const rect = el.getBoundingClientRect()
        return { left: Math.round(rect.left), right: Math.round(rect.right) }
      })
      const page2Boxes = await measureRows(grid)
      expect(page2Boxes).toHaveLength(3)
      assertRowsFill(page2Boxes, gridRect.right, gridRect.left)

      // Back to page 1: 20 cards give an incomplete last row on desktop
      // (6×3 + 2), which must stretch to the container's right edge.
      await viewer.getByRole('button', { name: 'Previous page', exact: true }).click()
      await expect(cards[0]).toBeVisible()
      const page1Grid = cards[0].locator('..')
      const page1Boxes = await measureRows(page1Grid)
      expect(page1Boxes).toHaveLength(20)
      assertRowsFill(page1Boxes, gridRect.right, gridRect.left)
      const page1Last = page1Boxes.filter((box) => box.y === Math.max(...page1Boxes.map((b) => b.y)))
      if (width >= 1280) expect(page1Last).toHaveLength(2)
      if (width === 375) expect(page1Last).toHaveLength(1)
      await viewer.getByRole('button', { name: 'Next page', exact: true }).click()
      await expect(cards[20]).toBeVisible()

      // Five non-shrinking status segments with known data on the worst-rate
      // card and the explicit zero preserved (critical red segment, not muted).
      const statusButton = cards[22].getByRole('button', { name: /^Success rate:/ })
      await expect(statusButton).toBeVisible()
      const segments = statusButton.locator('[role="img"] > span')
      await expect(segments).toHaveCount(5)
      const widths = await segments.evaluateAll((spans) => spans.map((span) => Math.round(span.getBoundingClientRect().width)))
      expect(new Set(widths).size).toBe(1)
      expect(widths[0]).toBeGreaterThan(0)
      const colors = await segments.evaluateAll((spans) => spans.map((span) => getComputedStyle(span).backgroundColor))
      expect(colors[0]).not.toBe(colors[1])
      expect(colors[0]).not.toBe(colors[4])
      expect(colors[3]).not.toBe(colors[4])
      expect(colors[3]).not.toBe(colors[1])
      // The status trigger opens its tooltip on hover; the shared tooltip
      // content is identified by its data-slot, not an ARIA role.
      await statusButton.hover()
      const tooltip = viewer
        .locator('[data-slot="tooltip-content"]')
        .filter({ hasText: '24h' })
      await expect(tooltip).toBeVisible()
      await expect(tooltip).toContainText('50.00%')
      await expect(tooltip).toContainText('12h')
      await expect(tooltip).toContainText('95.00%')
      await expect(tooltip).toContainText('6h')
      await expect(tooltip).toContainText('80.00%')
      await expect(tooltip).toContainText('1h')
      await expect(tooltip).toContainText('0.00%')
      await expect(tooltip).toContainText('10min')
      await expect(tooltip).toContainText('No data')
      expect(await viewer.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

      // Success-rate sort runs across the whole filtered set before pagination:
      // return to page 1 so the worst model (names[22]) is verified off page 1
      // and last on page 2 in the 23-model sorted list.
      await viewer.getByRole('button', { name: 'Previous page', exact: true }).click()
      await expect(cards[0]).toBeVisible()
      await viewer.getByRole('button', { name: 'Name', exact: true }).click()
      await viewer.getByRole('menuitem', { name: 'Success rate: High to Low', exact: true }).click()
      await expect(cards[22]).not.toBeVisible()
      await expect(cards[0]).toBeVisible()
      await viewer.getByRole('button', { name: 'Next page', exact: true }).click()
      await expect(cards[22]).toBeVisible()
      await expect(cards[22]).toBeInViewport()
      await expect(cards[22].locator('..').locator(':scope > *')).toHaveCount(3)
      await expect(cards[22].locator('..').locator(':scope > *').last()).toHaveAttribute('aria-label', `Model details: ${names[22]}`)
    } finally {
      for (const id of channels) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
      await visitor.close()
    }
  })
}
