import { randomUUID } from 'node:crypto'

import { expect, test } from '@playwright/test'
import type { Locator, Page } from '@playwright/test'

import { apiRequest } from './helpers/api'
import { loginAsRoot } from './helpers/auth'

type Plan = { id: number; title: string; enabled: boolean }

// A site-wide administrator theme (option ThemeSettings) overrides the local
// preference; clear its mode so the test controls the resolved html class
// through localStorage + media.
const THEME_SETTINGS_OPTION_KEY = 'ThemeSettings'

async function createPlan(page: Page, title: string, price: number) {
  const created = await apiRequest<Plan>(page, '/api/subscription/admin/plans', {
    method: 'POST',
    data: { plan: {
      title,
      subtitle: 'Outlined surface fixture',
      price_amount: price,
      currency: 'USD',
      duration_unit: 'month',
      duration_value: 1,
      custom_seconds: 0,
      quota_reset_period: 'never',
      quota_reset_custom_seconds: 0,
      enabled: true,
      sort_order: 0,
      allow_balance_pay: true,
      allow_wallet_overflow: true,
      max_purchase_per_user: 0,
      total_amount: 1000,
      upgrade_group: '',
      downgrade_group: '',
    } },
  })
  expect(created.data?.id).toBeGreaterThan(0)
  return created.data!
}

// Parse a computed `box-shadow`/`outline` list. None of the listed layers is
// painting: `none` has no layer, a transparent shadow (`rgba(..., 0)`,
// `oklab(0.145 0 0 / 0.1)` keeps its alpha after the `/`) covers nothing, and a
// `0px 0px 0px 1px` ring is the flat border the console draws instead of
// elevation (Tailwind v4 ring = outline or a box-shadow ring). Any visible
// layer with offset/blur/spread beyond that 1px ring is elevation. Every
// layer is inspected, so a ring followed by a drop shadow is still a shadow.
// One splitter handles rgb/rgba, hsl/hsla, oklab/oklch/lab/lch (computed from
// oklch theme tokens) and hex colors so both checks share the same rule.
const SHADOW_COLOR = /(?:rgba?|hsla?|oklab|oklch|lab|lch|color)\([^()]*\)|#[0-9a-f]{3,8}\b/i

function elevationLayers(value: string): Array<{ shade: string; isRing: boolean }> {
  if (value === 'none') return []
  const layers: Array<{ shade: string; isRing: boolean }> = []
  let depth = 0
  let current = ''
  const flush = () => {
    const shade = current.trim()
    current = ''
    if (!shade) return
    const color = shade.match(SHADOW_COLOR)?.[0]
    if (!color) {
      layers.push({ shade, isRing: false })
      return
    }
    if (paintOpacity(color) <= 0) return
    if (/\binset\b/.test(shade)) {
      layers.push({ shade, isRing: false })
      return
    }
    // Geometry is whatever numeric tokens remain once the color is removed.
    const lengths = shade.replace(color, ' ').match(/-?[\d.]+(?:px)?/g)?.map(parseFloat) ?? []
    const [x, y, blur, spread, extra] = lengths
    const isRing = extra === undefined && lengths.length === 4
      && x === 0 && y === 0 && blur === 0 && spread > 0 && spread <= 1
    layers.push({ shade, isRing })
  }
  for (const char of value) {
    if (char === '(') depth += 1
    if (char === ')') depth -= 1
    if (char === ',' && depth === 0) {
      flush()
      continue
    }
    current += char
  }
  flush()
  return layers
}

function elevatedShadows(value: string): string[] {
  return elevationLayers(value).filter((layer) => !layer.isRing).map((layer) => layer.shade)
}

function paintOpacity(color: string): number {
  const trimmed = color.trim()
  if (trimmed === 'transparent') return 0
  const hex = trimmed.match(/^#([0-9a-f]{3,8})$/i)
  if (hex) {
    const digits = hex[1]
    if (digits.length === 4) return parseInt(digits[3] + digits[3], 16) / 255
    if (digits.length === 8) return parseInt(digits.slice(6), 16) / 255
    return 1
  }
  const functional = trimmed.match(/^[a-z]+\(([^)]*)\)$/i)
  if (!functional) return 1
  const [main, alpha] = functional[1].split('/')
  if (alpha !== undefined) {
    const value = alpha.trim()
    return value.endsWith('%') ? parseFloat(value) / 100 : Number(value)
  }
  const parts = main.split(/[\s,]+/).filter(Boolean)
  // Legacy comma syntax carries alpha as the 4th component; the space syntax
  // with slash was handled above.
  if (parts.length >= 4 && /^[\d.]+%?$/.test(parts[3])) {
    return parts[3].endsWith('%') ? parseFloat(parts[3]) / 100 : Number(parts[3])
  }
  return 1
}

