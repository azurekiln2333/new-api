/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  createMemoryHistory,
  createRootRoute,
  createRoute,
  createRouter,
  RouterProvider,
} from '@tanstack/react-router'
import {
  act,
  cleanup,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { formatLogQuota } from '@/lib/format'
import { ROLE } from '@/lib/roles'
import type { StatisticsCoverage } from '@/lib/statistics-coverage-types'
import { useAuthStore } from '@/stores/auth-store'

import type {
  AdminLogUserScope,
  GetLogStatsResponse,
  LogRatePoint,
  LogStatistics,
} from '../../types'
import { CommonLogsStats } from '../common-logs-stats'
import { UsageLogsProvider } from '../usage-logs-provider'

const queryClients = new Set<QueryClient>()

async function renderStats(
  stat: Partial<LogStatistics>,
  options: {
    mobile?: boolean
    pending?: boolean
    coverage?: StatisticsCoverage
    initialEntry?: string
    role?: number
    scope?: AdminLogUserScope
    failOnce?: boolean
    rates?: LogRatePoint[]
    bucketSeconds?: number
  } = {}
) {
  useAuthStore
    .getState()
    .auth.setUser(
      options.role === undefined
        ? null
        : { id: 17, username: 'admin', role: options.role }
    )
  if (options.mobile) {
    const matchMedia = window.matchMedia
    vi.spyOn(window, 'matchMedia').mockImplementation((query) => ({
      ...matchMedia(query),
      matches: query === '(max-width: 640px)' || matchMedia(query).matches,
    }))
  }
  const getBoundingClientRect = HTMLElement.prototype.getBoundingClientRect
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(
    function (this: HTMLElement) {
      // jsdom has no layout; supply only the chart's browser measurement.
      if (this.classList.contains('recharts-responsive-container')) {
        return new DOMRect(0, 0, 640, 320)
      }
      return getBoundingClientRect.call(this)
    }
  )
  let attempts = 0
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => {
    const requestUrl = new URL(String(url), 'http://localhost')
    const pathname = requestUrl.pathname
    if (pathname !== '/api/log/stat' && pathname !== '/api/log/self/stat') {
      return { data: { success: true, data: [] } }
    }
    if (requestUrl.searchParams.get('include_rates') === 'true') {
      return {
        data: {
          success: true,
          data: {
            ...stat,
            rates: options.rates,
            bucket_seconds: options.bucketSeconds,
          },
          coverage: options.coverage,
        },
      }
    }
    attempts++
    if (options.pending) return new Promise<never>(() => {})
    if (options.failOnce && attempts === 1) throw new Error('temporary failure')
    return {
      data: {
        success: true,
        data: stat,
        coverage: options.coverage,
      },
    }
  })
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: () => (
      <UsageLogsProvider>
        <CommonLogsStats />
      </UsageLogsProvider>
    ),
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const initialEntry =
    options.initialEntry ??
    (options.scope
      ? `/usage-logs/common?user_scope=${options.scope}&channel=42&username=alice&group=premium&model=gpt&requestId=req-1&startTime=1700000000000&endTime=1700000600000`
      : '/usage-logs/common?startTime=1700000000000&endTime=1700000600000')
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  queryClient.setQueryDefaults(['usage-logs-stats'], { retry: false })
  queryClients.add(queryClient)
  render(
    <QueryClientProvider client={queryClient}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  if (options.pending) {
    await screen.findByRole('group', { name: 'Usage', busy: true })
  } else if (options.failOnce) {
    await screen.findByText('Failed to load logs')
  } else if (options.mobile) {
    await screen.findByRole('button', { name: /^Cache Hit Rate / })
  } else {
    await screen.findByText('Cache Hit Rate')
  }
  return { get, router, queryClient }
}

afterEach(() => {
  cleanup()
  for (const client of queryClients) client.clear()
  queryClients.clear()
  useAuthStore.getState().auth.setUser(null)
  vi.restoreAllMocks()
})

it.each(['all', 'self', 'others'] as const)(
  'uses administrator statistics and the same %s row predicate without losing filters',
  async (scope) => {
    const { get } = await renderStats(
      { quota: 40, rpm: 2, tpm: 400 },
      { role: ROLE.ADMIN, scope }
    )
    await waitFor(() => expect(get).toHaveBeenCalled())
    const url = String(get.mock.calls[0][0])
    const requestUrl = new URL(url, 'http://localhost')
    expect(requestUrl.pathname).toBe('/api/log/stat')
    const params = requestUrl.searchParams
    expect(Object.fromEntries(params)).toMatchObject({
      user_scope: scope,
      channel: '42',
      username: 'alice',
      group: 'premium',
      model_name: 'gpt',
      request_id: 'req-1',
    })
    expect(params.has('p')).toBe(false)
    expect(params.has('page_size')).toBe(false)
  }
)

it('ignores a forged others URL scope for ordinary-user statistics', async () => {
  const { get } = await renderStats({ quota: 10 }, { scope: 'others' })
  const url = String(get.mock.calls[0][0])
  const requestUrl = new URL(url, 'http://localhost')
  expect(requestUrl.pathname).toBe('/api/log/self/stat')
  const params = requestUrl.searchParams
  expect(params.has('user_scope')).toBe(false)
  expect(params.has('channel')).toBe(false)
  expect(params.has('username')).toBe(false)
})

it('shows a retryable error when durable statistics fail to load', async () => {
  const { get } = await renderStats(
    { quota: 35, rpm: 1, tpm: 120 },
    { failOnce: true }
  )

  await userEvent.setup().click(screen.getByRole('button', { name: 'Retry' }))

  expect(await screen.findByText('120')).toBeVisible()
  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
})

it('shows the cache-read share of the input tokens next to TPM', async () => {
  const { get } = await renderStats({
    quota: 100,
    rpm: 3,
    tpm: 900,
    cache_read_tokens: 600,
    input_tokens: 1000,
  })

  expect(screen.getByText('60.0%')).toBeVisible()
  expect(screen.getByText('Cache Hit Rate')).toBeVisible()
  expect(
    screen.queryByRole('button', { name: /^Cache Hit Rate/ })
  ).not.toBeInTheDocument()
  const statUrls = get.mock.calls.map((call) => String(call[0]))
  expect(statUrls.some((url) => url.startsWith('/api/log/self/stat'))).toBe(
    true
  )
})

it('shows a dash when complete filtered statistics report no input tokens', async () => {
  await renderStats(
    { quota: 0, rpm: 0, tpm: 0, cache_read_tokens: 0, input_tokens: 0 },
    {
      coverage: {
        complete: true,
        coverage: 'complete',
        historical_coverage: 'complete',
        live_coverage: 'complete',
        legacy_baseline_included: true,
        start_timestamp: 1_700_000_000,
        end_timestamp: 1_700_000_060,
      },
    }
  )

  expect(screen.getByText('Cache Hit Rate')).toBeVisible()
  expect(screen.getByText('-')).toBeVisible()
})

it('keeps positive partial totals and known zero cache usage visible without verified history', async () => {
  await renderStats(
    {
      quota: 125,
      rpm: 2,
      tpm: 900,
      cache_read_tokens: 0,
      input_tokens: 1000,
    },
    {
      coverage: {
        complete: false,
        coverage: 'partial',
        historical_coverage: 'unknown',
        live_coverage: 'partial',
        legacy_baseline_included: false,
        start_timestamp: 1_700_000_000,
        end_timestamp: 1_700_000_060,
      },
    }
  )

  expect(
    within(screen.getByRole('group', { name: 'Usage' })).getByText('Usage')
      .parentElement
  ).toHaveTextContent(formatLogQuota(125))
  expect(screen.getByText('2')).toBeVisible()
  expect(screen.getByText('900')).toBeVisible()
  expect(screen.getByText('0.0%')).toBeVisible()
  expect(screen.queryByText('Failed to load logs')).not.toBeInTheDocument()
  expect(
    screen.queryByText('Totals are partial and may not include all usage.')
  ).not.toBeInTheDocument()
})

it.each([
  {
    condition: 'both cache fields are null on desktop',
    mobile: false,
    cacheReadTokens: null,
    inputTokens: null,
    cacheReadValue: '—',
    inputValue: '—',
  },
  {
    condition: 'both cache fields are null on mobile',
    mobile: true,
    cacheReadTokens: null,
    inputTokens: null,
    cacheReadValue: '—',
    inputValue: '—',
  },
  {
    condition: 'cache reads are null but input tokens are known',
    mobile: true,
    cacheReadTokens: null,
    inputTokens: 1000,
    cacheReadValue: '—',
    inputValue: '1,000',
  },
  {
    condition: 'input tokens are null but cache reads are known',
    mobile: true,
    cacheReadTokens: 600,
    inputTokens: null,
    cacheReadValue: '600',
    inputValue: '—',
  },
])(
  'keeps partial Usage/RPM/TPM and history visible when $condition',
  async (testCase) => {
    await renderStats(
      {
        quota: 125,
        rpm: 2,
        tpm: 900,
        cache_read_tokens: testCase.cacheReadTokens,
        input_tokens: testCase.inputTokens,
      },
      {
        mobile: testCase.mobile,
        rates: [{ timestamp: 1_700_000_000, rpm: 2, tpm: 900 }],
        bucketSeconds: 60,
        coverage: {
          complete: false,
          coverage: 'partial',
          historical_coverage: 'unknown',
          live_coverage: 'partial',
          legacy_baseline_included: false,
          start_timestamp: 1_700_000_000,
          end_timestamp: 1_700_000_060,
        },
      }
    )
    const cards = screen.getByRole('group', { name: 'Usage' })
    expect(within(cards).getByText('Usage').parentElement).toHaveTextContent(
      formatLogQuota(125)
    )
    expect(within(cards).getByText('2')).toBeVisible()
    expect(within(cards).getByText('900')).toBeVisible()
    expect(within(cards).getAllByText('—')).toHaveLength(1)
    expect(screen.queryByText('0.0%')).not.toBeInTheDocument()
    expect(screen.queryByText('Failed to load logs')).not.toBeInTheDocument()
    expect(
      screen.queryByText('No verified usage data available')
    ).not.toBeInTheDocument()
    expect(
      screen.queryByText('Totals are partial and may not include all usage.')
    ).not.toBeInTheDocument()
    const user = userEvent.setup()
    if (testCase.mobile) {
      await user.click(screen.getByRole('button', { name: 'Cache Hit Rate —' }))
      const details = await screen.findByRole('dialog', {
        name: 'Cache Hit Rate',
      })
      const values = within(details).getAllByRole('definition')
      expect(values).toHaveLength(3)
      expect(values[0]).toHaveTextContent('—')
      expect(values[1]).toHaveTextContent(testCase.cacheReadValue)
      expect(values[2]).toHaveTextContent(testCase.inputValue)
      await user.keyboard('{Escape}')
      await waitFor(() =>
        expect(
          screen.queryByRole('dialog', { name: 'Cache Hit Rate' })
        ).not.toBeInTheDocument()
      )
    }
    await user.click(screen.getByRole('button', { name: 'RPM 2' }))
    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(history).findByRole('figure', {
        name: 'Requests per minute',
      })
    ).toBeVisible()
    await user.click(within(history).getByRole('tab', { name: 'Both' }))
    expect(
      await within(history).findByRole('figure', {
        name: 'Requests per minute / Tokens per minute',
      })
    ).toBeVisible()
    expect(within(cards).getByText('2')).toBeVisible()
    expect(within(cards).getByText('900')).toBeVisible()
  }
)

