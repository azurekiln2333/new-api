import { expect, type Locator, type Page } from '@playwright/test'

/** A tab of the proxy page. Its name ends with how many items it holds. */
export function proxyTab(
  page: Page,
  name: 'Proxies' | 'Subscription nodes' | 'IP / Egress'
): Locator {
  return page.getByRole('tab', { name: new RegExp(`^${name}( [\\d,]+)?$`) })
}

export async function openEngineSettings(page: Page): Promise<Locator> {
  await page.getByRole('button', { name: 'More', exact: true }).click()
  await page
    .getByRole('menuitem', { name: 'Proxy engine settings', exact: true })
    .click()
  const dialog = page.getByRole('dialog', {
    name: 'Proxy engine settings',
    exact: true,
  })
  await expect(dialog).toBeVisible()
  return dialog
}

/** First step of an import. The header has its button; without any
 * subscription the empty list repeats it. */
export async function openSubscriptionImport(page: Page): Promise<Locator> {
  await page
    .getByRole('button', { name: 'Import node subscription', exact: true })
    .first()
    .click()
  const dialog = page.getByRole('dialog', {
    name: 'Import node subscription',
    exact: true,
  })
  await expect(dialog).toBeVisible()
  return dialog
}

/** Limits the nodes and groups to one subscription. With a single one there is
 * nothing to choose and only its name is shown. */
export async function chooseSubscription(
  page: Page,
  name: string
): Promise<void> {
  const filters = page.getByRole('region', {
    name: 'Subscription node filters',
    exact: true,
  })
  const picker = filters.getByRole('combobox', {
    name: 'Subscription',
    exact: true,
  })
  await expect(
    picker.or(filters.getByText(name, { exact: true })).first()
  ).toBeVisible()
  if (await picker.isVisible()) {
    await picker.click()
    await page.getByRole('option', { name, exact: true }).click()
    await expect(picker).toContainText(name)
  }
}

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
