import { expect, test } from '@playwright/test'
import type { Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

for (const viewport of [
  { width: 1440, height: 900 },
  { width: 375, height: 740 },
]) {
  test(`homepage stays painted while startup requests are slow at ${viewport.width}px`, async ({ browser, baseURL }, testInfo) => {
    const context = await browser.newContext({
      baseURL,
      viewport,
      isMobile: viewport.width < 600,
      hasTouch: viewport.width < 600,
      recordVideo: {
        dir: testInfo.outputPath('homepage-loading-frames'),
        size: viewport,
      },
    })
    const page = await context.newPage()
    await page.addInitScript(() => {
      const frames: Array<{ at: number; loader: boolean; heading: boolean }> = []
      const sample = () => {
        const heading = document.querySelector('h1')
        const frame = {
          at: performance.now(),
          loader: Array.from(document.querySelectorAll('#boot, [data-home-pending]'))
            .some((element) => element.getBoundingClientRect().height > 0),
          heading: Boolean(heading && heading.getBoundingClientRect().height > 0),
        }
        if (frame.loader || frames.length > 0) frames.push(frame)
        if (!frame.heading) requestAnimationFrame(sample)
      }
      Object.defineProperty(window, '__homepageLoadingFrames', { value: frames })
      requestAnimationFrame(sample)
    })
    let releaseSetup: (() => void) | undefined
    let releaseScripts: (() => void) | undefined
    const startupGate = new Promise<void>((resolve) => {
      releaseSetup = resolve
    })
    const scriptsGate = new Promise<void>((resolve) => {
      releaseScripts = resolve
    })
    await page.route('**/static/js/**', async (route) => {
      await scriptsGate
      await route.continue()
    })
    const startupRequests = new Set<string>()
    await page.route(/\/api\/(?:setup|status|home_page_content)(?:\?|$)/, async (route) => {
      const url = new URL(route.request().url())
      startupRequests.add(url.pathname)
      await startupGate
      const body = url.pathname.endsWith('/setup')
        ? { success: true, data: { status: true } }
        : { success: true, data: url.pathname.endsWith('/status') ? {} : '' }
      await route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(body),
      })
    })

    try {
      await page.goto('/', { waitUntil: 'commit' })
      await expect(page.locator('#boot')).toBeVisible()
      releaseScripts?.()
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible({
        timeout: 10_000,
      })

      await expect(page.getByRole('link', { name: 'Enter console' })).toBeVisible()
      await expect.poll(() => page.evaluate(() =>
        (window as Window & { __homepageLoadingFrames?: Array<{ heading: boolean }> })
          .__homepageLoadingFrames?.at(-1)?.heading ?? false
      )).toBe(true)
      const interactiveAt = await page.evaluate(() => performance.now())
      await expect.poll(() => [...startupRequests].sort()).toEqual([
        '/api/home_page_content',
        '/api/setup',
        '/api/status',
      ])
      const metrics = await page.evaluate(() => {
        const navigation = performance.getEntriesByType('navigation').at(0) as
          | PerformanceNavigationTiming
          | undefined
        return {
          frames: (window as Window & {
            __homepageLoadingFrames?: Array<{ at: number; loader: boolean; heading: boolean }>
          }).__homepageLoadingFrames ?? [],
          firstContentfulPaint: performance
            .getEntriesByName('first-contentful-paint')
            .at(0)?.startTime ?? null,
          resources: performance
            .getEntriesByType('resource')
            .map((entry) => ({ name: entry.name, startTime: entry.startTime, duration: entry.duration, transferSize: (entry as PerformanceResourceTiming).transferSize }))
            .filter((entry) => new URL(entry.name).origin === location.origin),
          navigation: navigation
            ? { responseStart: navigation.responseStart, domContentLoaded: navigation.domContentLoadedEventEnd, load: navigation.loadEventEnd }
            : null,
        }
      })
      await testInfo.attach(`homepage-${viewport.width}-timings`, {
        body: JSON.stringify({ viewport, interactiveAt, ...metrics }, null, 2),
        contentType: 'application/json',
      })
      expect(metrics.frames.some((frame) => frame.loader)).toBe(true)
      expect(metrics.frames.some((frame) => frame.heading)).toBe(true)
      expect(metrics.frames.filter((frame) => !frame.loader && !frame.heading)).toEqual([])
    } finally {
      releaseScripts?.()
      releaseSetup?.()
      const video = page.video()
      await context.close()
      if (video) {
        const videoPath = testInfo.outputPath(`homepage-loading-${viewport.width}.webm`)
        await video.saveAs(videoPath)
        await testInfo.attach(`homepage-loading-${viewport.width}-frames`, {
          path: videoPath,
          contentType: 'video/webm',
        })
      }
    }
  })

  test(`homepage load timings and painted frame are captured at ${viewport.width}px`, async ({ browser, baseURL }, testInfo) => {
    const context = await browser.newContext({
      baseURL,
      viewport,
      isMobile: viewport.width < 600,
      hasTouch: viewport.width < 600,
    })
    const page = await context.newPage()
    await page.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
    try {
      await page.goto('/', { waitUntil: 'commit' })
      await testInfo.attach(`homepage-${viewport.width}-normal-start`, {
        body: await page.screenshot(),
        contentType: 'image/png',
      })
      await expect(page.getByRole('heading', { level: 1 })).toBeVisible()
      await page.getByRole('link', { name: 'Enter console' }).click({ trial: true })
      const interactiveAt = await page.evaluate(() => performance.now())
      await page.waitForFunction(
        () => document.querySelector<HTMLElement>('.kiln-glaze')?.dataset.ready === 'true',
        undefined,
        { timeout: 5_000 }
      ).catch(() => {})
      const timings = await page.evaluate(() => ({
        firstContentfulPaint: performance.getEntriesByName('first-contentful-paint').at(0)?.startTime ?? null,
        navigation: performance.getEntriesByType('navigation').map((entry) => entry.toJSON()),
        resources: performance.getEntriesByType('resource').map((entry) => entry.toJSON()),
        shaderReady: document.querySelector<HTMLElement>('.kiln-glaze')?.dataset.ready === 'true',
      }))
      await testInfo.attach(`homepage-${viewport.width}-normal-timings`, {
        body: JSON.stringify({ viewport, interactiveAt, ...timings }, null, 2),
        contentType: 'application/json',
      })
      await testInfo.attach(`homepage-${viewport.width}-normal-interactive`, {
        body: await page.screenshot(),
        contentType: 'image/png',
      })
    } finally {
      await context.close()
    }
  })
}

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
    // Other browser projects leave models in the shared catalog. Search for
    // both fixtures so pagination cannot hide the public or a leaked private model.
    await publicPage.getByRole('textbox', { name: 'Search models', exact: true }).fill('security-plaza-')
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

      const copyTargets = [hero.getByRole('heading', { level: 1 }), hero.locator('.kiln-description'), hero.locator('.kiln-readout')]
      for (const target of [hero, ...copyTargets]) {
        await expect.poll(() => target.evaluate((element) => {
          const style = getComputedStyle(element)
          // WebKit exposes the operative prefixed property, not user-select.
          return style.getPropertyValue('user-select') || style.getPropertyValue('-webkit-user-select')
        })).toBe('none')
      }
      for (const copy of copyTargets) {
        await expect.soft(copy).toHaveCSS('pointer-events', 'none')
      }
      for (const action of await hero.locator('.kiln-actions a, .kiln-actions button').all()) {
        await expect.soft(action).toHaveCSS('pointer-events', 'auto')
      }
      const copyright = footer.locator('[data-slot="footer-copyright"]')
      await expect.soft(copyright).toHaveCount(1)
      await expect.soft(copyright).toContainText(/© \d{4} .+\. All rights reserved\./)
      await expect.soft(copyright).toContainText('New API. All rights reserved. Designed and developed by the project contributors.')
      await expect.soft(copyright.getByRole('link', { name: 'New API', exact: true })).toHaveCount(1)
      const copyrightBox = await copyright.boundingBox()
      const ageBox = await timer.boundingBox()
      if (!copyrightBox || !ageBox) throw new Error('Footer copyright layout is unavailable')
      if (viewport.width === 375) {
        expect.soft(ageBox.y).toBeGreaterThanOrEqual(copyrightBox.y + copyrightBox.height - 1)
        expect.soft(Math.abs(copyrightBox.x + copyrightBox.width / 2 - viewport.width / 2)).toBeLessThanOrEqual(1)
        expect.soft(Math.abs(ageBox.x + ageBox.width / 2 - viewport.width / 2)).toBeLessThanOrEqual(1)
      } else if (viewport.width === 1440) {
        const overlap = Math.min(copyrightBox.y + copyrightBox.height, ageBox.y + ageBox.height) - Math.max(copyrightBox.y, ageBox.y)
        expect.soft(overlap, 'copyright and site age share a balanced desktop row').toBeGreaterThan(0)
        expect.soft(copyrightBox.x + copyrightBox.width).toBeLessThanOrEqual(ageBox.x)
      }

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

