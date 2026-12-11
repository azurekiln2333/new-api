import {
  act,
  createEvent,
  fireEvent,
  render,
  renderHook,
  screen,
} from '@testing-library/react'
import i18next, { createInstance } from 'i18next'
import type { AnchorHTMLAttributes, ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zhCN from '@/i18n/locales/zh.json'

import { Home } from '..'
import { GlazeCanvas } from '../components/glaze-canvas'
import { SiteAge } from '../components/site-age'
import { useHomeMotion } from '../hooks/use-home-motion'
import { getSiteAgeParts } from '../lib/site-age'

const state = vi.hoisted(() => ({
  content: '',
  isLoaded: true,
  isUrl: false,
  authenticated: false,
  siteStartedAt: 1_700_000_000,
  footerHtml: '',
}))

vi.mock('@tanstack/react-router', () => ({
  Link: (props: AnchorHTMLAttributes<HTMLAnchorElement> & { to: string }) => {
    const { to, ...rest } = props
    return <a {...rest} href={to} />
  },
}))
vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: ReactNode }) => props.children,
}))
vi.mock('@/components/rich-content', () => ({
  RichContent: (props: { mode: string; content: string }) => (
    <article data-mode={props.mode}>{props.content}</article>
  ),
}))
vi.mock('@/context/theme-provider', () => ({
  useTheme: () => ({ resolvedTheme: 'light' }),
}))
vi.mock('@/stores/auth-store', () => ({
  useAuthStore: () => ({
    auth: { user: state.authenticated ? { id: 1 } : null },
  }),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: { docs_link: 'https://docs.example.test' } }),
}))
vi.mock('@/hooks/use-system-config', () => ({
  useSystemConfig: () => ({
    siteStartedAt: state.siteStartedAt,
    footerHtml: state.footerHtml,
    demoSiteEnabled: false,
  }),
}))
vi.mock('../hooks', () => ({
  useHomePageContent: () => ({
    content: state.content,
    isLoaded: state.isLoaded,
    isUrl: state.isUrl,
  }),
}))

