import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import { Activity } from 'lucide-react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'
import { useAuthStore } from '@/stores/auth-store'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import type { QuotaDataItem } from '../../../types'
import { StatCard } from '../../ui/stat-card'
import { SummaryCards } from '../summary-cards'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

const originalAuth = useAuthStore.getState().auth
const completeCoverage: StatisticsCoverage = {
  complete: true,
  coverage: 'complete',
  historical_coverage: 'complete',
  live_coverage: 'complete',
  legacy_baseline_included: true,
  start_timestamp: 1,
  end_timestamp: 2,
}

type SiteSummary = {
  generated_at: number
  start_timestamp: number
  end_timestamp: number
  last_24h: { quota: number; token_used: number; count: number }
  historical: { quota: number; count: number }
  trend: QuotaDataItem[]
  recent_coverage: StatisticsCoverage
  historical_coverage: StatisticsCoverage
}

let client: QueryClient
let personalData: QuotaDataItem[]
let siteSummary: SiteSummary | null
let siteSummaryFailure: Error | null
let requestedSummary: { url: string; params?: unknown; signal?: unknown }[]

function mockDashboardApi() {
  vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
    if (url === '/api/data/self') {
      return {
        data: { success: true, data: personalData, coverage: completeCoverage },
      }
    }
    if (url === '/api/data/site-summary') {
      requestedSummary.push({
        url,
        params: config?.params,
        signal: config?.signal,
      })
      if (siteSummaryFailure) throw siteSummaryFailure
      const params = config?.params
      if (
        !params ||
        typeof params !== 'object' ||
        !('start_timestamp' in params) ||
        typeof params.start_timestamp !== 'number' ||
        !('end_timestamp' in params) ||
        typeof params.end_timestamp !== 'number'
      ) {
        throw new Error('Summary requests require numeric start/end timestamps')
      }
      return {
        data: {
          success: true,
          data: siteSummary
            ? {
                ...siteSummary,
                start_timestamp: params.start_timestamp,
                end_timestamp: params.end_timestamp,
              }
            : null,
        },
      }
    }
    if (url === '/api/status') {
      return { data: { success: true, data: { display_in_currency: true } } }
    }
    return { data: { success: true, data: { models: [] } } }
  })
}

function renderCards() {
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <SummaryCards />
      </QueryClientProvider>
    </I18nextProvider>
  )
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  personalData = [
    { created_at: 1_700_000_000, quota: 250_000, token_used: 200, count: 2 },
  ]
  siteSummaryFailure = null
  requestedSummary = []
  siteSummary = {
    generated_at: 1_700_086_400,
    start_timestamp: 1,
    end_timestamp: 2,
    last_24h: {
      quota: 1_000_000,
      token_used: 800,
      count: 20,
    },
    historical: {
      quota: 500_000,
      count: 20,
    },
    trend: [
      { created_at: 1_700_000_000, quota: 400_000, token_used: 300, count: 10 },
    ],
    recent_coverage: completeCoverage,
    historical_coverage: completeCoverage,
  }
  useSystemConfigStore.setState((state) => ({
    ...state,
    config: {
      ...state.config,
      currency: { ...DEFAULT_CURRENCY_CONFIG },
    },
  }))
  useAuthStore.getState().auth.setUser({
    id: 7,
    username: 'overview-user',
    role: ROLE.SUPER_ADMIN,
    used_quota: 100_000,
    request_count: 4,
  })
  mockDashboardApi()
})

afterEach(async () => {
  cleanup()
  client.clear()
  useAuthStore.setState({ auth: originalAuth })
  useSystemConfigStore.setState(useSystemConfigStore.getInitialState(), true)
  vi.restoreAllMocks()
  await i18n.changeLanguage('en')
})

test('administrator summary keeps personal values primary and adds site totals, shares and a dual-series trend', async () => {
  const summary = renderCards()
  await screen.findByText('$2 · 25% share')
  const usage = within(screen.getByRole('article', { name: 'Last 24h usage' }))
  const tokens = within(
    screen.getByRole('article', { name: 'Last 24h tokens' })
  )
  const historical = within(
    screen.getByRole('article', { name: 'Historical Usage' })
  )
  const requests = within(
    screen.getByRole('article', { name: 'Request Count' })
  )

  expect(usage.getByText('$0.5')).toBeVisible()
  expect(usage.getByText('Last 24h usage')).toBeVisible()
  expect(usage.getByText('Site-wide')).toBeVisible()
  expect(usage.getByText('$2 · 25% share')).toBeVisible()
  expect(tokens.getByText('200')).toBeVisible()
  expect(tokens.getByText('800 · 25% share')).toBeVisible()
  expect(historical.getByText('$0.2')).toBeVisible()
  expect(historical.getByText('$1 · 20% share')).toBeVisible()
  expect(requests.getByText('4')).toBeVisible()
  expect(requests.getByText('20 · 20% share')).toBeVisible()
  for (const title of [
    'Last 24h usage',
    'Last 24h tokens',
    'Historical Usage',
    'Request Count',
  ]) {
    const curve = screen
      .getByRole('article', { name: title })
      .querySelector('[data-slot="stat-card-sparkline"]')
    expect(curve?.querySelectorAll('path[stroke]')).toHaveLength(2)
  }

  const selfRequest = vi
    .mocked(api.get)
    .mock.calls.find(([url]) => url === '/api/data/self')
  const siteRequest = vi
    .mocked(api.get)
    .mock.calls.find(([url]) => url === '/api/data/site-summary')
  expect(selfRequest?.[1]?.params).toMatchObject({ default_time: 'hour' })
  expect(siteRequest?.[0]).toBe('/api/data/site-summary')
  expect(siteRequest?.[1]?.params).toEqual(
    expect.objectContaining({
      start_timestamp: expect.any(Number),
      end_timestamp: expect.any(Number),
    })
  )
  expect(selfRequest?.[1]?.params).toEqual(
    expect.objectContaining(siteRequest?.[1]?.params)
  )
  expect(siteRequest?.[1]?.signal).toBeInstanceOf(AbortSignal)
  expect(requestedSummary).toHaveLength(1)
  summary.unmount()
})

