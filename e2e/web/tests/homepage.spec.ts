import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

test('configured footer sanitizes active HTML and keeps page anchors and attribution', async ({ browser, page, baseURL }) => {
  await loginAsRoot(page)
  const options = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  const original = options.data?.find((option) => option.key === 'Footer')?.value ?? ''
  const footerHtml = '<p id="security-footer-contact">Security footer contact</p><a href="https://example.test/support" target="_blank">Security footer support</a><img src="/footer-security-missing.png" onerror="document.documentElement.dataset.footerXss=\'executed\'"><script>document.documentElement.dataset.footerXss="executed"</script>'
  const visitor = await browser.newContext({ baseURL })
  try {
    await apiRequest(page, '/api/option/', { method: 'PUT', data: { key: 'Footer', value: footerHtml } })
    const publicPage = await visitor.newPage()
    await publicPage.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
    await publicPage.goto('/')
    const footer = publicPage.getByRole('contentinfo')
    await expect(footer.getByText('Security footer contact')).toBeVisible()
    await expect(footer.locator('[onerror], script')).toHaveCount(0)
    await expect(publicPage.locator('html')).not.toHaveAttribute('data-footer-xss', 'executed')
    const support = footer.getByRole('link', { name: 'Security footer support' })
    await expect(support).toHaveAttribute('target', '_blank')
    await expect(support).toHaveAttribute('rel', /noopener/)
    await expect(support).toHaveAttribute('rel', /noreferrer/)
    expect(await publicPage.evaluate(() => document.getElementById('security-footer-contact')?.textContent)).toBe('Security footer contact')
    await expect(footer.getByRole('link', { name: 'New API', exact: true })).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')
    await expect(footer.getByRole('timer', { name: 'Site age' })).toBeVisible()
  } finally {
    await visitor.close()
    await apiRequest(page, '/api/option/', { method: 'PUT', data: { key: 'Footer', value: original } })
  }
})

test('public Model Square hides private group labels and private-only models', async ({ browser, page, baseURL }) => {
  await loginAsRoot(page)
  const options = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  const saved = new Map(options.data?.map((option) => [option.key, option.value]))
  const channels: number[] = []
  const visitor = await browser.newContext({ baseURL })
  try {
    for (const [key, value] of [
      ['GroupRatio', JSON.stringify({ default: 1, 'security-private': 2 })],
      ['UserUsableGroups', JSON.stringify({ default: 'Default group' })],
      ['GroupLevels', '{}'],
    ]) {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value } })
    }
    for (const [group, models] of [
      ['default', 'security-plaza-shared'],
      ['security-private', 'security-plaza-shared,security-plaza-private-only'],
    ]) {
      const result = await apiRequest<{ ids: number[] }>(page, '/api/channel/', {
        method: 'POST',
        data: { mode: 'single', channel: { name: `Security plaza ${group}`, type: 1, key: 'security-plaza-fixture', base_url: 'http://127.0.0.1:1', group, models, status: 1 } },
      })
      const id = result.data?.ids?.[0]
      if (!id) throw new Error('Security plaza fixture was not created')
      channels.push(id)
    }
    const publicPage = await visitor.newPage()
    await publicPage.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
    const pricingResponse = publicPage.waitForResponse((response) => new URL(response.url()).pathname === '/api/pricing')
    await publicPage.goto('/pricing')
    const pricing = await (await pricingResponse).json() as { data: { model_name: string; enable_groups: string[] }[] }
    expect(pricing.data.find((model) => model.model_name === 'security-plaza-shared')?.enable_groups).toEqual(['default'])
    expect(pricing.data.some((model) => model.model_name === 'security-plaza-private-only')).toBe(false)
    await expect(publicPage.getByRole('heading', { name: 'Model Square', exact: true })).toBeVisible()
    await expect(publicPage.getByText('security-plaza-shared', { exact: true }).first()).toBeVisible()
    await expect(publicPage.getByText('security-plaza-private-only', { exact: true })).toHaveCount(0)
    await expect(publicPage.getByText('security-private', { exact: true })).toHaveCount(0)
  } finally {
    await visitor.close()
    for (const id of channels) await apiRequest(page, `/api/channel/${id}`, { method: 'DELETE' })
    for (const key of ['GroupLevels', 'UserUsableGroups', 'GroupRatio']) {
      await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value: saved.get(key) ?? '{}' } })
    }
  }
})

