import { appendFile, mkdir, readFile, stat, writeFile } from 'node:fs/promises'
import { join } from 'node:path'

import { chromium, webkit } from '@playwright/test'

type CanvasMetrics = {
  contextRequestAt: number | null
  contextCreatedAt: number | null
  contextAvailable: boolean | null
  firstDrawAt: number | null
  firstCanvasReadyAt: number | null
  contextLostAt: number | null
  routeRenderedAt: number | null
}

type HomepageFrame = {
  at: number
  loader: boolean
  heading: boolean
  canvasReady: boolean
  canvasWidth: number
  canvasHeight: number
  dpr: number
}

type HomepageWindow = Window & {
  __homepageMetrics?: CanvasMetrics
  __homepageFrames?: HomepageFrame[]
  __homepageActionableAt?: number
}

type CellSummary = {
  cell: string
  target: string
  targetSourceSha: string | null
  targetBuildRevision: string | null
  firstContentfulPaint: number | null
  actionableAt: number | null
  routeRenderedAt: number | null
  blankIntervalMs: number | null
  canvasReadyAt: number | null
  firstDrawAt: number | null
  contextLostAt: number | null
  contextAvailable: boolean | null
  videoBytes: number
  captureError: string | null
}

type BaselineCapture = {
  timeline?: { firstContentfulPaint?: number }
  actionableAt?: number
  blankIntervalMs?: number
  targetBuildRevision?: string | null
}

// Browser APIs only: this script never loads Playwright config or global setup.
const target = process.env.HOMEPAGE_CAPTURE_URL ?? 'https://newapi.azurekiln.cn/'
const output = process.env.HOMEPAGE_CAPTURE_DIR
if (!output) throw new Error('HOMEPAGE_CAPTURE_DIR is required')
await mkdir(output, { recursive: true })
const captureKind = process.env.HOMEPAGE_CAPTURE_KIND ?? 'production-baseline'
const viewports = [
  { width: 1440, height: 900 },
  { width: 375, height: 740 },
  { width: 390, height: 844 },
]
const results: CellSummary[] = []