test('desktop homepage copy passes hits through to ignition while action links retain keyboard navigation', async ({ page }) => {
  await page.setViewportSize({ width: 1440, height: 720 })
  await page.addInitScript(() => window.localStorage.setItem('i18nextLng', 'en'))
  await page.goto('/')
  const hero = page.locator('.kiln-hero')
  await expect(hero.locator('canvas')).toHaveAttribute('data-ready', 'true')
  const meter = hero.getByRole('meter', { name: 'Kiln temperature' })
  for (const target of [hero.getByRole('heading', { level: 1 }), hero.locator('.kiln-description'), hero.locator('.kiln-readout')]) {
    await expect.poll(async () => Number(await meter.getAttribute('aria-valuenow'))).toBeLessThan(1250)
    const bounds = await target.boundingBox()
    if (!bounds) throw new Error('Hero copy geometry is unavailable')
    const x = bounds.x + bounds.width / 2
    const y = bounds.y + bounds.height / 2
    expect(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.classList.contains('kiln-hero'), { x, y })).toBe(true)
    await page.mouse.dblclick(x, y)
    await expect(hero.locator('.kiln-click-glow')).toHaveAttribute('data-active', 'true')
    await expect(hero.locator('.kiln-state')).toHaveText('Kiln transformation · FORGING')
    expect(Number(await meter.getAttribute('aria-valuenow'))).toBeGreaterThan(1250)
    expect(await page.evaluate(() => window.getSelection()?.toString())).toBe('')
    await page.mouse.move(x - 10, y)
    await page.mouse.down()
    await page.mouse.move(x + 10, y + 5)
    await page.mouse.up()
    expect(await page.evaluate(() => window.getSelection()?.toString())).toBe('')
  }
  const consoleLink = hero.getByRole('link', { name: 'Enter console', exact: true })
  const modelsLink = hero.getByRole('link', { name: 'View models', exact: true })
  const signupLink = hero.getByRole('link', { name: 'Create account', exact: true })
  await consoleLink.focus()
  await expect(consoleLink).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(modelsLink).toBeFocused()
  await page.keyboard.press('Tab')
  await expect(signupLink).toBeFocused()
  await modelsLink.focus()
  await page.keyboard.press('Enter')
  await expect(page).toHaveURL(/\/pricing(?:[/?#]|$)/)
})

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
  // FORGING starts below 1250°C; sample the 100ms readout directly while it heats.
  await expect.poll(async () => Number(await temperature.getAttribute('aria-valuenow')), { intervals: [50] }).toBeGreaterThan(1250)
  await expect(home.locator('.kiln-state')).toHaveText('Kiln transformation · FORGING')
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
    test(`touch homepage ${viewport.width}x${viewport.height} ${theme} ignites taps while retaining scroll-safe glaze frames`, async ({ browser, baseURL }, testInfo) => {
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
        const glow = hero.locator('.kiln-click-glow')
        await expect(glow).toBeAttached()
        expect(await glow.evaluate((element) => element.closest('.kiln-cursor') === null)).toBe(true)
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
        const meter = hero.getByRole('meter', { name: 'Kiln temperature' })
        for (const target of [title, hero.locator('.kiln-readout')]) {
          await expect.poll(async () => Number(await meter.getAttribute('aria-valuenow'))).toBeLessThan(1250)
          const bounds = await target.boundingBox()
          if (!bounds) throw new Error('Tap target is unavailable')
          const x = bounds.x + bounds.width / 2
          const y = bounds.y + bounds.height / 2
          expect(await page.evaluate(({ x, y }) => document.elementFromPoint(x, y)?.classList.contains('kiln-hero'), { x, y })).toBe(true)
          await page.touchscreen.tap(x, y)
          await expect(glow).toHaveAttribute('data-active', 'true')
          await expect.poll(async () => Number(await meter.getAttribute('aria-valuenow')), { intervals: [50] }).toBeGreaterThan(1250)
          await expect(hero.locator('.kiln-state')).toHaveText('Kiln transformation · FORGING')
          expect(await page.evaluate(() => window.getSelection()?.toString())).toBe('')
        }
        await expect.poll(async () => Number(await meter.getAttribute('aria-valuenow'))).toBeLessThan(1250)
        // Mobile WebKit rejects mouse.wheel. Scroll the real page across
        // compositor frames in both engines, sampling the retained drawing
        // buffer on every step; unit pointer input covers tap-vs-drag/cancel.
        const bufferSamples = await hero.locator('canvas').evaluate(async (canvas) => {
          if (!(canvas instanceof HTMLCanvasElement)) throw new Error('The glaze is not a canvas element')
          const gl = canvas.getContext('webgl')
          if (!gl) throw new Error('The homepage WebGL context is unavailable')
          const sample = () => {
            const pixels = new Uint8Array(16)
            gl.readPixels(Math.floor(canvas.width / 2), Math.floor(canvas.height / 2), 2, 2, gl.RGBA, gl.UNSIGNED_BYTE, pixels)
            return Array.from(pixels).some((value, index) => index % 4 !== 3 && value > 0)
          }
          const samples: boolean[] = []
          const offsets: number[] = []
          for (const offset of [25, 50, 75, 100]) {
            window.scrollTo(0, offset)
            await new Promise<void>((resolve) => requestAnimationFrame(() => resolve()))
            offsets.push(window.scrollY)
            samples.push(sample())
          }
          return { preserve: gl.getContextAttributes()?.preserveDrawingBuffer, samples, offsets }
        })
        expect(bufferSamples.preserve).toBe(true)
        expect(bufferSamples.samples).toEqual([true, true, true, true])
        expect(bufferSamples.offsets[0]).toBeGreaterThan(0)
        expect(bufferSamples.offsets[3]).toBeGreaterThan(bufferSamples.offsets[0])
        await expect(hero.locator('canvas')).toHaveCSS('backface-visibility', 'hidden')
        await expect(hero.locator('canvas')).toHaveCSS('transform', /matrix/)
        await expect(hero.locator('canvas')).toHaveAttribute('data-ready', 'true')
        expect(Number(await meter.getAttribute('aria-valuenow'))).toBeLessThan(1250)
        await page.evaluate(() => window.scrollTo(0, 0))
        await expect.poll(() => page.evaluate(() => window.scrollY)).toBe(0)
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
    const hero = page.locator('.kiln-hero')
    await hero.tap({ position: { x: 180, y: 100 } })
    await expect(page.locator('.kiln-click-glow')).toHaveCount(0)
    expect(await page.evaluate(() => window.getSelection()?.toString())).toBe('')
    await expect(page.getByRole('meter', { name: 'Kiln temperature' })).toHaveAttribute('aria-valuenow', '1180')
    await expect(page.getByRole('link', { name: 'Enter console', exact: true })).toHaveAttribute('href', '/sign-in')
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true)
    await page.screenshot({ path: testInfo.outputPath('homepage-touch-reduced-motion.png'), fullPage: true })
  } finally {
    await context.close()
  }
})