it('does not present an empty incomplete log summary as verified zero', async () => {
  await renderStats(
    {
      quota: 0,
      rpm: 0,
      tpm: 0,
      cache_read_tokens: null,
      input_tokens: null,
    },
    {
      mobile: true,
      coverage: {
        complete: false,
        coverage: 'unknown',
        historical_coverage: 'unknown',
        live_coverage: 'unknown',
        legacy_baseline_included: false,
        start_timestamp: 1_700_000_000,
        end_timestamp: 1_700_000_060,
      },
    }
  )

  const row = screen.getByRole('group', { name: 'Usage' })
  expect(within(row).getAllByText('—')).toHaveLength(4)
  expect(screen.getByText('No verified usage data available')).toBeVisible()
  expect(
    screen.queryByText('Coverage is unknown; totals may be incomplete.')
  ).not.toBeInTheDocument()

  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'Cache Hit Rate —' }))
  const details = await screen.findByRole('dialog', { name: 'Cache Hit Rate' })
  expect(
    within(details).getByText('Cache Hit Rate', { selector: 'dt' })
  ).toBeVisible()
  expect(within(details).getByText('Cache Read')).toBeVisible()
  expect(within(details).getByText('Input Tokens')).toBeVisible()
  expect(within(details).getAllByText('—')).toHaveLength(3)
})