test('site totals never load or render for an ordinary user', async () => {
  useAuthStore.getState().auth.setUser({
    id: 8,
    username: 'ordinary-user',
    role: ROLE.USER,
    used_quota: 100_000,
    request_count: 4,
  })
  renderCards()

  expect(await screen.findByText('Historical Usage')).toBeVisible()
  expect(screen.getAllByRole('article')).toHaveLength(4)
  expect(screen.queryByText('Site-wide')).not.toBeInTheDocument()
  expect(screen.queryByText(/share/)).not.toBeInTheDocument()
  expect(requestedSummary).toEqual([])
})

test('zero site totals render a zero share without non-finite values', async () => {
  if (!siteSummary) throw new Error('Missing site fixture')
  siteSummary.last_24h = { quota: 0, token_used: 0, count: 0 }
  siteSummary.historical = { quota: 0, count: 0 }
  siteSummary.trend = []
  renderCards()

  await screen.findAllByText('$0 · 0% share')
  expect(
    within(screen.getByRole('article', { name: 'Last 24h usage' })).getByText(
      '$0 · 0% share'
    )
  ).toBeVisible()
  expect(screen.queryByText(/NaN|Infinity/)).not.toBeInTheDocument()
})

test('partial site coverage labels observed totals and suppresses an unsupported percentage', async () => {
  if (!siteSummary) throw new Error('Missing site fixture')
  siteSummary.recent_coverage = {
    ...completeCoverage,
    complete: false,
    coverage: 'partial',
  }
  siteSummary.historical_coverage = {
    ...completeCoverage,
    complete: false,
    coverage: 'partial',
  }
  renderCards()

  const labels = await screen.findAllByText('Site-wide (observed)')
  expect(labels).toHaveLength(4)
  const usage = within(screen.getByRole('article', { name: 'Last 24h usage' }))
  expect(usage.getByText('$2')).toBeVisible()
  expect(usage.queryByText(/share/)).not.toBeInTheDocument()
  expect(
    within(screen.getByRole('article', { name: 'Historical Usage' })).getByText(
      '$0.2'
    )
  ).toBeVisible()
})

test.each([
  { complete: false, observed: false, expectedCurves: 1 },
  { complete: true, observed: false, expectedCurves: 2 },
  { complete: false, observed: true, expectedCurves: 2 },
])(
  'site trend availability uses its own coverage (complete: $complete, observed: $observed)',
  async ({ complete, observed, expectedCurves }) => {
    if (!siteSummary) throw new Error('Missing site fixture')
    siteSummary.recent_coverage = {
      ...completeCoverage,
      complete,
      coverage: complete ? 'complete' : 'partial',
    }
    if (!observed) siteSummary.trend = []
    renderCards()

    await screen.findByText(complete ? '$2 · 25% share' : '$2')
    for (const title of [
      'Last 24h usage',
      'Last 24h tokens',
      'Historical Usage',
      'Request Count',
    ]) {
      const card = screen.getByRole('article', { name: title })
      const trend = card.querySelector('[data-slot="stat-card-sparkline"]')
      expect(trend?.querySelectorAll('path[stroke]')).toHaveLength(
        expectedCurves
      )
      if (expectedCurves === 1) {
        expect(trend?.parentElement).toHaveClass('hidden', 'sm:block')
      } else {
        expect(trend?.parentElement).not.toHaveClass('hidden')
      }
    }
    expect(
      within(screen.getByRole('article', { name: 'Last 24h usage' })).getByText(
        '$0.5'
      )
    ).toBeVisible()
  }
)