async function readHomepageSeam(
  page: Page,
  screenshot: Buffer,
  boundaryY: number,
  width: number
) {
  // Sample the rendered composite, not the transparent CSS backgrounds. Both
  // rows come from one frame, so WebGL animation cannot move between samples.
  return page.evaluate(
    async ({ base64, boundary, columns }) => {
      const image = new Image()
      image.src = `data:image/png;base64,${base64}`
      await image.decode()
      const canvas = document.createElement('canvas')
      canvas.width = image.naturalWidth
      canvas.height = image.naturalHeight
      const context = canvas.getContext('2d')
      if (!context) throw new Error('Canvas is unavailable for seam sampling')
      context.drawImage(image, 0, 0)
      const aboveY = Math.floor(boundary) - 2
      const belowY = Math.ceil(boundary) + 2
      if (aboveY < 0 || belowY >= canvas.height) {
        throw new Error('The screenshot does not contain both sides of the seam')
      }
      return columns.map((x) => {
        const above = Array.from(context.getImageData(x, aboveY, 1, 1).data)
        const below = Array.from(context.getImageData(x, belowY, 1, 1).data)
        const distance = Math.hypot(
          above[0] - below[0],
          above[1] - below[1],
          above[2] - below[2]
        )
        return { x, above, below, distance }
      })
    },
    {
      base64: screenshot.toString('base64'),
      boundary: boundaryY,
      columns: [8, Math.floor(width / 2), width - 9],
    }
  )
}