beforeEach(async () => {
  Object.assign(state, {
    content: '',
    isLoaded: true,
    isUrl: false,
    authenticated: false,
    siteStartedAt: 1_700_000_000,
    footerHtml: '',
  })
  await i18next.init({
    lng: 'en',
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('kiln homepage', () => {
  test('default homepage shows the glaze readout and retains console, model catalog, registration and blended attribution', () => {
    render(<Home />)
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      'Route intelligence through the kiln.'
    )
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      'Forge every request with intent.'
    )
    expect(
      screen.queryByText('Unified API Gateway for')
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Cherry Studio')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Enter console' })).toHaveAttribute(
      'href',
      '/sign-in'
    )
    expect(screen.getByRole('link', { name: 'View models' })).toHaveAttribute(
      'href',
      '/pricing'
    )
    expect(screen.queryByRole('link', { name: 'Docs' })).not.toBeInTheDocument()
    expect(screen.queryByText('AzureKilnAPI')).not.toBeInTheDocument()
    expect(
      screen.queryByText('Explore the possibilities')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText('From a spark to your next creation.')
    ).not.toBeInTheDocument()
    expect(
      screen.getByRole('complementary', { name: 'Kiln temperature' })
    ).toHaveTextContent('1180°C')
    expect(
      screen.getByRole('meter', { name: 'Kiln temperature' })
    ).toHaveAttribute('aria-valuenow', '1180')
    expect(
      screen.getByRole('complementary', { name: 'Kiln temperature' })
    ).toHaveTextContent('Kiln steady · READY')
    expect(screen.queryByText('Glaze stable · STABLE')).not.toBeInTheDocument()
    expect(
      screen.getByRole('link', { name: 'Create account' })
    ).toHaveAttribute('href', '/sign-up')
    const footer = screen.getByRole('contentinfo')
    expect(
      footer.querySelector('a[href="https://github.com/QuantumNous/new-api"]')
    ).toHaveAccessibleName('New API')
    expect(footer).toHaveClass('kiln-footer')
    expect(screen.getByRole('contentinfo').parentElement).toHaveClass(
      'kiln-shell'
    )
    expect(
      screen.getByRole('heading', { level: 1 }).closest('.kiln-public-home')
    ).not.toBeNull()
  })

  test.each([
    { footer: 'default footer', footerHtml: '' },
    {
      footer: 'configured HTML footer',
      footerHtml: '<p>Custom kiln footer</p>',
    },
  ])(
    'the $footer contains the live site age as one quiet line outside the hero',
    (scenario) => {
      vi.useFakeTimers()
      vi.setSystemTime(new Date('2026-12-10T07:18:11'))
      state.siteStartedAt = new Date('2026-05-26T00:00:00').getTime() / 1000
      state.footerHtml = scenario.footerHtml
      render(<Home />)

      const timer = screen.getByRole('timer', { name: 'Site age' })
      const footer = screen.getByRole('contentinfo')
      expect(footer).toContainElement(timer)
      expect(footer).not.toHaveTextContent('Site age')
      expect(timer).toHaveTextContent(
        /^Since opening: 6 Months 14 Days · 07:18:11$/
      )
      expect(
        screen.getByRole('heading', { level: 1 }).closest('main')
      ).not.toContainElement(timer)
      expect(
        footer.querySelector('a[href="https://github.com/QuantumNous/new-api"]')
      ).toHaveAccessibleName('New API')
      if (scenario.footerHtml) {
        expect(screen.getByText('Custom kiln footer')).toBeVisible()
      }
    }
  )

  test.each([
    { footer: 'default footer', footerHtml: '' },
    {
      footer: 'configured HTML footer',
      footerHtml: '<p>Custom kiln footer</p>',
    },
  ])(
    'the $footer keeps the unavailable start message without inventing a timer',
    (scenario) => {
      state.siteStartedAt = 0
      state.footerHtml = scenario.footerHtml
      render(<Home />)

      const message = screen.getByText('Site start date unavailable')
      const footer = screen.getByRole('contentinfo')
      expect(message).toBeVisible()
      expect(footer).toContainElement(message)
      expect(footer).not.toHaveTextContent('Site age')
      expect(screen.queryByRole('timer')).not.toBeInTheDocument()
    }
  )

  test('signed-in visitors enter the existing dashboard', () => {
    state.authenticated = true
    render(<Home />)
    expect(screen.getByRole('link', { name: 'Enter console' })).toHaveAttribute(
      'href',
      '/dashboard'
    )
  })

  test.each([
    { content: '# Custom homepage', mode: 'markdown' },
    { content: '<h1>Custom homepage</h1>', mode: 'html' },
  ])('configured $mode content retains its renderer', (scenario) => {
    state.content = scenario.content
    render(<Home />)
    expect(screen.getByRole('article')).toHaveAttribute(
      'data-mode',
      scenario.mode
    )
    expect(screen.getByRole('article').closest('.kiln-public-home')).toBeNull()
    expect(screen.queryByRole('heading')).not.toBeInTheDocument()
  })

  test('configured URL retains the isolated iframe and user-activated navigation policy', () => {
    state.content = 'https://home.example.test'
    state.isUrl = true
    render(<Home />)
    const frame = screen.getByTitle('Custom Home Page')
    expect(frame).toHaveAttribute('src', state.content)
    expect(frame).toHaveAttribute(
      'sandbox',
      'allow-forms allow-popups allow-popups-to-escape-sandbox allow-scripts allow-top-navigation-by-user-activation'
    )
    expect(frame.closest('.kiln-public-home')).toBeNull()
    expect(screen.queryByRole('heading')).not.toBeInTheDocument()
  })

  test('an unfinished content request keeps the existing loading state', () => {
    state.isLoaded = false
    render(<Home />)
    expect(screen.getByText('Loading...')).toBeVisible()
    expect(screen.queryByRole('heading')).not.toBeInTheDocument()
  })
})

