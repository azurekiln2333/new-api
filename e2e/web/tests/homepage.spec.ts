import { expect, test } from '@playwright/test'

import { loginAsRoot } from './helpers/auth'

test('homepage keeps public navigation, real site age and console access on desktop and mobile', async ({ page }, testInfo) => {
  await page.addInitScript(() => {
    if (!window.localStorage.getItem('i18nextLng')) {
      window.localStorage.setItem('i18nextLng', 'en')
    }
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
  const home = page.locator('.kiln-home')
  const headerLink = page.locator('header nav a').first()
  await expect(headerLink).toHaveCSS('color', 'rgb(238, 240, 234)')
  await expect(page.locator('.kiln-public-home')).toHaveCount(1)
  await expect(home.getByRole('link', { name: 'View models', exact: true })).toHaveAttribute('href', '/pricing')
  await expect(home.getByRole('link', { name: 'Docs', exact: true })).toHaveCount(0)
  await expect(home.getByText('Explore the possibilities')).toHaveCount(0)
  await expect(home.getByText('From a spark to your next creation.')).toHaveCount(0)
  await expect(home.getByText('AzureKilnAPI', { exact: true })).toHaveCount(0)
  await expect(timer).toContainText('Months')
  const footer = page.locator('.kiln-footer')
  await expect(footer.getByRole('link', { name: 'New API', exact: true })).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')
  expect(await footer.evaluate((element) => getComputedStyle(element).backgroundColor)).toBe('rgba(0, 0, 0, 0)')
  const temperature = home.getByRole('meter', { name: 'Kiln temperature' })
  await expect(temperature).toBeVisible()
  await expect(home.locator('.kiln-glaze')).toHaveCount(1)
  await expect(home.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')
  const hero = home.locator('.kiln-hero')
  const heroBounds = await hero.boundingBox()
  expect(heroBounds).not.toBeNull()
  if (!heroBounds) throw new Error('The kiln hero is not visible')
  await page.mouse.move(heroBounds.x + heroBounds.width * 0.65, heroBounds.y + heroBounds.height * 0.28)
  await page.mouse.click(heroBounds.x + heroBounds.width * 0.65, heroBounds.y + heroBounds.height * 0.28)
  await expect(home.locator('.kiln-state')).toHaveText('Kiln transformation · TRANSMUTING')
  expect(Number(await temperature.getAttribute('aria-valuenow'))).toBeGreaterThan(1250)
  await expect.poll(async () => Number(await temperature.getAttribute('aria-valuenow'))).toBeLessThan(1250)
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-light.png'), fullPage: true })

  await page.evaluate(() => window.localStorage.setItem('i18nextLng', 'zhCN'))
  await page.reload()
  const chineseTitleLines = page.locator('.kiln-title > span')
  await expect(chineseTitleLines).toHaveText(['以算为火，', '烧一窑天青。'])
  await expect(chineseTitleLines.nth(0)).toHaveCSS('display', 'block')
  await expect(chineseTitleLines.nth(1)).toHaveCSS('display', 'block')
  await expect(home.getByRole('link', { name: '查看模型', exact: true })).toHaveAttribute('href', '/pricing')
  await expect(page.getByRole('timer')).toContainText('个月')
  await expect(home.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')
  await expect(footer).toBeAttached()
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-zh.png'), fullPage: true })
  await page.evaluate(() => window.localStorage.setItem('i18nextLng', 'en'))
  await page.reload()
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Computation is the fire.')
  await expect(timer).toContainText('Months')
  await expect(home.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')

  await page.evaluate(() => window.scrollTo(0, 150))
  await expect(page.locator('header > div')).toHaveClass(/max-w-.*52rem/)
  await expect(page.locator('header nav')).toHaveCSS(
    'background-color',
    'rgba(6, 12, 21, 0.88)'
  )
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
  await expect(temperature).toHaveAttribute('aria-valuenow', '1180')
  await expect(home.locator('.kiln-state')).toHaveText('Glaze stable · STABLE')
  await page.screenshot({ path: testInfo.outputPath('homepage-mobile-light.png'), fullPage: true })
  await page.getByRole('button', { name: 'Toggle navigation menu' }).click()
  const mobileMenu = page.locator('header').locator('xpath=following-sibling::div[1]')
  expect(
    await page.locator('.kiln-public-home').evaluate((element) =>
      getComputedStyle(element).getPropertyValue('--background').trim()
    )
  ).toBe('#09121d')
  expect(await mobileMenu.evaluate((element) => getComputedStyle(element).backgroundColor)).not.toBe(
    'rgba(255, 255, 255, 0.98)'
  )
  await expect(mobileMenu).toHaveCSS('opacity', '1')
  await expect
    .poll(() =>
      mobileMenu.locator('nav a').evaluateAll((links) =>
        links.every((link) => getComputedStyle(link).opacity === '1')
      )
    )
    .toBe(true)
  await expect(mobileMenu.getByRole('link', { name: 'Rankings' })).toHaveCSS(
    'color',
    'rgb(188, 203, 203)'
  )
  await page.screenshot({
    path: testInfo.outputPath('homepage-mobile-menu-light.png'),
    fullPage: true,
  })
  await page.getByRole('button', { name: 'Toggle navigation menu' }).click()

  const themeToggle = page.getByRole('button', { name: 'Toggle theme' }).last()
  await themeToggle.hover()
  await expect(themeToggle).toHaveCSS('color', 'rgb(238, 240, 234)')
  await expect(themeToggle).toHaveCSS('background-color', 'rgb(32, 51, 71)')
  await page.mouse.move(0, 0)

  await page.getByRole('link', { name: 'Enter console', exact: true }).click()
  await expect(page).toHaveURL(new RegExp('/sign-in(?:[/?#]|$)'))

  await loginAsRoot(page)
  await page.goto('/')
  await expect(page.locator('header nav button').first()).toHaveCSS(
    'color',
    'rgb(238, 240, 234)'
  )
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
    await expect(page.locator('.kiln-glaze')).toHaveCount(0)
    await expect(page.getByRole('meter', { name: 'Kiln temperature' })).toBeVisible()
    await page.locator('.kiln-hero').tap({ position: { x: 200, y: 170 } })
    await expect(page.locator('.kiln-state')).not.toHaveText('Kiln transformation · TRANSMUTING')
    await expect(page.getByRole('meter', { name: 'Kiln temperature' })).toHaveAttribute('aria-valuenow', '1180')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await expect(page.locator('.kiln-footer')).toBeAttached()

    await page.screenshot({ path: testInfo.outputPath('homepage-touch.png'), fullPage: true })
  } finally {
    await context.close()
  }
})