for (const viewport of [
  { width: 1440, height: 720 },
  { width: 768, height: 700 },
  { width: 375, height: 740 },
]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`homepage ${viewport.width}x${viewport.height} ${theme} keeps a one-screen bottom-aligned hero and continuous footer`, async ({ page }, testInfo) => {
      await page.setViewportSize(viewport)
      await page.emulateMedia({ colorScheme: theme })
      await page.addInitScript(() => {
        window.localStorage.setItem('i18nextLng', 'en')
        window.localStorage.setItem('newapi:theme:v1:mode', 'system')
      })
      await page.goto('/')
      await expect(page.locator('html')).toHaveClass(new RegExp(theme))
      const hero = page.locator('.kiln-hero')
      const footer = page.locator('.kiln-footer')
      await expect(hero.getByRole('heading', { level: 1 })).toBeVisible()
      await expect(hero.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')
      await expect(footer).toBeAttached()
      await page.evaluate(async () => {
        await document.fonts.ready
      })

      // Capture before assertions so every size/theme has an artifact even
      // when this tests-only snapshot exposes several baseline regressions.
      const screenshot = await page.screenshot({
        path: testInfo.outputPath(`homepage-${viewport.width}-${theme}.png`),
        fullPage: true,
        animations: 'disabled',
        scale: 'css',
      })
      const heroBox = await hero.boundingBox()
      const contentBox = await hero.locator('.kiln-hero-content').boundingBox()
      const copyBox = await hero.locator('.kiln-copy').boundingBox()
      const titleBox = await hero.getByRole('heading', { level: 1 }).boundingBox()
      const descriptionBox = await hero.locator('.kiln-description').boundingBox()
      const readoutBox = await hero.locator('.kiln-readout').boundingBox()
      const footerBox = await footer.boundingBox()
      expect(heroBox).not.toBeNull()
      expect(contentBox).not.toBeNull()
      expect(copyBox).not.toBeNull()
      expect(titleBox).not.toBeNull()
      expect(descriptionBox).not.toBeNull()
      expect(readoutBox).not.toBeNull()
      expect(footerBox).not.toBeNull()
      if (!heroBox || !contentBox || !copyBox || !titleBox || !descriptionBox || !readoutBox || !footerBox) {
        throw new Error('Homepage geometry is unavailable')
      }
      const heroBottom = heroBox.y + heroBox.height
      const contentBottom = contentBox.y + contentBox.height
      const copyBottom = copyBox.y + copyBox.height
      const readoutBottom = readoutBox.y + readoutBox.height
      expect.soft(heroBox.y, 'the hero starts at the top of the viewport').toBeCloseTo(0, 0)
      expect.soft(Math.abs(heroBox.height - viewport.height), 'hero height equals 100svh on short screens').toBeLessThanOrEqual(1)
      expect.soft(contentBottom, 'the content remains inside the hero').toBeLessThanOrEqual(heroBottom + 1)
      expect.soft(heroBottom - contentBottom, 'the content group sits at the hero bottom').toBeLessThanOrEqual(64)
      expect.soft(copyBox.y, 'the title block is not clipped by the hero top').toBeGreaterThanOrEqual(heroBox.y + 64)
      expect.soft(titleBox.y + titleBox.height, 'the title occupies the lower half of the hero').toBeGreaterThanOrEqual(heroBox.y + heroBox.height / 2)
      expect.soft(descriptionBox.y, 'the subtitle follows the title').toBeGreaterThanOrEqual(titleBox.y + titleBox.height - 1)
      expect.soft(descriptionBox.y + descriptionBox.height, 'the subtitle remains in the title block').toBeLessThanOrEqual(copyBottom + 1)
      expect.soft(readoutBottom, 'the readout is not clipped below the hero').toBeLessThanOrEqual(heroBottom + 1)
      expect.soft(heroBottom - readoutBottom, 'the temperature readout sits at the hero bottom').toBeLessThanOrEqual(72)
      // On phones the readout follows the copy; both belong to one bottom group.
      const copyBottomGap = viewport.width <= 640 ? readoutBox.height + 112 : 72
      expect.soft(heroBottom - copyBottom, 'the title block stays next to the bottom readout').toBeLessThanOrEqual(copyBottomGap)
      expect.soft(Math.abs(footerBox.y - heroBottom), 'the footer starts directly after the hero').toBeLessThanOrEqual(1)
      expect.soft(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth), 'the homepage has no horizontal overflow').toBe(true)
      await expect.soft(hero.getByRole('timer'), 'the hero no longer contains site age').toHaveCount(0, { timeout: 1000 })
      await expect.soft(footer.getByRole('timer', { name: 'Site age' }), 'site age lives in the footer').toHaveCount(1, { timeout: 1000 })
      const timer = page.getByRole('timer', { name: 'Site age' })
      await expect.soft(timer, 'calendar units are unpadded and only the clock uses hh:mm:ss').toHaveText(
        /^Since opening: (?:0|[1-9]\d*) Months? (?:0|[1-9]\d*) Days? · (?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d$/,
        { timeout: 1000 }
      )
      await expect.soft(timer).toHaveCSS('font-variant-numeric', /tabular-nums/)
      const ageLayout = await timer.evaluate((element) => {
        const style = getComputedStyle(element)
        const range = document.createRange()
        range.selectNodeContents(element)
        return {
          fontSize: Number.parseFloat(style.fontSize),
          lineCount: new Set(Array.from(range.getClientRects(), (rect) => Math.round(rect.top))).size,
        }
      })
      expect.soft(ageLayout.fontSize, 'footer age is quiet small text').toBeLessThanOrEqual(14)
      expect.soft(ageLayout.lineCount, 'footer age remains one line').toBe(1)
      await expect.soft(hero.locator('.kiln-hero-bottom'), 'the retired age separator is removed').toHaveCount(0, { timeout: 1000 })
      await expect.soft(hero.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/sign-in')
      await expect.soft(hero.getByRole('link', { name: 'View models', exact: true })).toHaveAttribute('href', '/pricing')
      await expect.soft(hero.getByRole('link', { name: 'Create account', exact: true })).toHaveAttribute('href', '/sign-up')
      await expect.soft(footer.getByRole('link', { name: 'New API', exact: true })).toHaveAttribute('href', 'https://github.com/QuantumNous/new-api')

      const boundaryY = await footer.evaluate((element) => element.getBoundingClientRect().top + window.scrollY)
      const samples = await readHomepageSeam(page, screenshot, boundaryY, viewport.width)
      await testInfo.attach('hero-footer-seam-samples', {
        body: JSON.stringify({ viewport, theme, threshold: 12, samples }, null, 2),
        contentType: 'application/json',
      })
      for (const sample of samples) {
        expect.soft(sample.distance, `rendered hero/footer RGB distance at x=${sample.x}`).toBeLessThan(12)
      }
    })
  }
}