function elevationsFromOutline(style: string, width: string, color: string): string[] {
  if (style === 'none' || style === 'hidden') return []
  if (parseFloat(width) <= 1) return []
  if (paintOpacity(color) <= 0) return []
  return [`${width} ${style} ${color}`]
}

async function readShadowState(layer: Locator) {
  return layer.evaluate((element) => {
    const computed = getComputedStyle(element)
    return {
      boxShadow: computed.boxShadow,
      outlineStyle: computed.outlineStyle,
      outlineWidth: computed.outlineWidth,
      outlineColor: computed.outlineColor,
      borderWidth: parseFloat(computed.borderTopWidth),
      borderColor: computed.borderTopColor,
      transform: computed.transform,
      width: element.getBoundingClientRect().width,
      height: element.getBoundingClientRect().height,
    }
  })
}

function expectNoElevation(state: Awaited<ReturnType<typeof readShadowState>>, label: string) {
  const elevations = [
    ...elevatedShadows(state.boxShadow),
    ...elevationsFromOutline(state.outlineStyle, state.outlineWidth, state.outlineColor),
  ]
  expect(elevations, `${label} has only flat layers`).toEqual([])
}

// `expectFlatEdge` covers cards and floating layers. The painted outline may
// be a visible 1px border, a ring drawn as outline, or a ring drawn as a
// non-offset, non-blurred 1px box-shadow layer. Layout is confirmed by the
// visibility and non-empty box the poll waits for; every shadow layer and
// any outline wider than 1px must stay flat.
function keepsEdge(state: Awaited<ReturnType<typeof readShadowState>>) {
  if (state.width <= 0 || state.height <= 0) return false
  if (state.borderWidth >= 1 && paintOpacity(state.borderColor) > 0) return true
  if (state.outlineStyle !== 'none' && state.outlineStyle !== 'hidden') {
    if (parseFloat(state.outlineWidth) >= 1 && paintOpacity(state.outlineColor) > 0) return true
  }
  return state.boxShadow !== 'none'
    && elevationLayers(state.boxShadow).some((layer) => layer.isRing)
}

async function expectFlatEdge(layer: Locator, label: string) {
  await expect(layer, label).toBeVisible()
  await expect.poll(async () => keepsEdge(await readShadowState(layer)), {
    message: `${label} keeps a visible outline`,
  }).toBe(true)
  const state = await readShadowState(layer)
  expectNoElevation(state, label)
  expect(state.transform, `${label} is not lifted`).toBe('none')
}

// Options and menu rows are not surfaces: no elevation is the only contract.
async function expectNoShadow(layer: Locator, label: string) {
  await expect(layer, label).toBeVisible()
  expectNoElevation(await readShadowState(layer), label)
}

async function readGlobalThemeOption(page: Page): Promise<{ key: string; value: string }> {
  const listed = await apiRequest<{ key: string; value: string }[]>(page, '/api/option/')
  return {
    key: THEME_SETTINGS_OPTION_KEY,
    value: listed.data?.find((option) => option.key === THEME_SETTINGS_OPTION_KEY)?.value ?? '',
  }
}

