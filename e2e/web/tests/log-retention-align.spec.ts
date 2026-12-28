import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

for (const width of [1440, 390]) {
  test(`storage retention rows keep their inputs aligned at ${width}px`, async ({ page }) => {
    await page.setViewportSize({ width, height: 900 })
    await loginAsRoot(page)
    await page.goto('/system-settings/operations/logs')
    const retention = page.getByRole('group', { name: 'Storage retention', exact: true })
    await expect(retention).toBeVisible()
    const labels = [
      'Usage log retention (days)',
      'Usage event detail retention (days)',
      'Usage event cleanup batch',
      'Request content retention (days)',
      'Request content limit (bytes)',
    ]
    const boxes: { label: string; top: number }[] = []
    for (const label of labels) {
      const input = retention.getByRole('spinbutton', { name: label, exact: true })
      await expect(input).toBeVisible()
      boxes.push({ label, top: (await input.boundingBox())!.y })
    }
    // Grid rows pair fields side by side on wide viewports; a long description
    // on one field must not push the next row's inputs out of alignment.
    for (let index = 1; index < boxes.length; index += 2) {
      expect(Math.abs(boxes[index].top - boxes[index - 1].top)).toBeLessThanOrEqual(1)
    }
    await test.info().attach(`log-retention-${width}`, {
      body: await page.screenshot({ fullPage: true }),
      contentType: 'image/png',
    })
  })
}