it.each(['all', 'self', 'others'] as const)(
  'requests common-log stats with the administrator %s scope',
  async (userScope) => {
    const { get } = await renderStats(
      { quota: 1, rpm: 1, tpm: 1 },
      {
        initialEntry: `/usage-logs/common?user_scope=${userScope}`,
        role: ROLE.ADMIN,
      }
    )

    const requestUrl = new URL(String(get.mock.calls[0][0]), 'http://localhost')
    expect(requestUrl.pathname).toBe('/api/log/stat')
    expect(requestUrl.searchParams.get('user_scope')).toBe(userScope)
  }
)

it.each([
  { mobile: false, viewport: 'desktop' },
  { mobile: true, viewport: 'mobile' },
])(
  'keeps exact large token throughput in the $viewport stats row',
  async (testCase) => {
    await renderStats(
      { quota: 0, rpm: 1, tpm: 318574217 },
      { mobile: testCase.mobile }
    )
    const count = screen.getByText('318,574,217')
    expect(count).toBeVisible()
    expect(count.parentElement).toHaveClass(
      'h-7',
      'shrink-0',
      'whitespace-nowrap'
    )
    expect(count.parentElement).not.toHaveClass('flex-wrap', 'truncate')
    const row = screen.getByRole('group', { name: 'Usage' })
    expect(row).toHaveClass(
      'flex-nowrap',
      'overflow-x-auto',
      'sm:flex-wrap',
      'sm:overflow-visible'
    )
    expect(row.children).toHaveLength(4)
  }
)

