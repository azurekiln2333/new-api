import {
  act,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import i18next, { createInstance } from 'i18next'
import { createRef, type AnchorHTMLAttributes, type ReactNode } from 'react'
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
import KilnEffects from '../components/kiln-effects'
import { SiteAge } from '../components/site-age'
import { useHomeMotion } from '../hooks/use-home-motion'
import { useHomePageContent } from '../hooks/use-home-page-content'
import { getSiteAgeParts } from '../lib/site-age'

const state = vi.hoisted(() => ({
  content: '',
  contentRequest: null as Promise<string> | null,
  contentApiResponse: null as Promise<{
    success: boolean
    data?: string
  }> | null,
  contentLoaded: true,
  isUrl: false,
  authenticated: false,
  checking: false,
  siteStartedAt: 1_700_000_000,
  footerHtml: '',
  systemName: 'Kiln Test Site',
  legalLinks: false,
}))

vi.mock('../api', () => ({
  getHomePageContent: () =>
    state.contentApiResponse ?? Promise.resolve({ success: true, data: '' }),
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
    auth: {
      user: state.authenticated ? { id: 1 } : null,
      bootstrapState: state.checking ? 'checking' : 'complete',
    },
  }),
}))
vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    status: {
      docs_link: 'https://docs.example.test',
      user_agreement_enabled: state.legalLinks,
      privacy_policy_enabled: state.legalLinks,
    },
  }),
}))
vi.mock('@/hooks/use-system-config', () => ({
  useSystemConfig: () => ({
    siteStartedAt: state.siteStartedAt,
    footerHtml: state.footerHtml,
    systemName: state.systemName,
    demoSiteEnabled: false,
  }),
}))
vi.mock('../hooks', async () => {
  const React = await import('react')
  return {
    useHomePageContent: () => {
      const [content, setContent] = React.useState(state.content)
      const [isLoaded, setIsLoaded] = React.useState(state.contentLoaded)
      React.useEffect(() => {
        let mounted = true
        if (state.contentRequest) {
          void state.contentRequest.then((nextContent) => {
            if (mounted) {
              setContent(nextContent)
              setIsLoaded(true)
            }
          })
        }
        return () => {
          mounted = false
        }
      }, [])
      return { content, isLoaded, isUrl: state.isUrl }
    },
  }
})

beforeEach(async () => {
  Object.assign(state, {
    content: '',
    contentRequest: null,
    contentApiResponse: null,
    contentLoaded: true,
    isUrl: false,
    authenticated: false,
    checking: false,
    siteStartedAt: 1_700_000_000,
    footerHtml: '',
    systemName: 'Kiln Test Site',
    legalLinks: false,
  })
  localStorage.clear()
  await i18next.init({
    lng: 'en',
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { en },
    interpolation: { escapeValue: false },
  })
})