test('a role or account change hides cached site totals and a late site response cannot restore them', async () => {
  let resolveSummary: (response: unknown) => void = () => {}
  let signal: unknown
  vi.mocked(api.get).mockImplementation((url, config) => {
    if (url === '/api/data/site-summary') {
      signal = config?.signal
      return new Promise((resolve) => {
        resolveSummary = resolve
      })
    }
    if (url === '/api/data/self') {
      return Promise.resolve({
        data: { success: true, data: personalData, coverage: completeCoverage },
      })
    }
    return Promise.resolve({
      data: { success: true, data: { display_in_currency: true } },
    })
  })
  renderCards()
  await waitFor(() => expect(signal).toBeInstanceOf(AbortSignal))
  act(() => {
    useAuthStore
      .getState()
      .auth.setUser({ id: 8, username: 'ordinary', role: ROLE.USER })
  })
  expect((signal as AbortSignal).aborted).toBe(true)
  await act(async () => {
    resolveSummary({ data: { success: true, data: siteSummary } })
  })
  expect(screen.queryByText('Site-wide')).not.toBeInTheDocument()
  expect(screen.queryByText(/share/)).not.toBeInTheDocument()
})

test('dual sparkline independently scales a much larger comparison while details remain secondary', () => {
  const cardProps = {
    title: 'Requests',
    value: '3',
    description: 'Observed requests',
    icon: Activity,
    sparkline: [1, 3, 2],
    comparisonSparkline: [1_000_000, 2_000_000, 3_000_000],
    sparklineVariant: 'line' as const,
    compactMobile: true,
    details: [
      {
        label: 'Site-wide',
        value: '3000000 · 0.1% share',
        tone: 'muted' as const,
      },
    ],
  }
  render(<StatCard {...cardProps} />)
  const card = screen.getByRole('article', { name: 'Requests' })
  const detail = within(card).getByText('3000000 · 0.1% share')
  expect(detail).toHaveClass('text-muted-foreground')
  const curves = card.querySelectorAll(
    '[data-slot="stat-card-sparkline"] path[stroke]'
  )
  expect(curves).toHaveLength(2)
  expect(curves[1]).toHaveAttribute('d', 'M 0 33 L 80 3 L 160 18')
  expect(curves[0]).toHaveAttribute('stroke-width', '1.25')
  expect(curves[1]).toHaveAttribute('stroke-width', '2.25')
  expect(
    card.querySelector('[data-slot="stat-card-sparkline"]')?.parentElement
  ).not.toHaveClass('hidden')
  expect(card.querySelector('[data-slot="stat-card-details"]')).not.toHaveClass(
    'hidden'
  )
})

test('a personal-only compact card retains its mobile sparkline fallback', () => {
  render(
    <StatCard
      title='Requests'
      value='3'
      description='Observed requests'
      icon={Activity}
      sparkline={[1, 3, 2]}
      sparklineVariant='line'
      compactMobile
    />
  )
  const card = screen.getByRole('article', { name: 'Requests' })
  const trend = card.querySelector('[data-slot="stat-card-sparkline"]')
  expect(trend?.parentElement).toHaveClass('hidden', 'sm:block')
  expect(trend?.querySelectorAll('path[stroke]')).toHaveLength(1)
})

test('long site comparisons wrap without hiding the total or personal share', () => {
  const comparison = '9,876,543,210,987.65 · 12.34% share'
  render(
    <StatCard
      title='Requests'
      value='3'
      valueLabel='Personal'
      description='Observed requests'
      icon={Activity}
      details={[
        { label: 'Site-wide (observed)', value: comparison, tone: 'muted' },
      ]}
      compactMobile
    />
  )
  const card = screen.getByRole('article', { name: 'Requests' })
  const label = within(card).getByText('Site-wide (observed)')
  const detail = within(card).getByText(comparison)
  expect(label).not.toHaveClass('truncate')
  expect(detail).not.toHaveClass('truncate')
  expect(detail).toHaveClass('break-words', 'text-muted-foreground')
  expect(within(card).getByText('Personal')).toBeVisible()
  expect(within(card).getByText('3')).toBeVisible()
})

test.each([
  ['zhCN', '25%'],
  ['zhTW', '25%'],
  ['fr', '25%'],
  ['ru', '25%'],
  ['ja', '25%'],
  ['vi', '25%'],
  ['invalid_locale', '25%'],
])(
  'summary number formatting uses a valid Intl locale for %s and responds to language changes',
  async (language, share) => {
    if (language !== 'invalid_locale') {
      i18n.addResourceBundle(language, 'translation', { Personal: 'Personal' })
    }
    renderCards()
    await screen.findByText('$2 · 25% share')
    await act(async () => {
      await i18n.changeLanguage(language)
    })
    const usage = within(
      screen.getByRole('article', { name: 'Last 24h usage' })
    )
    expect(usage.getByText(new RegExp(`${share} share$`))).toBeVisible()
    expect(screen.queryByText(/NaN|Infinity/)).not.toBeInTheDocument()
  }
)

test('a failed site summary keeps personal cards and never renders fabricated site totals', async () => {
  siteSummaryFailure = new Error('Site summary unavailable')
  renderCards()

  expect(await screen.findByText('Last 24h usage')).toBeVisible()
  await waitFor(() => expect(requestedSummary).toHaveLength(1))
  expect(
    await within(
      screen.getByRole('article', { name: 'Last 24h usage' })
    ).findByText('$0.5')
  ).toBeVisible()
  expect(screen.queryByText('Site-wide')).not.toBeInTheDocument()
  expect(requestedSummary).toHaveLength(1)
})