let failed = false
for (const engine of [chromium, webkit]) {
  let browser: Awaited<ReturnType<typeof engine.launch>> | undefined
  try {
    browser = await engine.launch()
    for (const viewport of viewports) {
      const mobile = viewport.width < 600
      const stem = `${engine.name()}-${mobile ? 'touch' : 'desktop'}-${viewport.width}x${viewport.height}`
      const context = await browser.newContext({
        viewport,
        isMobile: mobile,
        hasTouch: mobile,
        deviceScaleFactor: mobile ? 2 : 1,
        reducedMotion: 'no-preference',
        serviceWorkers: 'block',
        recordHar: { path: join(output, `${stem}.har`), content: 'omit' },
        recordVideo: { dir: join(output, 'videos'), size: viewport },
      })
      const page = await context.newPage()
      const consoleErrors: string[] = []
      const pageErrors: string[] = []
      const networkErrors: Array<{ url: string; error: string | null }> = []
      const blockedMethods: string[] = []
      const waterfall: Record<string, unknown>[] = []
      const pendingResponses: Promise<void>[] = []
      const frameTimes: number[] = []
      let targetBuildRevision: string | null = null
      const capture: Record<string, unknown> = {
        target,
        capturedAt: new Date().toISOString(),
        captureKind,
        captureSourceSha: process.env.GITHUB_SHA ?? null,
        targetSourceSha: process.env.HOMEPAGE_CAPTURE_SOURCE_SHA ?? null,
        browser: engine.name(),
        browserVersion: browser.version(),
        viewport,
        deviceScaleFactor: mobile ? 2 : 1,
        consoleErrors,
        pageErrors,
        networkErrors,
        blockedMethods,
        waterfall,
        frameTimes,
      }
      await page.addInitScript(() => {
        const frames: HomepageFrame[] = []
        const metrics: CanvasMetrics = {
          contextRequestAt: null,
          contextCreatedAt: null,
          contextAvailable: null,
          firstDrawAt: null,
          firstCanvasReadyAt: null,
          contextLostAt: null,
          routeRenderedAt: null,
        }
        const originalGetContext = HTMLCanvasElement.prototype.getContext
        const observeGetContext = function (this: HTMLCanvasElement, ...args: unknown[]): RenderingContext | null {
          const isGlazeRequest = this.classList.contains('kiln-glaze') && args[0] === 'webgl'
          if (isGlazeRequest) metrics.contextRequestAt ??= performance.now()
          const context = Reflect.apply(originalGetContext, this, args) as ReturnType<typeof originalGetContext>
          if (isGlazeRequest) {
            metrics.contextAvailable ??= Boolean(context)
            if (context) metrics.contextCreatedAt ??= performance.now()
          }
          return context
        }
        HTMLCanvasElement.prototype.getContext = observeGetContext as typeof originalGetContext
        if (typeof WebGLRenderingContext !== 'undefined') {
          const originalDrawArrays = WebGLRenderingContext.prototype.drawArrays
          WebGLRenderingContext.prototype.drawArrays = function (...args: Parameters<typeof originalDrawArrays>) {
            const result = Reflect.apply(originalDrawArrays, this, args) as void
            if (this.canvas instanceof HTMLCanvasElement && this.canvas.classList.contains('kiln-glaze')) {
              metrics.firstDrawAt ??= performance.now()
            }
            return result
          }
        }
        const observeCanvas = () => {
          const canvas = document.querySelector<HTMLElement>('.kiln-glaze')
          if (canvas?.dataset.ready === 'true' && metrics.firstCanvasReadyAt === null) {
            metrics.firstCanvasReadyAt = performance.now()
          }
        }
        new MutationObserver(observeCanvas).observe(document, {
          subtree: true,
          attributes: true,
          attributeFilter: ['data-ready'],
        })
        document.addEventListener('webglcontextlost', (event) => {
          if (event.target instanceof HTMLCanvasElement && event.target.classList.contains('kiln-glaze')) {
            metrics.contextLostAt ??= performance.now()
          }
        }, true)
        Object.defineProperty(window, '__homepageMetrics', { value: metrics })
        const sample = () => {
          observeCanvas()
          const heading = document.querySelector('h1')
          const canvas = document.querySelector<HTMLCanvasElement>('.kiln-glaze')
          const state = {
            at: performance.now(),
            loader: Array.from(document.querySelectorAll('#boot, [data-home-pending]')).some((element) => element.getBoundingClientRect().height > 0),
            heading: Boolean(heading && heading.getBoundingClientRect().height),
            canvasReady: canvas?.dataset.ready === 'true',
            canvasWidth: canvas?.width ?? 0,
            canvasHeight: canvas?.height ?? 0,
            dpr: devicePixelRatio,
          }
          if (state.heading) metrics.routeRenderedAt ??= state.at
          const previous = frames.at(-1)
          if (!previous || previous.loader !== state.loader || previous.heading !== state.heading || previous.canvasReady !== state.canvasReady || previous.canvasWidth !== state.canvasWidth || previous.canvasHeight !== state.canvasHeight || previous.dpr !== state.dpr) {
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
        await cdp.send('Page.startScreencast', { format: 'jpeg', quality: 70, maxWidth: viewport.width, maxHeight: viewport.height, everyNthFrame: 1 })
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
        capture.headingVisibleObservedAt = await page.evaluate(() => performance.now())
        await page.locator('.kiln-actions a').first().click({ trial: true })
        capture.actionableAt = await page.evaluate(() => performance.now())
        await page.evaluate(() => {
          ;(window as HomepageWindow).__homepageActionableAt = performance.now()
        })
        capture.firstPaints = await page.evaluate(() =>
          performance.getEntriesByType('paint').map((entry) => ({ name: entry.name, at: entry.startTime }))
        )
        await page.waitForLoadState('networkidle', { timeout: 15_000 }).catch(() => {
          capture.networkIdleReached = false
        })
        capture.networkIdleReached ??= true
        await page.waitForFunction(() => {
          const metrics = (window as HomepageWindow).__homepageMetrics
          return metrics?.contextAvailable === false || metrics?.firstCanvasReadyAt != null
        }, undefined, { timeout: 5_000 }).catch(() => {
          capture.canvasObservationTimedOut = true
        })
        if (cdp) {
          await cdp.send('Page.stopScreencast')
          capture.frameCaptureStoppedAt = await page.evaluate(() => performance.now())
        }
        await page.waitForFunction(() => document.fonts.status === 'loaded', undefined, { timeout: 5_000 }).catch(() => {
          capture.fontsReady = false
        })
        capture.fontsReady ??= true
        await page.evaluate(async () => {
          await new Promise<void>((resolve) => {
            requestAnimationFrame(() => requestAnimationFrame(() => resolve()))
          })
        })
        const rendering = await page.evaluate(() => {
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
              ? {
                  ready: canvas.dataset.ready ?? null,
                  width: canvas.width,
                  height: canvas.height,
                  cssWidth: canvas.getBoundingClientRect().width,
                  cssHeight: canvas.getBoundingClientRect().height,
                  devicePixelRatio,
                  webglAvailable: canvas.dataset.ready === 'true' ? Boolean(canvas.getContext('webgl')) : null,
                  rendererPixelCap: innerWidth < 760 ? 160_000 : 260_000,
                  rendererDensity: Math.min(devicePixelRatio || 1, 1.5) * 0.6,
                }
              : null,
            actionableAt: (window as HomepageWindow).__homepageActionableAt ?? null,
            buildRevision: document.documentElement.dataset.buildRev ?? null,
          }
        })
        capture.rendering = rendering
        targetBuildRevision = rendering.buildRevision
      } catch (error) {
        failed = true
        capture.captureError = error instanceof Error ? error.message : String(error)
      } finally {
        if (cdp && capture.frameCaptureStoppedAt === undefined) {
          await cdp.send('Page.stopScreencast').catch(() => {})
        }
        const timeline = await page.evaluate(() => ({
          frames: (window as HomepageWindow).__homepageFrames ?? [],
          canvasMetrics: (window as HomepageWindow).__homepageMetrics ?? null,
          actionableAt: (window as HomepageWindow).__homepageActionableAt ?? null,
          firstContentfulPaint: performance.getEntriesByName('first-contentful-paint').at(0)?.startTime ?? null,
          paints: performance.getEntriesByType('paint').map((entry) => ({ name: entry.name, at: entry.startTime })),
          navigation: performance.getEntriesByType('navigation').map((entry) => entry.toJSON()),
          resources: performance.getEntriesByType('resource').map((entry) => entry.toJSON()),
        })).catch(() => null)
        capture.timeline = timeline
        capture.firstPaints = timeline?.paints ?? []
        capture.canvasMetrics = timeline?.canvasMetrics ?? null
        const metrics = timeline?.canvasMetrics
        const actionableAt = timeline?.actionableAt ?? null
        capture.routeRenderedAt = metrics?.routeRenderedAt ?? null
        capture.firstCanvasReadyDeltaMs = metrics?.firstCanvasReadyAt != null && actionableAt != null
          ? metrics.firstCanvasReadyAt - actionableAt
          : null
        capture.firstDrawDeltaMs = metrics?.firstDrawAt != null && actionableAt != null
          ? metrics.firstDrawAt - actionableAt
          : null
        capture.contextCreationDurationMs = metrics?.contextCreatedAt != null && metrics.contextRequestAt != null
          ? metrics.contextCreatedAt - metrics.contextRequestAt
          : null
        capture.contextToFirstDrawMs = metrics?.firstDrawAt != null && metrics.contextCreatedAt != null
          ? metrics.firstDrawAt - metrics.contextCreatedAt
          : null
        const frames = timeline?.frames ?? []
        const firstLoader = frames.findIndex((frame) => frame.loader)
        const firstBlank = firstLoader >= 0
          ? frames.slice(firstLoader).find((frame) => !frame.loader && !frame.heading)
          : undefined
        const firstHeading = frames.find((frame) => frame.heading)
        const blankIntervalMs = firstBlank && firstHeading
          ? Math.max(0, firstHeading.at - firstBlank.at)
          : firstHeading ? 0 : null
        capture.blankIntervalMs = blankIntervalMs
        capture.targetBuildRevision = targetBuildRevision
        try {
          await page.screenshot({
            path: join(output, `${stem}.png`),
            fullPage: true,
            animations: 'disabled',
            scale: 'css',
            timeout: 5_000,
          })
        } catch (error) {
          failed = true
          capture.screenshotError = error instanceof Error ? error.message : String(error)
        }
        const video = page.video()
        await context.close()
        await Promise.all(pendingResponses)
        let videoBytes = 0
        if (video) {
          const videoPath = join(output, `${stem}.webm`)
          await video.saveAs(videoPath)
          videoBytes = (await stat(videoPath)).size
          capture.video = `${stem}.webm`
          capture.videoBytes = videoBytes
        }
        if (videoBytes === 0) {
          failed = true
          capture.videoError = 'The browser capture did not produce a nonempty video'
        }
        results.push({
          cell: stem,
          target,
          targetSourceSha: process.env.HOMEPAGE_CAPTURE_SOURCE_SHA ?? null,
          targetBuildRevision,
          firstContentfulPaint: timeline?.firstContentfulPaint ?? null,
          actionableAt,
          routeRenderedAt: metrics?.routeRenderedAt ?? null,
          blankIntervalMs,
          canvasReadyAt: metrics?.firstCanvasReadyAt ?? null,
          firstDrawAt: metrics?.firstDrawAt ?? null,
          contextLostAt: metrics?.contextLostAt ?? null,
          contextAvailable: metrics?.contextAvailable ?? null,
          videoBytes,
          captureError: typeof capture.captureError === 'string' ? capture.captureError : null,
        })
        await writeFile(join(output, `${stem}.json`), JSON.stringify(capture, null, 2))
      }
    }
  } catch (error) {
    failed = true
    const captureError = error instanceof Error ? error.message : String(error)
    await writeFile(join(output, `${engine.name()}-capture-error.json`), JSON.stringify({
      target,
      captureKind,
      captureSourceSha: process.env.GITHUB_SHA ?? null,
      browser: engine.name(),
      captureError,
    }, null, 2))
    console.error(`${engine.name()} homepage capture failed: ${captureError}`)
  } finally {
    await browser?.close()
  }
}
await writeFile(join(output, 'summary.json'), JSON.stringify({
  captureKind,
  target,
  captureSourceSha: process.env.GITHUB_SHA ?? null,
  targetSourceSha: process.env.HOMEPAGE_CAPTURE_SOURCE_SHA ?? null,
  expectedCells: viewports.length * 2,
  capturedCells: results.length,
  results,
}, null, 2))
const baselineDirectory = process.env.HOMEPAGE_BASELINE_DIR
const summary = [
  `## Homepage loading: ${captureKind}`,
  '',
  `Target: ${target}. Capture source: ${process.env.GITHUB_SHA ?? 'local'}. Target source commit: ${process.env.HOMEPAGE_CAPTURE_SOURCE_SHA ?? 'not exposed by the production page'}. Target build revision is recorded per cell.`,
  '',
  '| Cell | Target build | Baseline FCP ms | Captured FCP ms | Baseline actionable ms | Captured actionable ms | Baseline blank ms | Captured blank ms | First canvas ready ms | WebGL available |',
  '| --- | --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: | --- |',
]
for (const result of results) {
  let baseline: BaselineCapture | null = null
  if (baselineDirectory) {
    baseline = await readFile(join(baselineDirectory, `${result.cell}.json`), 'utf8')
      .then((body) => JSON.parse(body) as BaselineCapture)
      .catch(() => null)
  }
  const value = (number: number | null | undefined) => number == null ? 'unavailable' : number.toFixed(1)
  summary.push(`| ${result.cell} | ${result.targetBuildRevision ?? 'unknown'} | ${value(baseline?.timeline?.firstContentfulPaint)} | ${value(result.firstContentfulPaint)} | ${value(baseline?.actionableAt)} | ${value(result.actionableAt)} | ${value(baseline?.blankIntervalMs)} | ${value(result.blankIntervalMs)} | ${value(result.canvasReadyAt)} | ${String(result.contextAvailable)} |`)
}
summary.push('', 'Canvas readiness and WebGL availability are observations; first actionable is recorded before waiting for the canvas. Production and local candidate have different network paths; the full per-cell JSON/HAR and browser video remain the timing evidence.', '')
await writeFile(join(output, 'summary.md'), summary.join('\n'))
if (process.env.GITHUB_STEP_SUMMARY) {
  await appendFile(process.env.GITHUB_STEP_SUMMARY, summary.join('\n'))
}
if (results.length !== viewports.length * 2) failed = true
if (failed) process.exitCode = 1
