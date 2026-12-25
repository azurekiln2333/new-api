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

/** The table row that carries one instance on wide screens. */
function instanceRow(page: Page, nodeName: string) {
  return page.getByRole('row').filter({ hasText: nodeName })
}

/** Instance names in display order. The system tasks table on the same page
 * also has rows, so only rows that carry a fixture name count. */
async function rowNames(page: Page): Promise<string[]> {
  const known = instances.map((instance) => instance.node_name)
  const texts = await page.getByRole('row').allTextContents()
  return texts.flatMap((text) => known.filter((name) => text.includes(name)))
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
    .poll(() => rowNames(page))
    .toEqual(['z-master', 'worker-a', 'worker-b'])

  const masterRow = instanceRow(page, 'z-master')
  await expect(masterRow.getByText('Master', { exact: true })).toBeVisible()
  await expect(masterRow.getByText('Local', { exact: true })).toHaveCount(0)
  const localRow = instanceRow(page, 'worker-a')
  await expect(localRow.getByText('Local', { exact: true })).toBeVisible()

  // The stale instance is hidden until the toggle is pressed.
  await expect(instanceRow(page, 'worker-stale')).toHaveCount(0)
  const toggle = page.getByRole('button', { name: 'Show stale (1)' })
  await expect(toggle).toHaveAttribute('aria-pressed', 'false')
  await toggle.click()
  await expect(instanceRow(page, 'worker-stale')).toBeVisible()
  await expect(
    page.getByRole('button', { name: 'Hide stale instances' })
  ).toHaveAttribute('aria-pressed', 'true')

  // The choice survives a reload.
  await page.reload()
  await expect(instanceRow(page, 'worker-stale')).toBeVisible()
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
