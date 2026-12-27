import { expect, type Page, type TestInfo } from '@playwright/test'

/** The app repeats a failed read four times, about 15 seconds, before it says so. */
export const RETRIED_LOAD = 30_000
export const PHONE = { width: 390, height: 844 }
export const DESKTOP = { width: 1440, height: 900 }

/** The page itself never scrolls sideways, whatever a list holds. */
export async function expectNoSidewaysScroll(page: Page): Promise<void> {
  await expect
    .poll(() =>
      page.evaluate(
        () => document.documentElement.scrollWidth <= window.innerWidth
      )
    )
    .toBe(true)
}

/** A screenshot of what the screen shows. Lists get a second one on phones,
 * high enough to see several rows. */
export async function capture(
  page: Page,
  testInfo: TestInfo,
  name: string,
  list = false
): Promise<void> {
  const size = page.viewportSize() ?? DESKTOP
  await expectNoSidewaysScroll(page)
  const attach = async (suffix: string) =>
    testInfo.attach(`${name}-${size.width}${suffix}`, {
      body: await page.screenshot({ animations: 'disabled' }),
      contentType: 'image/png',
    })
  await attach('')
  if (list && size.width === PHONE.width) {
    await page.setViewportSize({ width: size.width, height: 1800 })
    await attach('-tall')
    await page.setViewportSize(size)
  }
}

/** Two lines at most, so a list keeps one row height whatever it holds, and
 * the columns fit the table. */
export async function expectEvenRows(page: Page): Promise<void> {
  const table = page.getByRole('table')
  const heights = await table
    .locator('tbody tr')
    .evaluateAll((rows) =>
      rows.map((row) => Math.round(row.getBoundingClientRect().height))
    )
  expect(heights.length).toBeGreaterThan(0)
  expect(Math.max(...heights) - Math.min(...heights)).toBeLessThanOrEqual(2)
  expect(Math.max(...heights)).toBeLessThanOrEqual(64)
  const overflow = await table.evaluate((element) => {
    const frame = element.parentElement ?? element
    return frame.scrollWidth - frame.clientWidth
  })
  expect(overflow).toBeLessThanOrEqual(0)
}