it('keeps the mobile cache label icon-only and exposes its meaning and inputs on tap', async () => {
  await renderStats(
    {
      quota: 100,
      rpm: 3,
      tpm: 900,
      cache_read_tokens: 600,
      input_tokens: 1000,
    },
    { mobile: true }
  )
  const user = userEvent.setup()
  const cache = screen.getByRole('button', { name: 'Cache Hit Rate 60.0%' })

  expect(cache).toHaveTextContent('60.0%')
  expect(within(cache).queryByText('Cache')).not.toBeInTheDocument()
  expect(within(cache).queryByText('Cache Hit Rate')).not.toBeInTheDocument()
  expect(cache.querySelector('svg')).toHaveAttribute('aria-hidden', 'true')
  expect(cache.parentElement).toHaveClass('shrink-0')
  expect(screen.queryByText('Cache Hit Rate')).not.toBeInTheDocument()

  await user.click(cache)

  const explanation = await screen.findByRole('dialog', {
    name: 'Cache Hit Rate',
  })
  expect(within(explanation).getByText('Cache Read')).toBeVisible()
  expect(within(explanation).getByText('600')).toBeVisible()
  expect(within(explanation).getByText('Input Tokens')).toBeVisible()
  expect(within(explanation).getByText('1,000')).toBeVisible()
  expect(cache).toHaveAttribute('aria-expanded', 'true')
})

it('opens the cache explanation from keyboard focus and returns focus on Escape', async () => {
  await renderStats({ quota: 0, rpm: 0, tpm: 0 }, { mobile: true })
  const user = userEvent.setup()
  const rpmCard = screen.getByRole('button', { name: 'RPM —' })
  const tpmCard = screen.getByRole('button', { name: 'TPM —' })
  const cache = screen.getByRole('button', { name: 'Cache Hit Rate —' })

  await user.tab()
  expect(rpmCard).toHaveFocus()
  await user.tab()
  expect(tpmCard).toHaveFocus()
  await user.tab()
  expect(cache).toHaveFocus()
  await user.keyboard('{Enter}')
  expect(
    await screen.findByRole('dialog', { name: 'Cache Hit Rate' })
  ).toBeVisible()

  await user.keyboard('{Escape}')
  await waitFor(() => expect(cache).toHaveFocus())
  expect(cache).toHaveAttribute('aria-expanded', 'false')
})

