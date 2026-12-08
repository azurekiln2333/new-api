import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

test('homepage keeps public navigation, real site age and console access on desktop and mobile', async ({ page }, testInfo) => {
  await page.addInitScript(() => {
    window.localStorage.setItem('i18nextLng', 'en')
    window.localStorage.setItem('newapi:theme:v1:mode', 'system')
  })
  await page.emulateMedia({ colorScheme: 'light' })
  await page.goto('/')
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Computation is the fire.')
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Intelligence, fired to celadon.')
  await expect(page.getByText('Unified API Gateway for')).toHaveCount(0)
  await expect(page.getByText('Cherry Studio')).toHaveCount(0)
  await expect(page.locator('header').getByRole('button', { name: /System updates, current version:/ })).toHaveCount(0)
  const timer = page.getByRole('timer', { name: 'Site age' })
  await expect(timer).toBeVisible()
  const initialAge = await timer.textContent()
  await expect.poll(() => timer.textContent()).not.toBe(initialAge)
  await expect(page.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/sign-in')
  await expect(page.getByRole('link', { name: 'Create account', exact: true })).toBeVisible()
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-light.png'), fullPage: true })

  await page.evaluate(() => window.scrollTo(0, 150))
  await expect(page.locator('header > div')).toHaveClass(/max-w-.*52rem/)
  await page.evaluate(() => window.scrollTo(0, 0))
  await expect(page.locator('header > div')).toHaveClass(/max-w-7xl/)

  await page.emulateMedia({ colorScheme: 'dark' })
  await expect(page.locator('html')).toHaveClass(/dark/)
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-dark.png'), fullPage: true })

  await page.setViewportSize({ width: 390, height: 844 })
  await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
  await page.screenshot({ path: testInfo.outputPath('homepage-mobile-dark.png'), fullPage: true })
  await page.emulateMedia({ colorScheme: 'light', reducedMotion: 'reduce' })
  await expect(page.locator('html')).toHaveClass(/light/)
  await expect(page.locator('.kiln-glaze')).toHaveCount(0)
  await expect(page.locator('.kiln-cursor')).toHaveCount(0)
  await page.screenshot({ path: testInfo.outputPath('homepage-mobile-light.png'), fullPage: true })
  await page.getByRole('link', { name: 'Enter console', exact: true }).click()
  await expect(page).toHaveURL(new RegExp('/sign-in(?:[/?#]|$)'))

  await loginAsRoot(page)
  await page.goto('/')
  await expect(page.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/dashboard')
  await expect(page.locator('header').getByRole('button', { name: /System updates, current version:/ })).toHaveCount(0)
  await page.getByRole('link', { name: 'Enter console', exact: true }).click()
  await expect(page).toHaveURL(/\/dashboard(?:[/?#]|$)/)
})

test('coarse touch devices retain the homepage without a custom cursor or click glow', async ({ browser, baseURL }, testInfo) => {
  const context = await browser.newContext({
    baseURL,
    viewport: { width: 390, height: 844 },
    isMobile: true,
    hasTouch: true,
  })
  const page = await context.newPage()
  try {
    await page.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
    await page.goto('/')
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await expect(page.locator('.kiln-cursor')).toHaveCount(0)
    await expect(page.locator('.kiln-click-glow')).toHaveCount(0)
    await page.screenshot({ path: testInfo.outputPath('homepage-touch.png'), fullPage: true })
  } finally {
    await context.close()
  }
})
