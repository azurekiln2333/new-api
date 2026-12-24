import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAs, loginAsRoot } from './helpers/auth'

const MEMBER_PASSWORD = 'E2e-Own-Keys-Passw0rd!'

test.describe('API key owner scope', () => {
  test.setTimeout(180_000)

  for (const width of [1440, 390]) {
    test(`shows own keys by default and all users after switching at ${width}px`, async ({
      browser,
      page,
    }, testInfo) => {
      await page.setViewportSize({ width, height: 1000 })
      await loginAsRoot(page)
      const suffix = randomUUID().slice(0, 8)
      const rootKey = `root-own-${suffix}`
      const memberKey = `member-own-${suffix}`
      const memberName = `member-${suffix}`
      await apiRequest(page, '/api/token/', {
        method: 'POST',
        data: {
          name: rootKey,
          expired_time: -1,
          unlimited_quota: true,
          model_limits_enabled: false,
          group: 'default',
        },
      })
      await apiRequest(page, '/api/user/', {
        method: 'POST',
        data: { username: memberName, password: MEMBER_PASSWORD },
      })
      const memberContext = await browser.newContext({
        baseURL: new URL(page.url()).origin,
        viewport: { width, height: 1000 },
      })
      const memberPage = await memberContext.newPage()
      try {
        await loginAs(memberPage, memberName, MEMBER_PASSWORD)
        await apiRequest(memberPage, '/api/token/', {
          method: 'POST',
          data: {
            name: memberKey,
            expired_time: -1,
            unlimited_quota: true,
            model_limits_enabled: false,
            group: 'default',
          },
        })

        await page.goto('/keys')
        const ownerScope = page.getByRole('combobox', {
          name: 'Owner',
          exact: true,
        })
        await expect(ownerScope).toContainText('My keys')
        await expect(page.getByText(rootKey, { exact: true })).toBeVisible()
        await expect(page.getByText(memberKey, { exact: true })).toHaveCount(0)
        await expect(
          page.getByRole('columnheader', { name: 'User', exact: true })
        ).toHaveCount(0)

        await ownerScope.click()
        await page.getByRole('option', { name: 'All users', exact: true }).click()
        await expect(ownerScope).toContainText('All users')
        await expect(page.getByText(memberKey, { exact: true })).toBeVisible()
        await expect(page.getByText(rootKey, { exact: true })).toBeVisible()
        await expect(page).toHaveURL(/owner=all/)
        if (width > 640) {
          await expect(
            page.getByRole('columnheader', { name: 'User', exact: true })
          ).toBeVisible()
          const memberRow = page
            .getByRole('row')
            .filter({ hasText: memberKey })
          await expect(
            memberRow.getByText(memberName, { exact: true })
          ).toBeVisible()
        }
        await page.screenshot({
          path: testInfo.outputPath(`own-keys-all-${width}.png`),
          fullPage: true,
        })

        await page.reload()
        await expect(ownerScope).toContainText('All users')
        await expect(page.getByText(memberKey, { exact: true })).toBeVisible()
        await expect(page.getByText(rootKey, { exact: true })).toBeVisible()
        await expect(page).toHaveURL(/owner=all/)

        await page.getByRole('button', { name: 'Reset', exact: true }).click()
        await expect(ownerScope).toContainText('My keys')
        await expect(page).not.toHaveURL(/owner=all/)
        await expect(page.getByText(memberKey, { exact: true })).toHaveCount(0)
        await expect(page.getByText(rootKey, { exact: true })).toBeVisible()

        await memberPage.goto('/keys')
        await expect(
          memberPage.getByText(memberKey, { exact: true })
        ).toBeVisible()
        await expect(memberPage.getByText(rootKey, { exact: true })).toHaveCount(
          0
        )
        await expect(
          memberPage.getByRole('combobox', { name: 'Owner', exact: true })
        ).toHaveCount(0)
      } finally {
        await memberContext.close()
      }
    })
  }
})
