import { act, render, renderHook, screen } from '@testing-library/react'
import type { AnchorHTMLAttributes, ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { Home } from '..'
import { SiteAge } from '../components/site-age'
import { useHomeMotion } from '../hooks/use-home-motion'

const state = vi.hoisted(() => ({
  content: '',
  isLoaded: true,
  isUrl: false,
  authenticated: false,
  siteStartedAt: 1_700_000_000,
}))

vi.mock('@tanstack/react-router', () => ({
  Link: (props: AnchorHTMLAttributes<HTMLAnchorElement> & { to: string }) => {
    const { to, ...rest } = props
    return <a {...rest} href={to} />
  },
}))
vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: ReactNode }) => <>{props.children}</>,
}))
vi.mock('@/components/layout/components/footer', () => ({
  Footer: () => <footer>New API · QuantumNous</footer>,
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
  useSystemConfig: () => ({ siteStartedAt: state.siteStartedAt }),
}))
vi.mock('../hooks', () => ({
  useHomePageContent: () => ({
    content: state.content,
    isLoaded: state.isLoaded,
    isUrl: state.isUrl,
  }),
}))

beforeEach(() => {
  Object.assign(state, {
    content: '',
    isLoaded: true,
    isUrl: false,
    authenticated: false,
    siteStartedAt: 1_700_000_000,
  })
})

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

describe('kiln homepage', () => {
  test('default homepage replaces the old hero and retains console, pricing, docs and registration access', () => {
    render(<Home />)
    expect(screen.getByRole('heading', { level: 1 })).toHaveTextContent(
      'Computation is the fire.'
    )
    expect(
      screen.queryByText('Unified API Gateway for')
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Cherry Studio')).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Enter console' })).toHaveAttribute(
      'href',
      '/sign-in'
    )
    expect(screen.getByRole('link', { name: 'View Pricing' })).toHaveAttribute(
      'href',
      '/pricing'
    )
    expect(screen.getByRole('link', { name: 'Docs' })).toHaveAttribute(
      'href',
      'https://docs.example.test'
    )
    expect(
      screen.getByRole('link', { name: 'Create account' })
    ).toHaveAttribute('href', '/sign-up')
    expect(screen.getByRole('contentinfo')).toHaveTextContent('QuantumNous')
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
  test('valid server timestamp ticks locally without changing its start date', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date((1_700_000_000 + 90_061) * 1000))
    render(<SiteAge startedAt={1_700_000_000} />)
    const timer = screen.getByRole('timer')
    expect(timer).toHaveTextContent(
      /01.*Days.*01.*Hours.*01.*Minutes.*01.*Seconds/
    )
    act(() => vi.advanceTimersByTime(2000))
    expect(timer).toHaveTextContent(
      /01.*Days.*01.*Hours.*01.*Minutes.*03.*Seconds/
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
      /00.*Days.*00.*Hours.*00.*Minutes.*02.*Seconds/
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
  test.each([
    { reduced: true, fine: true, animate: false, pointer: false },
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