afterEach(() => {
  delete document.documentElement.dataset.customHomePage
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

describe('kiln homepage', () => {
  test('configured homepage does not flash the default hero before its content arrives', async () => {
    let resolveContent!: (content: string) => void
    state.contentLoaded = false
    state.contentRequest = new Promise((resolve) => {
      resolveContent = resolve
    })
    document.documentElement.dataset.customHomePage = 'true'

    render(<Home />)

    expect(screen.getByText('Loading...')).toBeVisible()
    expect(screen.queryByRole('heading', { level: 1 })).not.toBeInTheDocument()
    expect(
      screen.queryByRole('link', { name: 'Enter console' })
    ).not.toBeInTheDocument()

    await act(async () => resolveContent('<h1>Configured homepage</h1>'))

    expect(
      await screen.findByText('<h1>Configured homepage</h1>')
    ).toBeVisible()
    expect(screen.queryByText('Loading...')).not.toBeInTheDocument()
  })

  test.each(['true', 'false', '__CUSTOM_HOME_PAGE__'])(
    'never mounts an obsolete iframe while customHomePage is %s and content is pending',
    (configured) => {
      state.contentLoaded = false
      state.content = 'https://old.example.test/'
      state.isUrl = true
      document.documentElement.dataset.customHomePage = configured

      render(<Home />)

      expect(screen.queryByTitle('Custom Home Page')).not.toBeInTheDocument()
      if (configured !== 'false') {
        expect(screen.getByText('Loading...')).toBeVisible()
      } else {
        expect(screen.getByRole('heading', { level: 1 })).toBeVisible()
      }
    }
  )

  test('an API failure cannot restore a cleared custom homepage', async () => {
    document.documentElement.dataset.customHomePage = 'false'
    localStorage.setItem('home_page_content', 'https://old.example.test/')
    state.contentApiResponse = Promise.reject(new Error('offline'))

    const { result } = renderHook(() => useHomePageContent())
    await waitFor(() => expect(result.current.isLoaded).toBe(true))
    expect(result.current.content).toBe('')
    expect(result.current.isUrl).toBe(false)
  })

  test('the hook clears cached custom content when the API returns empty', async () => {
    let resolveResponse!: (response: {
      success: boolean
      data?: string
    }) => void
    state.contentApiResponse = new Promise((resolve) => {
      resolveResponse = resolve
    })
    localStorage.setItem('home_page_content', '<p>Cached home</p>')

    const { result } = renderHook(() => useHomePageContent())

    expect(result.current.content).toBe('<p>Cached home</p>')
    await act(async () => resolveResponse({ success: true, data: '' }))

    expect(result.current.content).toBe('')
    expect(localStorage.getItem('home_page_content')).toBeNull()
  })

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

  test('renders its fonts from the bundled stylesheet without external font requests', () => {
    render(<Home />)

    const markup = document.body.innerHTML
    expect(markup).not.toContain('fonts.googleapis.com')
    expect(markup).not.toContain('fonts.gstatic.com')
    expect(
      document.head.querySelector('link[href*="fonts.googleapis.com"]')
    ).toBeNull()
    expect(
      document.head.querySelector('link[href*="fonts.gstatic.com"]')
    ).toBeNull()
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

  test('the homepage groups site copyright, legal links and protected attribution beside the site age', () => {
    state.systemName = 'AzureKilnAPI'
    state.legalLinks = true
    render(<Home />)

    const footer = screen.getByRole('contentinfo')
    const attribution = screen.getByRole('link', { name: 'New API' })
    const copyright = attribution.closest('[data-slot="footer-copyright"]')
    expect(copyright).not.toBeNull()
    expect(copyright).toHaveTextContent('AzureKilnAPI. All rights reserved.')
    expect(copyright).toHaveTextContent(
      'New API. All rights reserved. Designed and developed by the project contributors.'
    )
    expect(copyright).toContainElement(
      screen.getByRole('link', { name: 'User Agreement' })
    )
    expect(copyright).toContainElement(
      screen.getByRole('link', { name: 'Privacy Policy' })
    )
    const timer = screen.getByRole('timer', { name: 'Site age' })
    expect(footer).toContainElement(timer)
    expect(copyright).not.toContainElement(timer)
    expect(copyright?.parentElement).toContainElement(timer)
  })

  test('keeps the console link stable while a returning session resolves', () => {
    state.checking = true
    const view = render(<Home />)
    const consoleLink = screen.getByRole('link', { name: 'Enter console' })
    expect(consoleLink).toHaveAttribute('href', '/dashboard')
    expect(screen.queryByText('Create account')).not.toBeInTheDocument()

    state.checking = false
    state.authenticated = true
    view.rerender(<Home />)
    expect(consoleLink).toHaveAttribute('href', '/dashboard')
    expect(screen.queryByText('Create account')).not.toBeInTheDocument()

    state.authenticated = false
    view.rerender(<Home />)
    expect(consoleLink).toHaveAttribute('href', '/sign-in')
    expect(
      screen.getByRole('link', { name: 'Create account' })
    ).toHaveAttribute('href', '/sign-up')
  })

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

  test('a pending custom-content request keeps the default homepage actionable and replaces it when resolved', async () => {
    document.documentElement.dataset.customHomePage = 'false'
    state.contentLoaded = false
    let resolveContent!: (content: string) => void
    state.contentRequest = new Promise((resolve) => {
      resolveContent = resolve
    })
    render(<Home />)
    expect(screen.getByRole('heading', { level: 1 })).toBeVisible()
    expect(screen.getByRole('link', { name: 'Enter console' })).toBeVisible()
    await act(async () => resolveContent('Custom home content'))
    expect(await screen.findByText('Custom home content')).toBeVisible()
    expect(screen.queryByRole('heading', { level: 1 })).not.toBeInTheDocument()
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

function renderKilnEffects(pointer = true, available = true) {
  const frames = new Map<number, FrameRequestCallback>()
  let frameId = 0
  let now = 0
  vi.spyOn(performance, 'now').mockImplementation(() => now)
  vi.stubGlobal('requestAnimationFrame', (callback: FrameRequestCallback) => {
    frames.set(++frameId, callback)
    return frameId
  })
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
  const getContext = vi
    .spyOn(HTMLCanvasElement.prototype, 'getContext')
    .mockReturnValue(
      available ? (gl as unknown as WebGLRenderingContext) : null
    )
  const intersections: IntersectionObserverCallback[] = []
  const resizes: ResizeObserverCallback[] = []
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      constructor(callback: IntersectionObserverCallback) {
        intersections.push(callback)
      }
      observe() {}
      disconnect() {}
    }
  )
  vi.stubGlobal(
    'ResizeObserver',
    class {
      constructor(callback: ResizeObserverCallback) {
        resizes.push(callback)
      }
      observe() {}
      disconnect() {}
    }
  )
  const heroRef = createRef<HTMLElement>()
  const temperatureRef = createRef<HTMLSpanElement>()
  const gaugeRef = createRef<HTMLSpanElement>()
  const stateRef = createRef<HTMLDivElement>()
  const view = render(
    <section ref={heroRef}>
      <span ref={temperatureRef}>1180</span>
      <div role='meter' aria-label='Kiln temperature' aria-valuenow={1180}>
        <span ref={gaugeRef} />
      </div>
      <div ref={stateRef}>Kiln steady · READY</div>
      <a href='/pricing'>View models</a>
      <button type='button'>Action</button>
      <KilnEffects
        heroRef={heroRef}
        pointer={pointer}
        temperatureRef={temperatureRef}
        gaugeRef={gaugeRef}
        stateRef={stateRef}
      />
    </section>
  )
  const hero = heroRef.current
  const canvas = view.container.querySelector('canvas')
  if (!hero || !canvas) throw new Error('Kiln fixture was not rendered')
  let height = 740
  Object.defineProperties(canvas, {
    clientWidth: { get: () => 375 },
    clientHeight: { get: () => height },
  })
  vi.spyOn(hero, 'getBoundingClientRect').mockReturnValue(
    new DOMRect(0, 0, 375, 740)
  )
  const resize = (nextHeight = height) => {
    height = nextHeight
    act(() => resizes[0]?.([], {} as ResizeObserver))
  }
  return {
    ...view,
    hero,
    canvas,
    temperature: temperatureRef.current,
    gauge: gaugeRef.current,
    stateElement: stateRef.current,
    meter: screen.getByRole('meter', { name: 'Kiln temperature' }),
    glow: () => view.container.querySelector('.kiln-click-glow'),
    gl,
    getContext,
    frames,
    resize,
    advanceFrame(delta = 100) {
      now += delta
      const callbacks = [...frames.values()]
      frames.clear()
      act(() => callbacks.forEach((callback) => callback(now)))
    },
    setVisible(isIntersecting: boolean) {
      act(() =>
        intersections[0]?.(
          [{ isIntersecting } as IntersectionObserverEntry],
          {} as IntersectionObserver
        )
      )
    },
  }
}

function fireKilnPointer(
  target: Element,
  type: string,
  options: PointerEventInit = {}
) {
  const event = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    clientX: 200,
    clientY: 150,
    ...options,
  })
  Object.defineProperties(event, {
    pointerType: { value: options.pointerType ?? 'mouse' },
    pointerId: { value: options.pointerId ?? 1 },
    isPrimary: { value: options.isPrimary ?? true },
  })
  fireEvent(target, event)
  return event
}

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
      const fixture = renderKilnEffects(true, available)
      if (!available) {
        expect(fixture.frames.size).toBe(0)
        expect(fixture.temperature).toHaveTextContent('1180')
        expect(fixture.stateElement).toHaveTextContent('Kiln steady · READY')
        fixture.unmount()
        return
      }
      fixture.advanceFrame()
      expect(fixture.gl.drawArrays).toHaveBeenCalled()
      const stableTemperature = Number(fixture.temperature?.textContent)
      fireKilnPointer(fixture.hero, 'pointermove')
      fixture.advanceFrame()
      expect(Number(fixture.temperature?.textContent)).toBeGreaterThan(
        stableTemperature
      )
      fireKilnPointer(fixture.hero, 'pointerdown')
      fixture.advanceFrame()
      expect(fixture.stateElement).toHaveTextContent(
        'Kiln transformation · FORGING'
      )
      expect(
        Number(fixture.meter.getAttribute('aria-valuenow'))
      ).toBeGreaterThan(1250)
      fixture.setVisible(false)
      expect(fixture.frames.size).toBe(0)
      fixture.setVisible(true)
      fireEvent(fixture.canvas, new Event('webglcontextlost'))
      expect(fixture.frames.size).toBe(0)
      expect(fixture.canvas).not.toHaveAttribute('data-ready')
      expect(fixture.temperature).toHaveTextContent('1180')
      expect(fixture.stateElement).toHaveTextContent('Kiln steady · READY')
      fixture.unmount()
      expect(fixture.gauge?.style.width).toBe('')
      expect(fixture.gl.deleteBuffer).toHaveBeenCalled()
      expect(fixture.gl.deleteProgram).toHaveBeenCalled()
    }
  )

  test.each([
    { pointerType: 'touch', fine: false },
    { pointerType: 'pen', fine: false },
    { pointerType: 'touch', fine: true },
    { pointerType: 'pen', fine: true },
  ])(
    '$pointerType taps within 10px ignite the glaze and glow with fine=$fine without blocking native input',
    (scenario) => {
      const fixture = renderKilnEffects(scenario.fine)
      const options = { pointerType: scenario.pointerType }
      const down = fireKilnPointer(fixture.hero, 'pointerdown', options)
      fixture.advanceFrame()
      expect(fixture.glow()).not.toHaveAttribute('data-active', 'true')
      expect(Number(fixture.meter.getAttribute('aria-valuenow'))).toBeLessThan(
        1250
      )
      const up = fireKilnPointer(fixture.hero, 'pointerup', {
        ...options,
        clientX: 206,
        clientY: 158,
      })
      fixture.advanceFrame()
      expect(down.defaultPrevented).toBe(false)
      expect(up.defaultPrevented).toBe(false)
      expect(fixture.glow()).toHaveAttribute('data-active', 'true')
      expect(fixture.glow()?.closest('.kiln-cursor')).toBeNull()
      expect(fixture.stateElement).toHaveTextContent(
        'Kiln transformation · FORGING'
      )
      expect(
        Number(fixture.meter.getAttribute('aria-valuenow'))
      ).toBeGreaterThan(1250)
      if (!scenario.fine) {
        expect(fixture.container.querySelector('.kiln-cursor')).toBeNull()
      }
    }
  )

  test.each([
    'scroll',
    'pen drag',
    'cancel',
    'link',
    'button',
    'secondary touch',
    'long press',
  ])('%s never ignites or blocks a native gesture', (gesture) => {
    const fixture = renderKilnEffects(false)
    let target: Element = fixture.hero
    if (gesture === 'link') {
      target = screen.getByRole('link', { name: 'View models' })
    }
    if (gesture === 'button') {
      target = screen.getByRole('button', { name: 'Action' })
    }
    const options = {
      pointerType: gesture === 'pen drag' ? 'pen' : 'touch',
      isPrimary: gesture !== 'secondary touch',
    }
    const down = fireKilnPointer(target, 'pointerdown', options)
    let moved: MouseEvent | undefined
    if (gesture === 'scroll' || gesture === 'pen drag') {
      moved = fireKilnPointer(target, 'pointermove', {
        ...options,
        clientY: 139,
      })
      // Moving back must not turn a scroll/drag into a tap.
      fireKilnPointer(target, 'pointermove', options)
    }
    if (gesture === 'cancel') fireKilnPointer(target, 'pointercancel', options)
    if (gesture === 'long press') fixture.advanceFrame(501)
    const up = fireKilnPointer(target, 'pointerup', options)
    fixture.advanceFrame()
    expect(down.defaultPrevented).toBe(false)
    expect(moved?.defaultPrevented ?? false).toBe(false)
    expect(up.defaultPrevented).toBe(false)
    expect(fixture.glow()).not.toHaveAttribute('data-active', 'true')
    expect(Number(fixture.meter.getAttribute('aria-valuenow'))).toBeLessThan(
      1250
    )
  })

  test('canvas preserves its painted frame across unchanged resizes and synchronously repaints changed dimensions', () => {
    const fixture = renderKilnEffects(false)
    expect(fixture.getContext).toHaveBeenCalledWith(
      'webgl',
      expect.objectContaining({ preserveDrawingBuffer: true })
    )
    // A ready canvas has a frame before the throttled animation callback.
    expect(fixture.gl.drawArrays).toHaveBeenCalled()
    fixture.resize()
    fixture.advanceFrame()
    const width = vi.spyOn(fixture.canvas, 'width', 'set')
    const height = vi.spyOn(fixture.canvas, 'height', 'set')
    fixture.resize()
    expect(width).not.toHaveBeenCalled()
    expect(height).not.toHaveBeenCalled()
    const degrees = fixture.meter.getAttribute('aria-valuenow')
    fixture.gl.drawArrays.mockClear()
    fixture.resize(840)
    expect(width.mock.calls.length + height.mock.calls.length).toBeGreaterThan(
      0
    )
    expect(fixture.gl.drawArrays).toHaveBeenCalledTimes(1)
    expect(fixture.meter).toHaveAttribute('aria-valuenow', degrees)
    expect(fixture.canvas).toHaveAttribute('data-ready', 'true')
  })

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