test('homepage keeps public navigation, real site age and console access on desktop and mobile', async ({ page }, testInfo) => {
  await page.addInitScript(() => {
    if (!window.localStorage.getItem('i18nextLng')) {
      window.localStorage.setItem('i18nextLng', 'en')
    }
    window.localStorage.setItem('newapi:theme:v1:mode', 'system')
  })
  await page.emulateMedia({ colorScheme: 'light' })
  await page.goto('/')
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Route intelligence through the kiln.')
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Forge every request with intent.')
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
  await expect(timer).toHaveText(/Since opening: \d+ Months \d+ Days · \d{2}:\d{2}:\d{2}/)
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
  await expect(home.locator('.kiln-state')).toHaveText('Kiln transformation · FORGING')
  expect(Number(await temperature.getAttribute('aria-valuenow'))).toBeGreaterThan(1250)
  await expect.poll(async () => Number(await temperature.getAttribute('aria-valuenow'))).toBeLessThan(1250)
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-light.png'), fullPage: true })

  await page.evaluate(() => window.localStorage.setItem('i18nextLng', 'zhCN'))
  await page.reload()
  const chineseTitleLines = page.locator('.kiln-title > span')
  await expect(chineseTitleLines).toHaveText(['把路由炼成火，', '让每次请求成器。'])
  await expect(chineseTitleLines.nth(0)).toHaveCSS('display', 'block')
  await expect(chineseTitleLines.nth(1)).toHaveCSS('display', 'block')
  await expect(home.getByRole('link', { name: '查看模型', exact: true })).toHaveAttribute('href', '/pricing')
  await expect(page.getByRole('timer')).toContainText('个月')
  await expect(home.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')
  await expect(footer).toBeAttached()
  await page.screenshot({ path: testInfo.outputPath('homepage-desktop-zh.png'), fullPage: true })
  await page.evaluate(() => window.localStorage.setItem('i18nextLng', 'en'))
  await page.reload()
  await expect(page.getByRole('heading', { level: 1 })).toContainText('Route intelligence through the kiln.')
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
  await expect(home.locator('.kiln-state')).toHaveText('Kiln steady · READY')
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

for (const viewport of [
  { width: 375, height: 740 },
  { width: 390, height: 844 },
]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`touch homepage ${viewport.width}x${viewport.height} ${theme} renders the glaze without pointer effects`, async ({ browser, baseURL }, testInfo) => {
      const context = await browser.newContext({
        baseURL,
        viewport,
        isMobile: true,
        hasTouch: true,
        colorScheme: theme,
        reducedMotion: 'no-preference',
      })
      const page = await context.newPage()
      try {
        await page.addInitScript(() => {
          window.localStorage.setItem('i18nextLng', 'en')
          window.localStorage.setItem('newapi:theme:v1:mode', 'system')
        })
        await page.goto('/')
        await expect(page.locator('html')).toHaveClass(new RegExp(theme))
        const hero = page.locator('.kiln-hero')
        const footer = page.locator('.kiln-footer')
        await expect(hero.getByRole('heading', { level: 1 })).toContainText('Route intelligence through the kiln.')
        await expect(hero.getByRole('heading', { level: 1 })).toContainText('Forge every request with intent.')
        await expect(hero.locator('.kiln-glaze')).toHaveAttribute('data-ready', 'true')
        await expect(page.locator('.kiln-cursor')).toHaveCount(0)
        await expect(page.locator('.kiln-click-glow')).toHaveCount(0)
        await expect(hero.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/sign-in')
        await expect(hero.getByRole('link', { name: 'View models', exact: true })).toHaveAttribute('href', '/pricing')
        await expect(hero.getByRole('link', { name: 'Create account', exact: true })).toHaveAttribute('href', '/sign-up')
        await expect(footer.getByRole('timer', { name: 'Site age' })).toBeAttached()
        await expect(footer.getByRole('link', { name: 'New API', exact: true })).toBeAttached()
        await page.evaluate(async () => {
          await document.fonts.ready
        })
        const title = hero.getByRole('heading', { level: 1 })
        await expect(title).toHaveCSS('font-family', /DM Serif Display/)
        await hero.tap({ position: { x: 200, y: 100 } })
        await expect(hero.locator('.kiln-state')).not.toHaveText('Kiln transformation · FORGING')
        expect(Number(await hero.getByRole('meter', { name: 'Kiln temperature' }).getAttribute('aria-valuenow'))).toBeLessThan(1250)
        expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)

        const screenshot = await page.screenshot({
          path: testInfo.outputPath(`homepage-touch-${viewport.width}-${theme}.png`),
          fullPage: true,
          animations: 'disabled',
          scale: 'css',
        })
        const heroBox = await hero.boundingBox()
        const titleBox = await title.boundingBox()
        const actionsBox = await hero.locator('.kiln-actions').boundingBox()
        const readoutBox = await hero.locator('.kiln-readout').boundingBox()
        const footerBox = await footer.boundingBox()
        if (!heroBox || !titleBox || !actionsBox || !readoutBox || !footerBox) {
          throw new Error('Touch homepage geometry is unavailable')
        }
        expect(Math.abs(heroBox.height - viewport.height)).toBeLessThanOrEqual(1)
        expect(titleBox.y).toBeGreaterThanOrEqual(64)
        expect(titleBox.y + titleBox.height).toBeLessThanOrEqual(heroBox.height)
        expect(actionsBox.y + actionsBox.height).toBeLessThanOrEqual(heroBox.height)
        expect(readoutBox.y + readoutBox.height).toBeLessThanOrEqual(heroBox.height)
        expect(Math.abs(footerBox.y - heroBox.height)).toBeLessThanOrEqual(1)
        const samples = await readHomepageSeam(page, screenshot, footerBox.y, viewport.width)
        await testInfo.attach('touch-hero-footer-seam-samples', {
          body: JSON.stringify({ viewport, theme, samples }, null, 2),
          contentType: 'application/json',
        })
        for (const sample of samples) {
          expect(sample.distance, `touch hero/footer RGB distance at x=${sample.x}`).toBeLessThan(12)
        }
      } finally {
        await context.close()
      }
    })
  }
}

test('touch homepage with reduced motion retains the static fallback and navigation', async ({ browser, baseURL }, testInfo) => {
  const context = await browser.newContext({
    baseURL,
    viewport: { width: 390, height: 844 },
    isMobile: true,
    hasTouch: true,
    reducedMotion: 'reduce',
  })
  const page = await context.newPage()
  try {
    await page.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
    await page.goto('/')
    await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
    await expect(page.locator('.kiln-cursor')).toHaveCount(0)
    await expect(page.locator('.kiln-click-glow')).toHaveCount(0)
    await expect(page.locator('.kiln-glaze')).toHaveCount(0)
    await expect(page.getByRole('meter', { name: 'Kiln temperature' })).toHaveAttribute('aria-valuenow', '1180')
    await expect(page.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/sign-in')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath('homepage-touch-reduced-motion.png'), fullPage: true })
  } finally {
    await context.close()
  }
})
