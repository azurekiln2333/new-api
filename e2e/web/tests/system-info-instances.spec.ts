import { expect, test, type Page } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

const INSTANCES_PATH = '/api/system-info/instances'
const TARGETS_PATH = '/api/system-info/update/targets'
const SYNC_PATH = '/api/system-info/sync'

type InstanceFixture = {
  node_name: string
  status: 'online' | 'stale'
  stale_after_seconds: number
  started_at: number
  last_seen_at: number
  info: {
    node?: { name: string }
    role?: { is_master: boolean }
    host?: { hostname?: string }
  }
}

function fixture(
  nodeName: string,
  status: InstanceFixture['status'],
  extra: InstanceFixture['info'] = {}
): InstanceFixture {
  return {
    node_name: nodeName,
    status,
    stale_after_seconds: 90,
    started_at: 1_700_000_000,
    last_seen_at: 1_700_009_000,
    info: { node: { name: nodeName }, ...extra },
  }
}

async function routeInstances(
  page: Page,
  instances: InstanceFixture[],
  self: string
): Promise<void> {
  await page.route(`**${INSTANCES_PATH}`, (route) =>
    route.fulfill({ json: { success: true, message: '', data: instances } })
  )
  await page.route(`**${TARGETS_PATH}`, (route) =>
    route.fulfill({
      json: { success: true, message: '', data: { nodes: [], self } },
    })
  )
  await page.route(`**${SYNC_PATH}`, (route) =>
    route.fulfill({
      json: { success: true, message: '', data: { topics: [], nodes: [] } },
    })
  )
  await page.route('**/api/system-info/secret-box/status', (route) =>
    route.fulfill({
      json: {
        success: true,
        message: '',
        data: { configured: true, mismatched_nodes: [], unreported_nodes: [] },
      },
    })
  )
}

const instances = [
  fixture('worker-b', 'online'),
  fixture('worker-a', 'online'),
  fixture('z-master', 'online', { role: { is_master: true } }),
  fixture('worker-stale', 'stale'),
]

/** Instance names in display order. The instance list renders cards, and the
 * system tasks table below it also has `tbody tr` rows, so the cards are the
 * only reliable carrier of the instance content. */
async function cardTexts(page: Page): Promise<string[]> {
  return page
    .locator('article')
    .evaluateAll((cards) => cards.map((card) => card.textContent ?? ''))
}

async function cardNames(page: Page): Promise<string[]> {
  return (await cardTexts(page)).map((text) => {
    const match = text.replaceAll('\u00a0', ' ').match(/[a-z0-9-]+/)
    return match?.[0] ?? ''
  })
}

test('system info instances list: master first, local tag, stale hidden with remembered toggle (1440)', async ({
  page,
}) => {
  await page.setViewportSize({ width: 1440, height: 900 })
  await loginAsRoot(page)
  await routeInstances(page, instances, 'worker-a')
  await page.goto('/system-info')

  await expect(
    page.getByRole('heading', { name: 'Instances', exact: true })
  ).toBeVisible()

  // Master instance stays first even though its name sorts last; stale hidden by default.
  await expect
    .poll(() => cardNames(page))
    .toEqual(['z-master', 'worker-a', 'worker-b'])

  const masterCard = page.locator('article').filter({ hasText: 'z-master' })
  await expect(masterCard.getByText('Master', { exact: true })).toBeVisible()
  await expect(masterCard.getByText('Local', { exact: true })).toHaveCount(0)
  const localCard = page.locator('article').filter({ hasText: 'worker-a' })
  await expect(localCard.getByText('Local', { exact: true })).toBeVisible()

  // The stale instance is hidden until the toggle is pressed.
  await expect(
    page.locator('article').filter({ hasText: 'worker-stale' })
  ).toHaveCount(0)
  const toggle = page.getByRole('button', { name: 'Show stale (1)' })
  await expect(toggle).toHaveAttribute('aria-pressed', 'false')
  await toggle.click()
  await expect(
    page.locator('article').filter({ hasText: 'worker-stale' })
  ).toBeVisible()
  await expect(
    page.getByRole('button', { name: 'Hide stale instances' })
  ).toHaveAttribute('aria-pressed', 'true')

  // The choice survives a reload.
  await page.reload()
  await expect(
    page.locator('article').filter({ hasText: 'worker-stale' })
  ).toBeVisible()
})

test('system info instances list: icons only row actions and single-column cards at 390', async ({
  page,
}) => {
  await page.setViewportSize({ width: 390, height: 844 })
  await page.addInitScript(() => {
    window.localStorage.setItem('system-info.instances.show-stale', 'all')
  })
  await loginAsRoot(page)
  await routeInstances(page, instances, 'worker-a')
  await page.goto('/system-info')

  const staleCard = page.locator('article').filter({ hasText: 'worker-stale' })
  await expect(staleCard).toBeVisible()
  // Icon-only button: aria-label provides the name and the label text is not shown.
  const deleteButton = staleCard.getByRole('button', {
    name: 'Delete stale instance',
  })
  await expect(deleteButton).toBeVisible()
  await expect(deleteButton).toHaveText('')
  // Master card sits first and carries the tag.
  const cards = page.locator('article')
  await expect(cards.first()).toContainText('z-master')
  await expect(cards.first().getByText('Master', { exact: true })).toBeVisible()
  // No horizontal page scrolling at 390px.
  const overflow = await page.evaluate(() => ({
    doc: document.documentElement.scrollWidth,
    view: document.documentElement.clientWidth,
  }))
  expect(overflow.doc).toBeLessThanOrEqual(overflow.view)
})
