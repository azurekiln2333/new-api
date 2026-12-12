import { mkdir, writeFile } from 'node:fs/promises'
import { join } from 'node:path'

import { chromium, webkit } from '@playwright/test'

// Browser APIs only: this script never loads Playwright config or global setup.
const target = process.env.HOMEPAGE_CAPTURE_URL ?? 'https://newapi.azurekiln.cn/'
const output = process.env.HOMEPAGE_CAPTURE_DIR
if (!output) throw new Error('HOMEPAGE_CAPTURE_DIR is required')
await mkdir(output, { recursive: true })

let failed = false
for (const engine of [chromium, webkit]) {
  const browser = await engine.launch()
  try {
    for (const viewport of [
      { width: 1440, height: 900 },
      { width: 375, height: 740 },
      { width: 390, height: 844 },
    ]) {
      if (engine === webkit && viewport.width === 1440) continue
      const mobile = viewport.width < 600
      const stem = `${engine.name()}-${mobile ? 'touch' : 'desktop'}-${viewport.width}x${viewport.height}`
      const context = await browser.newContext({
        viewport,
        isMobile: mobile,
        hasTouch: mobile,
        deviceScaleFactor: 1,
        reducedMotion: 'no-preference',
        serviceWorkers: 'block',
        recordHar: { path: join(output, `${stem}.har`), content: 'omit' },
      })
      const page = await context.newPage()
      const consoleErrors: string[] = []
      const pageErrors: string[] = []
      const networkErrors: Array<{ url: string; error: string | null }> = []
      const blockedMethods: string[] = []
      const waterfall: Record<string, unknown>[] = []
      const pendingResponses: Promise<void>[] = []
      const frameTimes: number[] = []
      const capture: Record<string, unknown> = {
        target,
        capturedAt: new Date().toISOString(),
        sourceSha: process.env.GITHUB_SHA ?? null,
        browser: engine.name(),
        browserVersion: browser.version(),
        viewport,
        consoleErrors,
        pageErrors,
        networkErrors,
        blockedMethods,
        waterfall,
        frameTimes,
      }
      await page.addInitScript(() => {
        const frames: { at: number; loader: boolean; heading: boolean; canvasReady: boolean }[] = []
        const sample = () => {
          const heading = document.querySelector('h1')
          const state = {
            at: performance.now(),
            loader: Array.from(document.querySelectorAll('#boot, [data-home-pending]')).some((element) => element.getBoundingClientRect().height > 0),
            heading: Boolean(heading && heading.getBoundingClientRect().height),
            canvasReady: document.querySelector<HTMLElement>('.kiln-glaze')?.dataset.ready === 'true',
          }
          const previous = frames.at(-1)
          if (!previous || previous.loader !== state.loader || previous.heading !== state.heading || previous.canvasReady !== state.canvasReady) {
            frames.push(state)
          }
          if (performance.now() < 45_000) requestAnimationFrame(sample)
        }
        Object.defineProperty(window, '__homepageFrames', { value: frames })
        requestAnimationFrame(sample)
      })
      page.on('response', (response) => {
        const request = response.request()
        pendingResponses.push((async () => {
          await response.finished()
          const headers = await response.allHeaders()
          const sizes = await request.sizes()
          waterfall.push({
            url: response.url(),
            resourceType: request.resourceType(),
            status: response.status(),
            timing: request.timing(),
            sizes,
            contentEncoding: headers['content-encoding'] ?? null,
            cacheControl: headers['cache-control'] ?? null,
            cacheStatus: headers['cf-cache-status'] ?? null,
          })
        })().catch((error: unknown) => {
          waterfall.push({ url: response.url(), error: String(error) })
        }))
      })
      const cdp = engine === chromium ? await context.newCDPSession(page) : null
      if (cdp) {
        await cdp.send('Page.enable')
        cdp.on('Page.screencastFrame', (event) => {
          const frameIndex = frameTimes.length
          frameTimes.push(event.metadata.timestamp ?? 0)
          pendingResponses.push(writeFile(join(output, `${stem}-frame-${String(frameIndex).padStart(4, '0')}.jpg`), Buffer.from(event.data, 'base64')))
          void cdp.send('Page.screencastFrameAck', { sessionId: event.sessionId })
        })
        await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 70, maxWidth: viewport.width, maxHeight: viewport.height, everyNthFrame: 5 })
      }
      page.on('console', (message) => {
        if (message.type() === 'error') consoleErrors.push(message.text())
      })
      page.on('pageerror', (error) => pageErrors.push(error.message))
      page.on('requestfailed', (request) => {
        networkErrors.push({
          url: request.url(),
          error: request.failure()?.errorText ?? null,
        })
      })
      // Enforce the anonymous, read-only capture boundary even if page code changes.
      await context.route('**/*', async (route) => {
        const method = route.request().method()
        if (method !== 'GET' && method !== 'HEAD') {
          blockedMethods.push(method)
          await route.abort('blockedbyclient')
          return
        }
        await route.continue()
      })
      try {
        const response = await page.goto(target, {
          waitUntil: 'commit',
          timeout: 45_000,
        })
        capture.httpStatus = response?.status() ?? null
        await page.locator('h1').waitFor({ state: 'visible', timeout: 15_000 })
        await page.locator('.kiln-actions a').first().click({ trial: true })
        capture.interactive = await page.evaluate(() => ({
          at: performance.now(),
          paint: performance.getEntriesByType('paint').map((entry) => ({ name: entry.name, at: entry.startTime })),
        }))
        if (cdp) {
          await cdp.send('Page.stopScreencast')
          capture.frameCaptureStoppedAt = await page.evaluate(() => performance.now())
        }
        await page.waitForLoadState('networkidle', { timeout: 15_000 })
        await page.evaluate(async () => {
          await document.fonts.ready
          await new Promise<void>((resolve) => {
            requestAnimationFrame(() => requestAnimationFrame(() => resolve()))
          })
        })
        capture.rendering = await page.evaluate(() => {
          const hero = document.querySelector('.kiln-hero')
          const footer = document.querySelector('.kiln-footer')
          const canvas = document.querySelector<HTMLCanvasElement>('.kiln-glaze')
          const heroBox = hero?.getBoundingClientRect()
          return {
            title: document.title,
            heading: document.querySelector('h1')?.textContent,
            coarsePointer: matchMedia('(pointer: coarse)').matches,
            touch: navigator.maxTouchPoints > 0,
            reducedMotion: matchMedia('(prefers-reduced-motion: reduce)').matches,
            viewport: { width: innerWidth, height: innerHeight },
            scrollWidth: document.documentElement.scrollWidth,
            heroHeight: heroBox?.height ?? null,
            footerTop: footer?.getBoundingClientRect().top ?? null,
            canvas: canvas
              ? { ready: canvas.dataset.ready ?? null, width: canvas.width, height: canvas.height }
              : null,
          }
        })
      } catch (error) {
        failed = true
        capture.captureError = error instanceof Error ? error.message : String(error)
      } finally {
        if (cdp && capture.frameCaptureStoppedAt === undefined) {
          await cdp.send('Page.stopScreencast')
        }
        capture.timeline = await page.evaluate(() => ({
          frames: (window as Window & { __homepageFrames?: unknown }).__homepageFrames,
          navigation: performance.getEntriesByType('navigation').map((entry) => entry.toJSON()),
          resources: performance.getEntriesByType('resource').map((entry) => entry.toJSON()),
        })).catch(() => null)
        try {
          await page.screenshot({
            path: join(output, `${stem}.png`),
            fullPage: true,
            animations: 'disabled',
            scale: 'css',
          })
        } catch (error) {
          failed = true
          capture.screenshotError = error instanceof Error ? error.message : String(error)
        }
        await Promise.all(pendingResponses)
        await writeFile(join(output, `${stem}.json`), JSON.stringify(capture, null, 2))
        await context.close()
      }
    }
  } finally {
    await browser.close()
  }
}
if (failed) process.exitCode = 1