for (const width of [1440, 375]) {
  for (const theme of ['light', 'dark'] as const) {
    test(`Console surfaces stay flat at ${width}px ${theme}: wallet plans, overview, overlays`, async ({ page }) => {
      test.setTimeout(180_000)
      await page.setViewportSize({ width, height: 1000 })
      await page.emulateMedia({ colorScheme: theme, reducedMotion: 'reduce' })
      await page.addInitScript(() => {
        localStorage.setItem('i18nextLng', 'en')
        // Clear a locally chosen theme so the remote administrator theme
        // (if any) and the emulated media query decide the resolved mode.
        localStorage.removeItem('newapi:theme:v1:mode')
      })
      await loginAsRoot(page)
      const suffix = randomUUID().slice(0, 8)
      const plans: Plan[] = []
      let themeOption: { key: string; value: string } | undefined
      try {
        themeOption = await readGlobalThemeOption(page)
        const parsedTheme = themeOption.value ? JSON.parse(themeOption.value) as Record<string, unknown> : {}
        if ('mode' in parsedTheme) {
          const { mode: _mode, ...localTheme } = parsedTheme
          await apiRequest(page, '/api/option/', {
            method: 'PUT',
            data: { key: THEME_SETTINGS_OPTION_KEY, value: JSON.stringify(localTheme) },
          })
        }
        await apiRequest(page, '/api/option/payment_compliance', {
          method: 'POST',
          data: { confirmed: true },
        })
        plans.push(await createPlan(page, `Outlined Plan A ${suffix}`, 1))
        plans.push(await createPlan(page, `Outlined Plan B ${suffix}`, 2))
        expect(plans.length).toBe(2)

        // Wallet: with two plans the first one is the recommended card.
        await page.goto('/wallet')
        await expect(page.getByRole('heading', { name: 'Wallet', exact: true })).toBeVisible()
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        // Each plan title is one h4; the nearest Card ancestor is the plan's
        // own card (the TitledCard shell also renders Card and contains it).
        const planByTitle = (title: string) =>
          page
            .getByRole('heading', { name: title, level: 4, exact: true })
            .locator('xpath=ancestor::*[@data-slot="card"][1]')
        const firstPlan = planByTitle(plans[0].title)
        const secondPlan = planByTitle(plans[1].title)
        await expect(firstPlan).toHaveCount(1)
        await expect(secondPlan).toHaveCount(1)
        await expectFlatEdge(firstPlan, 'recommended plan card')
        await expectFlatEdge(secondPlan, 'second plan card')
        const distinct = await page.evaluate(([a, b]) => {
          const headingFor = (title: string) => Array.from(document.querySelectorAll('h4')).find((element) => element.textContent?.trim() === title) ?? null
          const ownCard = (title: string) => headingFor(title)?.closest("[data-slot='card']") ?? null
          const first = ownCard(a)
          const second = ownCard(b)
          const firstHeading = headingFor(a)
          const secondHeading = headingFor(b)
          return Boolean(first && second && firstHeading && secondHeading
            && first !== second
            && first.contains(firstHeading) && second.contains(secondHeading)
            && !first.contains(secondHeading) && !second.contains(firstHeading))
        }, [plans[0].title, plans[1].title])
        expect(distinct, 'plan cards are distinct and not the titled shell').toBe(true)

        // Billing preference select inside the plans titled card: the title is
        // rendered by CardTitle (a div), not a heading element.
        const plansShell = page
          .locator("[data-slot='card']")
          .filter({ hasText: 'Subscription Plans' })
          .filter({ hasText: 'My Subscriptions' })
          .first()
        await expectFlatEdge(plansShell, 'subscription plans shell')
        const planTrigger = plansShell.locator('[data-slot="select-trigger"]').first()
        await expect(planTrigger).toBeVisible()
        await planTrigger.scrollIntoViewIfNeeded()
        await planTrigger.click()
        const selectContent = page.locator("[data-slot='select-content']")
        const selectOptions = selectContent.locator("[data-slot='select-item']")
        await expect(selectContent).toBeVisible()
        await expect.poll(() => selectContent.evaluate((element) =>
          element.getAnimations().every((animation) => animation.playState === 'finished')
        )).toBe(true)
        await expectFlatEdge(selectContent, 'select menu')
        const visibleOptions = await selectOptions.all()
        expect(visibleOptions.length).toBeGreaterThan(0)
        for (const option of visibleOptions) {
          await expectNoShadow(option, 'select option')
        }
        await page.keyboard.press('Escape')
        // Base UI keeps a closed popup mounted during its exit lifecycle;
        // assert that it is no longer open instead of requiring DOM removal.
        await expect
          .poll(() =>
            page.locator("[data-slot='select-content'][data-open]").count()
          )
          .toBe(0)

        // Real wallet tooltip: the wallet renders a Base UI TooltipTrigger
        // only for a disabled payment-method button whose amount is below
        // that method's minimum. Stripe (min = StripeMinTopUp) is rendered
        // once its credentials are configured and compliance is confirmed.
        // Select the smallest preset so any method with a higher minimum
        // mounts its disabled tooltip trigger, then hover the first one.
        const smallestPreset = page.getByRole('button').filter({ hasText: /^\d[\d,]*(?:\.\d+)?$/ }).first()
        if ((await smallestPreset.count()) > 0 && await smallestPreset.isVisible()) {
          await smallestPreset.click()
          const belowMin = page.locator('[data-slot="tooltip-trigger"] button:disabled').first()
          if ((await belowMin.count()) > 0) {
            await expect(belowMin).toBeVisible()
            await belowMin.hover()
            const walletTooltip = page.locator("[data-slot='tooltip-content']").first()
            await expect(walletTooltip).toBeVisible()
            await expectFlatEdge(walletTooltip, 'wallet tooltip')
            await page.mouse.move(0, 0)
            await expect.poll(() => page.locator("[data-slot='tooltip-content']").count()).toBe(0)
          }
        }

        // Overview: every card-surface element and the two admin panels.
        await page.goto('/dashboard/overview')
        await expect(page.getByRole('heading', { name: 'Overview', exact: true })).toBeVisible()
        await expect(page.locator('html')).toHaveClass(new RegExp(`(^|\\s)${theme}(\\s|$)`))
        const summaryHeading = page.getByRole('heading', { name: 'Usage at a glance', exact: true })
        await expect(summaryHeading).toBeVisible()
        // The shadow-xs container is the rounded wrapper around the summary.
        const summaryPanel = summaryHeading.locator('xpath=ancestor::div[contains(@class,"rounded-2xl")][1]')
        await expectFlatEdge(summaryPanel, 'overview summary panel')
        // Each "Usage at a glance" tile is a bordered StaggerItem wrapping a
        // borderless StatCard (role=article); the StaggerItem carries the box.
        const tileFrames = summaryPanel.locator("[role='article']")
        const tileCount = await tileFrames.count()
        expect(tileCount).toBeGreaterThan(0)
        for (let index = 0; index < tileCount; index += 1) {
          const frame = tileFrames.nth(index).locator('xpath=ancestor::div[1]')
          await expectFlatEdge(frame, 'overview summary tile')
        }
        // Performance health is a bordered section; API Info is a region whose
        // PanelWrapper carries the border. The API Info panel renders only
        // when at least one API entry is configured (empty state otherwise), so
        // assert the panel surface when entries exist and rely on the wallet
        // and overview card checks plus the Vitest suites for the rest.
        // Assertions here target named panels only, never global Card/article
        // counts, so a clean fixture without API entries passes.
        const performance = page.getByRole('region', { name: 'Performance health', exact: true })
        await performance.first().scrollIntoViewIfNeeded()
        await expect(performance).toHaveCount(1)
        await expectFlatEdge(performance, 'overview performance panel')
        const apiInfo = page.getByRole('region', { name: 'API Info', exact: true })
        if ((await apiInfo.count()) > 0 && await apiInfo.first().isVisible()) {
          // The region is only the @container layout box; the bordered panel
          // frame is the direct child rendered by PanelWrapper (loading, empty
          // or populated).
          const apiInfoFrame = apiInfo.first().locator(':scope > div').first()
          await expect(apiInfoFrame).toBeVisible()
          await expectFlatEdge(apiInfoFrame, 'overview API Info panel')
        }
        expect(await performance.evaluate((panel) => {
          const bordered = parseFloat(getComputedStyle(panel).borderTopWidth) >= 1
          return bordered && panel.querySelector("[data-slot='card']") === null
            && !panel.closest("[data-slot='card']")
            && panel.getBoundingClientRect().width > 0
        }), 'performance panel is the bordered PanelWrapper, not a Card').toBe(true)
        // The article itself is a borderless div; the bordered box is its
        // StaggerItem frame. Find the nearest ancestor carrying the border.
        const last24h = page.getByRole('article', { name: 'Last 24h usage', exact: true })
        await expect(last24h).toHaveCount(1)
        await expect(last24h).toBeVisible()
        const last24hFrame = last24h.locator(
          'xpath=ancestor::*[self::div or self::section][contains(concat(" ", normalize-space(@class), " "), " border ") or contains(concat(" ", normalize-space(@class), " "), " border-")][1]',
        )
        await expect(last24hFrame).toHaveCount(1)
        await expectFlatEdge(last24hFrame, 'overview usage card')

        // API Info tooltips are reachable once at least one API entry renders.
        const latency = page.getByRole('button', { name: 'Test Latency', exact: true }).first()
        if ((await latency.count()) > 0) {
          await latency.scrollIntoViewIfNeeded()
          await latency.hover()
          const overviewTooltip = page.locator('[data-slot="tooltip-content"]')
            .filter({ hasText: 'Test Latency' })
            .first()
          await expect(overviewTooltip).toBeVisible()
          await expectFlatEdge(overviewTooltip, 'API Info tooltip')
          await page.mouse.move(0, 0)
          await expect.poll(() => page.locator('[data-slot="tooltip-content"]').count()).toBe(0)
        }
      } finally {
        for (const plan of plans) {
          await apiRequest(page, `/api/subscription/admin/plans/${plan.id}`, { method: 'PATCH', data: { enabled: false } })
        }
        if (themeOption?.value) {
          await apiRequest(page, '/api/option/', {
            method: 'PUT',
            data: themeOption,
          })
        }
      }
    })
  }
}
