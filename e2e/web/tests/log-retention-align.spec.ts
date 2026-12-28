import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

const retentionLabels = [
  'Usage log retention (days)',
  'Usage event detail retention (days)',
  'Usage event cleanup batch',
  'Request content retention (days)',
  'Request content limit (bytes)',
]

test('storage retention pairs stay top-aligned on the two-column layout at 1440px', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAsRoot(page)
  await page.goto('/system-settings/operations/logs')
  const retention = page.getByRole('group', { name: 'Storage retention', exact: true })
  await expect(retention).toBeVisible()
  const boxes: { top: number }[] = []
  for (const label of retentionLabels) {
    const input = retention.getByRole('spinbutton', { name: label, exact: true })
    await expect(input).toBeVisible()
    boxes.push({ top: (await input.boundingBox())!.y })
  }
  // On the lg two-column grid a long description on one field must not push
  // its row partner out of alignment.
  for (let index = 1; index < boxes.length; index += 2) {
    expect(Math.abs(boxes[index].top - boxes[index - 1].top)).toBeLessThanOrEqual(1)
  }
  await test.info().attach('log-retention-1440', {
    body: await page.screenshot({ fullPage: true }),
    contentType: 'image/png',
  })
})

test('storage retention falls back to a single column without horizontal scroll at 390px', async ({ page }) => {
  await page.setViewportSize({ width: 390, height: 900 })
  await loginAsRoot(page)
  await page.goto('/system-settings/operations/logs')
  const retention = page.getByRole('group', { name: 'Storage retention', exact: true })
  await expect(retention).toBeVisible()
  const first = retention.getByRole('spinbutton', { name: retentionLabels[0], exact: true })
  const second = retention.getByRole('spinbutton', { name: retentionLabels[1], exact: true })
  await expect(first).toBeVisible()
  await expect(second).toBeVisible()
  const firstBox = (await first.boundingBox())!
  const secondBox = (await second.boundingBox())!
  // Single column: every field stacks below the previous one at the same left edge.
  expect(Math.abs(firstBox.x - secondBox.x)).toBeLessThanOrEqual(1)
  expect(secondBox.y).toBeGreaterThan(firstBox.y)
  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  )
  expect(overflow).toBeLessThanOrEqual(1)
  await test.info().attach('log-retention-390', {
    body: await page.screenshot({ fullPage: true }),
    contentType: 'image/png',
  })
})