it.each(['all', 'self', 'others'] as const)(
  'loads historical RPM and TPM for the selected administrator %s filters without changing live cards',
  async (scope) => {
    const { get } = await renderStats(
      { quota: 40, rpm: 7, tpm: 7000 },
      {
        role: ROLE.ADMIN,
        initialEntry: `/usage-logs/common?user_scope=${scope}&channel=42&username=alice&group=premium&model=gpt&token=primary&requestId=req-1&upstreamRequestId=up-1&match=exact&startTime=1700000000000&endTime=1700000120000`,
        rates: [
          { timestamp: 1_700_000_000, rpm: 2, tpm: 2000 },
          { timestamp: 1_700_000_060, rpm: 3, tpm: 3000 },
        ],
        bucketSeconds: 60,
      }
    )
    const cards = screen.getByRole('group', { name: 'Usage' })
    expect(within(cards).getByText('7')).toBeVisible()
    expect(within(cards).getByText('7,000')).toBeVisible()
    expect(screen.queryByRole('button', { name: /Trend/ })).not.toBeInTheDocument()
    expect(get).toHaveBeenCalledTimes(1)

    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'RPM 7' }))

    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(history).findByRole('figure', {
        name: 'Requests per minute',
      })
    ).toBeVisible()
    await userEvent.setup().click(within(history).getByRole('tab', { name: 'Both' }))
    await waitFor(() =>
      expect(history.querySelectorAll('.recharts-line-curve')).toHaveLength(2)
    )
    expect(
      within(history).getByText(
        'Per-minute averages in buckets of up to 60 seconds'
      )
    ).toBeVisible()
    expect(within(history).getByText('RPM · Requests per minute')).toBeVisible()
    expect(within(history).getByText('TPM · Tokens per minute')).toBeVisible()
    const request = new URL(
      String(get.mock.calls.at(-1)?.[0]),
      'http://localhost'
    )
    expect(request.pathname).toBe('/api/log/stat')
    expect(Object.fromEntries(request.searchParams)).toMatchObject({
      include_rates: 'true',
      start_timestamp: '1700000000',
      end_timestamp: '1700000120',
      user_scope: scope,
      channel: '42',
      username: 'alice',
      group: 'premium',
      model_name: 'gpt',
      token_name: 'primary',
      request_id: 'req-1',
      upstream_request_id: 'up-1',
      match_mode: 'exact',
    })
    expect(get.mock.calls.at(-1)?.[1]).toMatchObject({
      signal: expect.any(AbortSignal),
      disableDuplicate: true,
    })
    expect(within(cards).getByText('7')).toHaveTextContent('7')
    expect(within(cards).getByText('7,000')).toHaveTextContent('7,000')
  }
)

it('keeps historical ordinary-user requests self-scoped despite forged administrator filters', async () => {
  const { get } = await renderStats(
    { quota: 10, rpm: 1, tpm: 10 },
    {
      scope: 'others',
      rates: [{ timestamp: 1_700_000_000, rpm: 1, tpm: 10 }],
      bucketSeconds: 60,
    }
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'RPM 1' }))
  const history = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(
    await within(history).findByRole('figure', {
      name: 'Requests per minute',
    })
  ).toBeVisible()
  const request = new URL(
    String(get.mock.calls.at(-1)?.[0]),
    'http://localhost'
  )
  expect(request.pathname).toBe('/api/log/self/stat')
  expect(request.searchParams.get('include_rates')).toBe('true')
  for (const field of ['user_scope', 'username', 'channel']) {
    expect(request.searchParams.has(field)).toBe(false)
  }
})

it.each([
  { mobile: false, viewport: 'desktop' },
  { mobile: true, viewport: 'mobile' },
])(
  'keeps zero history buckets visible without a recurring coverage notice on $viewport',
  async ({ mobile }) => {
    await renderStats(
      { quota: 0, rpm: 0, tpm: 0 },
      {
        mobile,
        rates: [{ timestamp: 1_700_000_000, rpm: 0, tpm: 0 }],
        bucketSeconds: 600,
        coverage: {
          complete: false,
          coverage: 'partial',
          historical_coverage: 'unknown',
          live_coverage: 'partial',
          legacy_baseline_included: false,
          start_timestamp: 1_700_000_000,
          end_timestamp: 1_700_000_599,
        },
      }
    )
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'RPM —' }))
    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(history).findByRole('figure', {
        name: 'Requests per minute',
      })
    ).toBeVisible()
    expect(
      within(history).getByText(
        'Per-minute averages in buckets of up to 600 seconds'
      )
    ).toBeVisible()
    expect(
      within(history).queryByText(
        'Totals are partial and may not include all usage.'
      )
    ).not.toBeInTheDocument()
  }
)

