import { mkdir, writeFile } from 'node:fs/promises'
import { join } from 'node:path'

import { chromium, webkit } from '@playwright/test'

// Browser APIs only: this script never loads Playwright config or global setup.
const target = 'https://newapi.azurekiln.cn/'
const output = process.env.HOMEPAGE_CAPTURE_DIR
if (!output) throw new Error('HOMEPAGE_CAPTURE_DIR is required')
await mkdir(output, { recursive: true })

let failed = false
for (const engine of [chromium, webkit]) {
  const browser = await engine.launch()
  try {
    for (const viewport of [
      { width: 375, height: 740 },
      { width: 390, height: 844 },
    ]) {
      const context = await browser.newContext({
        viewport,
        isMobile: true,
        hasTouch: true,
        deviceScaleFactor: 1,
        reducedMotion: 'no-preference',
        serviceWorkers: 'block',
      })
      const page = await context.newPage()
      const consoleErrors: string[] = []
      const pageErrors: string[] = []
      const networkErrors: Array<{ url: string; error: string | null }> = []
      const blockedMethods: string[] = []
      const stem = `${engine.name()}-touch-${viewport.width}x${viewport.height}`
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
          waitUntil: 'load',
          timeout: 45_000,
        })
        capture.httpStatus = response?.status() ?? null
        await page.locator('h1').waitFor({ state: 'visible', timeout: 15_000 })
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
        await writeFile(join(output, `${stem}.json`), JSON.stringify(capture, null, 2))
        await context.close()
      }
    }
  } finally {
    await browser.close()
  }
}
if (failed) process.exitCode = 1