test('a new visitor sees the configured homepage without flashing the default hero', async ({ browser, page, baseURL }) => {
  await loginAsRoot(page)
  const options = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  const key = 'HomePageContent'
  const original = options.data?.find((option) => option.key === key)?.value ?? ''
  const visitor = await browser.newContext({ baseURL })
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  try {
    await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value: '# Custom visitor homepage' } })
    const home = await visitor.newPage()
    await home.route('**/api/home_page_content*', async (route) => {
      await gate
      await route.continue()
    })
    const request = home.waitForRequest('**/api/home_page_content*')
    await home.goto('/', { waitUntil: 'commit' })
    await request
    await expect(home.locator('[data-home-pending]')).toBeVisible()
    await expect(home.locator('h1')).toHaveCount(0)
    release()
    await expect(home.getByRole('heading', { name: 'Custom visitor homepage' })).toBeVisible()
    await expect(home.locator('[data-home-pending]')).toHaveCount(0)

    await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value: '' } })
    const refresh = new Promise<void>((resolve) => { release = resolve })
    await home.route('**/api/home_page_content*', async (route) => {
      await refresh
      await route.continue()
    })
    const pending = home.waitForRequest('**/api/home_page_content*')
    await home.reload({ waitUntil: 'commit' })
    await pending
    await expect(home.locator('.kiln-public-home')).toBeVisible()
    await expect(home.getByRole('heading', { name: 'Custom visitor homepage' })).toHaveCount(0)
  } finally {
    release()
    await visitor.close()
    await apiRequest(page, '/api/option/', { method: 'PUT', data: { key, value: original } })
  }
})

test('an external frontend checks setup before painting a fresh installation', async ({ page }) => {
  await page.route('**/', async (route) => {
    const response = await route.fetch()
    const html = await response.text()
    await route.fulfill({
      response,
      body: html.replace(/data-custom-home-page="(?:true|false)"/, 'data-custom-home-page="__CUSTOM_HOME_PAGE__"'),
    })
  })
  let release!: () => void
  const gate = new Promise<void>((resolve) => { release = resolve })
  await page.route('**/api/setup*', async (route) => {
    await gate
    await route.fulfill({ json: { success: true, data: { status: false, root_init: false, database_type: 'sqlite' } } })
  })
  const request = page.waitForRequest('**/api/setup*')
  try {
    await page.goto('/', { waitUntil: 'commit' })
    await request
    await expect(page.locator('#boot')).toBeVisible()
    await expect(page.locator('.kiln-public-home')).toHaveCount(0)
  } finally {
    release()
  }
  await expect(page).toHaveURL(/\/setup(?:[?#]|$)/)
})