it.each(['missing', 'empty'] as const)(
  'does not fabricate a zero history series when the optional series is %s',
  async (series) => {
    await renderStats(
      { quota: 10, rpm: 1, tpm: 10 },
      { rates: series === 'empty' ? [] : undefined, bucketSeconds: 60 }
    )
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'RPM 1' }))
    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(history).findByText('No history data available')
    ).toBeVisible()
    expect(
      within(history).queryByRole('figure', {
        name: 'Requests per minute',
      })
    ).not.toBeInTheDocument()
  }
)

it('does not send historical rates for an unbounded selected time range', async () => {
  const { get } = await renderStats(
    { quota: 10, rpm: 1, tpm: 10 },
    {
      initialEntry: '/usage-logs/common?startTime=1700000000000',
    }
  )
  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'RPM 1' }))
  const history = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(
    await within(history).findByText('Select start time / Select end time')
  ).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
})

it('rejects safe-integer history timestamps outside the Date range without fetching rates', async () => {
  const { get } = await renderStats(
    { quota: 10, rpm: 1, tpm: 10 },
    {
      initialEntry:
        '/usage-logs/common?startTime=9000000000000000&endTime=9000000000060000',
    }
  )

  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'RPM 1' }))

  const history = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(
    await within(history).findByText('Select start time / Select end time')
  ).toBeVisible()
  expect(get).toHaveBeenCalledTimes(1)
})

it('cancels history on close and supports a retry without changing the current cards', async () => {
  const { get } = await renderStats({ quota: 10, rpm: 9, tpm: 90 })
  get.mockImplementationOnce(async () => new Promise<never>(() => {}))
  const user = userEvent.setup()
  await user.click(screen.getByRole('button', { name: 'RPM 9' }))
  const history = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(
    await within(history).findByRole('status', { name: 'Loading' })
  ).toBeVisible()
  const signal = get.mock.calls.at(-1)?.[1]?.signal
  expect(signal).toBeInstanceOf(AbortSignal)
  await user.keyboard('{Escape}')
  await waitFor(() => expect(signal?.aborted).toBe(true))
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'RPM / TPM · Trend' })
    ).not.toBeInTheDocument()
  )

  get.mockRejectedValueOnce(new Error('history unavailable'))
  await user.click(screen.getByRole('button', { name: 'RPM 9' }))
  const reopened = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(await within(reopened).findByText('Failed to load logs')).toBeVisible()
  get.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        quota: 10,
        rpm: 9,
        tpm: 90,
        rates: [{ timestamp: 1_700_000_000, rpm: 2, tpm: 20 }],
        bucket_seconds: 60,
      },
    },
  })
  await user.click(within(reopened).getByRole('button', { name: 'Retry' }))
  expect(
    await within(reopened).findByRole('figure', {
      name: 'Requests per minute',
    })
  ).toBeVisible()
})

