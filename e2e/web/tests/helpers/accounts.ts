import { type Locator, type Page } from '@playwright/test'

/** The filters of the credential list. Selected rows put their actions in the
 * same place. */
export function accountFilters(page: Page): Locator {
  return page.getByRole('region', { name: 'Account filters', exact: true })
}

/** Opens one entry of the header's Add credential menu. A list without any
 * credential repeats the button below the header. */
export async function addCredential(
  page: Page,
  entry: 'Local account' | 'Import accounts' | 'CPA source'
): Promise<void> {
  await page
    .getByRole('button', { name: 'Add credential', exact: true })
    .first()
    .click()
  await page.getByRole('menuitem', { name: entry, exact: true }).click()
}

/** The export is in the header's More menu. Selected rows add a More of their
 * own, after the header. */
export async function openAccountExport(page: Page): Promise<void> {
  await page.getByRole('button', { name: 'More', exact: true }).first().click()
  await page
    .getByRole('menuitem', { name: 'Export accounts', exact: true })
    .click()
}

/** Type, status, pinned and visibility open with the expand button. */
export async function showMoreFilters(page: Page): Promise<void> {
  await accountFilters(page)
    .getByRole('button', { name: 'Expand', exact: true })
    .click()
}

/** Why something is wrong, cut to one line; it opens to the whole text. */
export function reasonLines(row: Locator): Locator {
  return row.getByTitle('Click to view full details', { exact: true })
}