describe('site age', () => {
  test.each([
    ['en', en, 'Months'],
    ['zhCN', zhCN, '个月'],
    ['zhTW', zhTW, '個月'],
    ['fr', fr, 'Mois'],
    ['ja', ja, 'か月'],
    ['ru', ru, 'Месяцы'],
    ['vi', viLocale, 'Tháng'],
  ] as const)(
    'calendar age uses the generated %s month label and responds to language changes',
    async (language, resource, monthLabel) => {
      const languageInstance = createInstance()
      await languageInstance.init({
        lng: language,
        fallbackLng: 'en',
        nsSeparator: false,
        resources: { [language]: resource, en },
      })
      vi.useFakeTimers()
      vi.setSystemTime(new Date('2026-03-15T12:00:00'))
      render(
        <I18nextProvider i18n={languageInstance}>
          <SiteAge
            startedAt={new Date('2026-01-15T12:00:00').getTime() / 1000}
          />
        </I18nextProvider>
      )
      expect(screen.getByRole('timer')).toHaveTextContent(monthLabel)
      expect(screen.getByRole('timer')).toHaveTextContent('2')
      expect(screen.getByRole('timer')).toHaveTextContent('00:00:00')
      await act(async () => {
        await languageInstance.changeLanguage('en')
      })
      expect(screen.getByRole('timer')).toHaveTextContent('Months')
    }
  )

  test('generated Chinese site-age copy reads naturally without padded month or day counts', async () => {
    const languageInstance = createInstance()
    await languageInstance.init({
      lng: 'zhCN',
      fallbackLng: 'en',
      nsSeparator: false,
      resources: { zhCN, en },
      interpolation: { escapeValue: false },
    })
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-10T07:18:11'))
    render(
      <I18nextProvider i18n={languageInstance}>
        <SiteAge startedAt={new Date('2026-05-26T00:00:00').getTime() / 1000} />
      </I18nextProvider>
    )
    expect(screen.getByRole('timer')).toHaveTextContent(
      /^自开窑以来 6\s*个月 14\s*天 · 07:18:11$/
    )
  })

  test.each([
    {
      name: 'zero months and days',
      start: '2026-01-01T00:00:00',
      current: '2026-01-01T01:02:03',
      expected: /^Since opening: 0 Months 0 Days · 01:02:03$/,
    },
    {
      name: 'complete months and remaining days',
      start: '2026-05-26T10:00:00',
      current: '2026-12-09T16:25:25',
      expected: /^Since opening: 6 Months 13 Days · 06:25:25$/,
    },
    {
      name: 'a clamped month-end anniversary',
      start: '2026-01-31T12:00:00',
      current: '2026-03-01T13:02:03',
      expected: /^Since opening: 1 Months? 1 Days? · 01:02:03$/,
    },
  ])('natural site age with $name pads only the clock', (scenario) => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(scenario.current))
    render(<SiteAge startedAt={new Date(scenario.start).getTime() / 1000} />)
    expect(screen.getByRole('timer')).toHaveTextContent(scenario.expected)
  })

  test.each([
    ['2026-01-31T12:00:00', '2026-02-28T12:00:00', [1, 0, 0, 0, 0]],
    ['2024-01-31T12:00:00', '2024-02-29T12:00:00', [1, 0, 0, 0, 0]],
    ['2024-02-29T12:00:00', '2025-02-28T12:00:00', [12, 0, 0, 0, 0]],
    ['2026-01-31T12:00:00', '2026-02-28T11:59:59', [0, 27, 23, 59, 59]],
    ['2026-01-31T12:00:00', '2026-03-31T12:00:00', [2, 0, 0, 0, 0]],
    ['2026-05-26T10:00:00', '2026-12-09T16:25:25', [6, 13, 6, 25, 25]],
  ])(
    'calendar month age from %s to %s retains exact remaining time',
    (start, current, expected) => {
      expect(
        getSiteAgeParts(
          new Date(start).getTime() / 1000,
          new Date(current).getTime() / 1000
        )
      ).toEqual(expected)
    }
  )

  test('valid server timestamp ticks locally without changing its start date', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date((1_700_000_000 + 90_061) * 1000))
    render(<SiteAge startedAt={1_700_000_000} />)
    const timer = screen.getByRole('timer')
    expect(timer).toHaveTextContent(
      /^Since opening: 0 Months 1 Days? · 01:01:01$/
    )
    act(() => vi.advanceTimersByTime(2000))
    expect(timer).toHaveTextContent(
      /^Since opening: 0 Months 1 Days? · 01:01:03$/
    )
  })

  test('a creation timestamp received after initial loading starts the timer', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(1_700_000_000 * 1000))
    const view = render(<SiteAge startedAt={0} />)
    act(() => vi.advanceTimersByTime(10_000))

    view.rerender(<SiteAge startedAt={1_700_000_009} />)
    act(() => vi.advanceTimersByTime(1000))

    expect(screen.getByRole('timer')).toHaveTextContent(
      /^Since opening: 0 Months 0 Days · 00:00:02$/
    )
  })

  test.each([0, -1, Number.NaN, Number.POSITIVE_INFINITY, 9_999_999_999])(
    'invalid or future timestamp %s does not invent elapsed time',
    (startedAt) => {
      render(<SiteAge startedAt={startedAt} />)
      expect(screen.queryByRole('timer')).not.toBeInTheDocument()
      expect(screen.getByText('Site start date unavailable')).toBeVisible()
    }
  )
})