it.each(['filter', 'scope', 'account', 'role'] as const)(
  'discards old history and cancels its request when the %s changes',
  async (change) => {
    const { get, router, queryClient } = await renderStats(
      { quota: 10, rpm: 1, tpm: 10 },
      {
        role: ROLE.ADMIN,
        initialEntry:
          '/usage-logs/common?startTime=1700000000000&endTime=1700000120000&model=old-model',
        rates: [{ timestamp: 1_700_000_000, rpm: 2, tpm: 20 }],
        bucketSeconds: 60,
      }
    )
    await userEvent
      .setup()
      .click(screen.getByRole('button', { name: 'RPM 1' }))
    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(history).findByRole('figure', {
        name: 'Requests per minute',
      })
    ).toBeVisible()

    let finishOld: ((value: { data: GetLogStatsResponse }) => void) | undefined
    const pendingOld = new Promise<{ data: GetLogStatsResponse }>((resolve) => {
      finishOld = resolve
    })
    get.mockImplementation(async (url) => {
      const request = new URL(String(url), 'http://localhost')
      if (request.searchParams.get('include_rates') === 'true') {
        return pendingOld
      }
      return { data: { success: true, data: { quota: 10, rpm: 1, tpm: 10 } } }
    })
    let refresh: Promise<void> | undefined
    await act(async () => {
      refresh = queryClient.invalidateQueries({
        queryKey: ['usage-logs-rates'],
      })
    })
    await waitFor(() =>
      expect(
        get.mock.calls.filter(([url]) =>
          String(url).includes('include_rates=true')
        )
      ).toHaveLength(2)
    )
    const oldSignal = get.mock.calls.at(-1)?.[1]?.signal
    get.mockImplementation(async (url) => ({
      data: {
        success: true,
        data: String(url).includes('include_rates=true')
          ? { quota: 10, rpm: 1, tpm: 10, rates: [], bucket_seconds: 60 }
          : { quota: 10, rpm: 1, tpm: 10 },
      },
    }))
    await act(async () => {
      if (change === 'filter' || change === 'scope') {
        await router.navigate({
          to: '/usage-logs/$section',
          params: { section: 'common' },
          search: {
            startTime: 1_700_000_000_000,
            endTime: 1_700_000_120_000,
            model: change === 'filter' ? 'new-model' : 'old-model',
            user_scope: change === 'scope' ? 'others' : 'all',
          },
        })
      } else {
        useAuthStore.getState().auth.setUser({
          id: change === 'account' ? 18 : 17,
          username: 'current',
          role: change === 'role' ? ROLE.USER : ROLE.ADMIN,
        })
      }
    })
    await waitFor(() => expect(oldSignal?.aborted).toBe(true))
    const currentHistory = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    expect(
      await within(currentHistory).findByText('No history data available')
    ).toBeVisible()
    expect(
      within(currentHistory).queryByRole('figure', {
        name: 'Requests per minute',
      })
    ).not.toBeInTheDocument()
    await act(async () => {
      finishOld?.({
        data: {
          success: true,
          data: {
            quota: 10,
            rpm: 1,
            tpm: 10,
            rates: [{ timestamp: 1_700_000_000, rpm: 999, tpm: 999 }],
            bucket_seconds: 60,
          },
        },
      })
      await refresh
    })
    expect(
      within(currentHistory).getByText('No history data available')
    ).toBeVisible()
  }
)

it.each([{ trigger: 'RPM' }, { trigger: 'TPM' }] as const)(
  'opens the $trigger history from its card and switches rate display without refetching',
  async (testCase) => {
    const { get } = await renderStats(
      { quota: 40, rpm: 7, tpm: 7000 },
      {
        role: ROLE.ADMIN,
        rates: [
          { timestamp: 1_700_000_000, rpm: 2, tpm: 2000 },
          { timestamp: 1_700_000_060, rpm: 3, tpm: 3000 },
        ],
        bucketSeconds: 60,
      }
    )
    const user = userEvent.setup()
    const statCalls = () =>
      get.mock.calls.filter(
        ([url]) => !String(url).includes('include_rates=true')
      )
    expect(statCalls()).toHaveLength(1)

    await user.click(
      screen.getByRole('button', {
        name: new RegExp(`^${testCase.trigger} `),
      })
    )

    const history = await screen.findByRole('dialog', {
      name: 'RPM / TPM · Trend',
    })
    const figureLabel =
      testCase.trigger === 'RPM'
        ? 'Requests per minute'
        : 'Tokens per minute'
    const legend =
      testCase.trigger === 'RPM'
        ? 'RPM · Requests per minute'
        : 'TPM · Tokens per minute'
    const hiddenLegend =
      testCase.trigger === 'RPM'
        ? 'TPM · Tokens per minute'
        : 'RPM · Requests per minute'
    expect(
      await within(history).findByRole('figure', { name: figureLabel })
    ).toBeVisible()
    expect(within(history).getByText(legend)).toBeVisible()
    expect(within(history).queryByText(hiddenLegend)).not.toBeInTheDocument()
    expect(within(history).getAllByRole('tab')).toHaveLength(3)
    expect(within(history).getByRole('tab', { name: 'Both' })).toHaveAttribute(
      'aria-selected',
      'false'
    )
    // One statistics read for the cards and one rates read for the trend.
    expect(statCalls()).toHaveLength(1)
    const ratesCalls = () =>
      get.mock.calls.filter(([url]) =>
        String(url).includes('include_rates=true')
      )
    expect(ratesCalls()).toHaveLength(1)

    await user.click(within(history).getByRole('tab', { name: 'Both' }))
    expect(
      within(history).getByRole('tab', { name: 'Both' })
    ).toHaveAttribute('aria-selected', 'true')
    expect(within(history).getByText('RPM · Requests per minute')).toBeVisible()
    expect(within(history).getByText('TPM · Tokens per minute')).toBeVisible()
    await waitFor(() =>
      expect(history.querySelectorAll('.recharts-line-curve')).toHaveLength(2)
    )
    // Switching inside the open trend reuses its one rates request.
    expect(ratesCalls()).toHaveLength(1)

    await user.click(
      within(history).getByRole('tab', {
        name: testCase.trigger === 'RPM' ? 'TPM' : 'RPM',
      })
    )
    const oppositeFigureLabel =
      testCase.trigger === 'RPM' ? 'Tokens per minute' : 'Requests per minute'
    expect(
      within(history).getByRole('figure', { name: oppositeFigureLabel })
    ).toBeVisible()
    expect(within(history).queryByText(legend)).not.toBeInTheDocument()
    await waitFor(() =>
      expect(history.querySelectorAll('.recharts-line-curve')).toHaveLength(1)
    )
    await user.click(
      within(history).getByRole('tab', { name: testCase.trigger })
    )
    expect(
      within(history).getByRole('figure', { name: figureLabel })
    ).toBeVisible()
    expect(ratesCalls()).toHaveLength(1)
  }
)

it('opens and closes the trend from the keyboard without changing the cards', async () => {
  await renderStats(
    { quota: 40, rpm: 7, tpm: 7000 },
    {
      rates: [{ timestamp: 1_700_000_000, rpm: 2, tpm: 2000 }],
      bucketSeconds: 60,
    }
  )
  const user = userEvent.setup()
  const tpmCard = screen.getByRole('button', { name: 'TPM 7,000' })

  tpmCard.focus()
  await user.keyboard('{Enter}')
  const history = await screen.findByRole('dialog', {
    name: 'RPM / TPM · Trend',
  })
  expect(
    await within(history).findByRole('figure', {
      name: 'Tokens per minute',
    })
  ).toBeVisible()

  await user.keyboard('{Escape}')
  await waitFor(() =>
    expect(
      screen.queryByRole('dialog', { name: 'RPM / TPM · Trend' })
    ).not.toBeInTheDocument()
  )
  const cards = screen.getByRole('group', { name: 'Usage' })
  expect(within(cards).getByText('7')).toBeVisible()
  expect(within(cards).getByText('7,000')).toBeVisible()
})

it('shows a dash on the rate cards and keeps the trend reachable without verified usage', async () => {
  await renderStats(
    {
      quota: 0,
      rpm: 0,
      tpm: 0,
      cache_read_tokens: null,
      input_tokens: null,
    },
    {
      coverage: {
        complete: false,
        coverage: 'unknown',
        historical_coverage: 'unknown',
        live_coverage: 'unknown',
        legacy_baseline_included: false,
        start_timestamp: 1_700_000_000,
        end_timestamp: 1_700_000_060,
      },
    }
  )

  await userEvent
    .setup()
    .click(screen.getByRole('button', { name: 'TPM —' }))
  expect(
    await screen.findByRole('dialog', { name: 'RPM / TPM · Trend' })
  ).toBeVisible()
})

it('keeps all four loading placeholders on the same mobile scrolling row', async () => {
  await renderStats({}, { mobile: true, pending: true })
  const row = screen.getByRole('group', { name: 'Usage', busy: true })

  expect(row).toHaveClass('flex-nowrap', 'overflow-x-auto')
  const placeholders = row.querySelectorAll('[data-slot=skeleton]')
  expect(placeholders).toHaveLength(4)
  for (const placeholder of placeholders) {
    expect(placeholder).toHaveClass('h-7', 'shrink-0')
  }
})