describe('homepage motion preferences', () => {
  test('touch animation follows reduced motion changes without enabling pointer effects', () => {
    let reduced = false
    let fine = false
    const listeners = new Map<string, () => void>()
    vi.stubGlobal('matchMedia', (query: string) => ({
      get matches() {
        return query.includes('prefers-reduced-motion') ? reduced : fine
      },
      addEventListener: (_event: string, listener: () => void) => {
        listeners.set(query, listener)
      },
      removeEventListener: vi.fn(),
    }))
    const hook = renderHook(() => useHomeMotion())
    expect(hook.result.current).toEqual({ animate: true, pointer: false })

    act(() => {
      reduced = true
      listeners.get('(prefers-reduced-motion: reduce)')?.()
    })
    expect(hook.result.current).toEqual({ animate: false, pointer: false })

    act(() => {
      reduced = false
      listeners.get('(prefers-reduced-motion: reduce)')?.()
    })
    expect(hook.result.current).toEqual({ animate: true, pointer: false })

    act(() => {
      fine = true
      listeners.get('(hover: hover) and (pointer: fine)')?.()
    })
    expect(hook.result.current).toEqual({ animate: true, pointer: true })
    act(() => {
      fine = false
      listeners.get('(hover: hover) and (pointer: fine)')?.()
    })
    expect(hook.result.current).toEqual({ animate: true, pointer: false })
  })

  test.each([true, false])(
    'WebGL available=%s warms interactively or retains the static fallback',
    (available) => {
      const frames = new Map<number, FrameRequestCallback>()
      let frameId = 0
      let now = 0
      vi.spyOn(performance, 'now').mockImplementation(() => now)
      vi.stubGlobal(
        'requestAnimationFrame',
        (callback: FrameRequestCallback) => {
          frames.set(++frameId, callback)
          return frameId
        }
      )
      vi.stubGlobal('cancelAnimationFrame', (id: number) => frames.delete(id))
      const gl = {
        createShader: () => ({}),
        shaderSource: vi.fn(),
        compileShader: vi.fn(),
        getShaderParameter: () => true,
        deleteShader: vi.fn(),
        createProgram: () => ({}),
        createBuffer: () => ({}),
        attachShader: vi.fn(),
        linkProgram: vi.fn(),
        getProgramParameter: () => true,
        useProgram: vi.fn(),
        bindBuffer: vi.fn(),
        bufferData: vi.fn(),
        getAttribLocation: () => 0,
        enableVertexAttribArray: vi.fn(),
        vertexAttribPointer: vi.fn(),
        getUniformLocation: () => ({}),
        uniform1f: vi.fn(),
        uniform2f: vi.fn(),
        uniform3f: vi.fn(),
        viewport: vi.fn(),
        isContextLost: () => false,
        drawArrays: vi.fn(),
        deleteBuffer: vi.fn(),
        deleteProgram: vi.fn(),
      }
      vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(
        available ? (gl as unknown as WebGLRenderingContext) : null
      )
      const observers: { callback: IntersectionObserverCallback }[] = []
      vi.stubGlobal(
        'IntersectionObserver',
        class {
          constructor(callback: IntersectionObserverCallback) {
            observers.push({ callback })
          }
          observe() {}
          disconnect() {}
        }
      )
      const hero = document.createElement('section')
      vi.spyOn(hero, 'getBoundingClientRect').mockReturnValue({
        x: 0,
        y: 0,
        left: 0,
        top: 0,
        width: 1000,
        height: 800,
        right: 1000,
        bottom: 800,
        toJSON: () => ({}),
      })
      const temperature = document.createElement('span')
      temperature.textContent = '1180'
      const gauge = document.createElement('span')
      const meter = document.createElement('div')
      meter.setAttribute('aria-valuenow', '1180')
      meter.append(gauge)
      const stateElement = document.createElement('div')
      stateElement.textContent = 'Kiln steady · READY'
      const view = render(
        <GlazeCanvas
          heroRef={{ current: hero }}
          pointer
          temperatureRef={{ current: temperature }}
          gaugeRef={{ current: gauge }}
          stateRef={{ current: stateElement }}
        />
      )
      if (!available) {
        expect(frames.size).toBe(0)
        expect(temperature).toHaveTextContent('1180')
        expect(stateElement).toHaveTextContent('Kiln steady · READY')
        view.unmount()
        return
      }
      const advanceFrame = () => {
        now += 100
        const callbacks = [...frames.values()]
        frames.clear()
        act(() => callbacks.forEach((callback) => callback(now)))
      }
      advanceFrame()
      expect(gl.drawArrays).toHaveBeenCalled()
      const stableTemperature = Number(temperature.textContent)
      const move = createEvent.pointerMove(hero)
      Object.defineProperties(move, {
        clientX: { value: 700 },
        clientY: { value: 450 },
        pointerType: { value: 'mouse' },
      })
      fireEvent(hero, move)
      advanceFrame()
      expect(Number(temperature.textContent)).toBeGreaterThan(stableTemperature)
      const click = createEvent.pointerDown(hero)
      Object.defineProperties(click, {
        clientX: { value: 700 },
        clientY: { value: 450 },
        pointerType: { value: 'mouse' },
      })
      fireEvent(hero, click)
      advanceFrame()
      expect(stateElement).toHaveTextContent('Kiln transformation · FORGING')
      expect(Number(meter.getAttribute('aria-valuenow'))).toBeGreaterThan(1250)
      act(() =>
        observers[0]?.callback(
          [{ isIntersecting: false } as IntersectionObserverEntry],
          {} as IntersectionObserver
        )
      )
      expect(frames.size).toBe(0)
      act(() =>
        observers[0]?.callback(
          [{ isIntersecting: true } as IntersectionObserverEntry],
          {} as IntersectionObserver
        )
      )
      const canvas = view.container.querySelector('canvas')
      expect(canvas).not.toBeNull()
      if (!canvas) throw new Error('Glaze canvas was not rendered')
      fireEvent(canvas, new Event('webglcontextlost'))
      expect(frames.size).toBe(0)
      expect(canvas).not.toHaveAttribute('data-ready')
      expect(temperature).toHaveTextContent('1180')
      expect(stateElement).toHaveTextContent('Kiln steady · READY')
      view.unmount()
      expect(temperature).toHaveTextContent('1180')
      expect(gauge.style.width).toBe('')
      expect(stateElement).toHaveTextContent('Kiln steady · READY')
      expect(gl.deleteBuffer).toHaveBeenCalled()
      expect(gl.deleteProgram).toHaveBeenCalled()
    }
  )

  test.each([
    { reduced: true, fine: true, animate: false, pointer: false },
    { reduced: true, fine: false, animate: false, pointer: false },
    { reduced: false, fine: false, animate: true, pointer: false },
    { reduced: false, fine: true, animate: true, pointer: true },
  ])('reduced=$reduced and fine=$fine gate visual effects', (scenario) => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: query.includes('prefers-reduced-motion')
        ? scenario.reduced
        : scenario.fine,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    }))
    const hook = renderHook(() => useHomeMotion())
    expect(hook.result.current).toEqual({
      animate: scenario.animate,
      pointer: scenario.pointer,
    })
  })
})
