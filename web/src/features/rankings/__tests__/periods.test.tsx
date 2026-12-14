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
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import en from '@/i18n/locales/en.json'
import fr from '@/i18n/locales/fr.json'
import ja from '@/i18n/locales/ja.json'
import ru from '@/i18n/locales/ru.json'
import viLocale from '@/i18n/locales/vi.json'
import zhTW from '@/i18n/locales/zh-TW.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { Route as RankingsRoute } from '@/routes/rankings'
import { useAuthStore } from '@/stores/auth-store'

import { Rankings } from '..'
import type { RankingsResponse } from '../types'

// Canvas rendering is a browser boundary. Route validation, selection, API
// requests, query cancellation and all ranking components remain real.
vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))
vi.mock('@visactor/vchart', () => ({
  ThemeManager: { setCurrentTheme: vi.fn() },
}))

const periods = [
  ['calendar_today', 'Today'],
  ['calendar_week', 'This week'],
  ['calendar_month', 'This month'],
  ['calendar_year', 'This year'],
  ['rolling_24h', 'Last 24 hours'],
  ['rolling_7d', 'Last 7 days'],
  ['rolling_30d', 'Last 30 days'],
  ['rolling_365d', 'Last 365 days'],
  ['all', 'All time'],
] as const

const snapshot: RankingsResponse = {
  success: true,
  data: {
    totals: {
      total_tokens: 8000,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
    },
    models: [
      {
        rank: 1,
        model_name: 'period-fixture',
        vendor: 'OpenAI',
        category: 'all',
        total_tokens: 8000,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        share: 1,
        growth_pct: 25,
      },
    ],
    vendors: [],
    top_movers: [],
    top_droppers: [],
    models_history: { points: [], models: [], buckets: 0 },
    vendor_share_history: { points: [], vendors: [], buckets: 0 },
  },
}

let client: QueryClient

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  client.setQueryData(STATUS_QUERY_KEY, {})
  useAuthStore.getState().auth.setUser(null)
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  vi.useRealTimers()
  useAuthStore.getState().auth.setUser(null)
})

async function renderPage(initialEntry = '/rankings') {
  const i18n = createInstance()
  await i18n.use(initReactI18next).init({
    lng: 'en',
    fallbackLng: 'en',
    nsSeparator: false,
    resources: { en, fr, ja, ru, vi: viLocale, zhCN: zh, zhTW },
  })
  const root = createRootRoute()
  const route = createRoute({
    getParentRoute: () => root,
    path: 'rankings/',
    component: Rankings,
    validateSearch: RankingsRoute.options.validateSearch,
  })
  const history = createMemoryHistory({ initialEntries: [initialEntry] })
  const router = createRouter({ routeTree: root.addChildren([route]), history })
  await router.load()
  render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <RouterProvider router={router} />
      </QueryClientProvider>
    </I18nextProvider>
  )
  return { router, history, i18n }
}

function mockRankings() {
  return vi.spyOn(api, 'get').mockImplementation(async (url) => {
    if (url === '/api/rankings') return { data: snapshot }
    if (url === '/api/notice') return { data: { success: true, data: '' } }
    throw new Error(`Unexpected rankings request: ${url}`)
  })
}

describe('ranking period contract', () => {
  it.each(periods)(
    'loads %s from the real search validator and labels its actual window as %s',
    async (period, label) => {
      const request = mockRankings()
      await renderPage(`/rankings?period=${period}`)
      expect(
        await screen.findByRole('button', { name: 'period-fixture' })
      ).toBeVisible()
      expect(
        screen.getByRole('combobox', { name: 'Period' })
      ).toHaveTextContent(label)
      expect(request).toHaveBeenCalledWith(
        '/api/rankings',
        expect.objectContaining({
          params: { period },
          signal: expect.any(AbortSignal),
        })
      )
      expect(screen.getByText(`Token usage by model · ${label}`)).toBeVisible()
      expect(
        screen.getByText(`Token share by model author · ${label}`)
      ).toBeVisible()
    }
  )

  it.each([
    ['', 'rolling_7d', 'Last 7 days'],
    ['?period=invalid', 'rolling_7d', 'Last 7 days'],
    ['?period=today', 'rolling_24h', 'Last 24 hours'],
    ['?period=week', 'rolling_7d', 'Last 7 days'],
    ['?period=month', 'rolling_30d', 'Last 30 days'],
    ['?period=year', 'rolling_365d', 'Last 365 days'],
  ])(
    'preserves the old rolling meaning for %s',
    async (search, period, label) => {
      const request = mockRankings()
      await renderPage(`/rankings${search}`)
      expect(
        await screen.findByRole('button', { name: 'period-fixture' })
      ).toBeVisible()
      expect(
        screen.getByRole('combobox', { name: 'Period' })
      ).toHaveTextContent(label)
      expect(request).toHaveBeenCalledWith(
        '/api/rankings',
        expect.objectContaining({ params: { period } })
      )
    }
  )

  it('offers all nine windows and preserves explicit selection in URL history', async () => {
    mockRankings()
    const user = userEvent.setup()
    const { router, history } = await renderPage()
    const selector = await screen.findByRole('combobox', { name: 'Period' })
    for (const [period, label] of periods) {
      await user.click(selector)
      expect(screen.getAllByRole('option')).toHaveLength(9)
      await user.click(screen.getByRole('option', { name: label }))
      await waitFor(() =>
        expect(router.state.location.search.period).toBe(period)
      )
      expect(selector).toHaveTextContent(label)
    }
    await act(async () => history.back())
    await waitFor(() => expect(selector).toHaveTextContent('Last 365 days'))
    expect(router.state.location.search.period).toBe('rolling_365d')
    await act(async () => history.forward())
    await waitFor(() => expect(selector).toHaveTextContent('All time'))
    expect(router.state.location.search.period).toBe('all')
  })

  it('revalidates Today after switching periods across midnight', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-31T23:59:30Z'))
    const request = mockRankings()
    const user = userEvent.setup()
    await renderPage('/rankings?period=calendar_today')
    expect(
      await screen.findByRole('button', { name: 'period-fixture' })
    ).toBeVisible()
    const selector = screen.getByRole('combobox', { name: 'Period' })
    await user.click(selector)
    await user.click(screen.getByRole('option', { name: 'Last 7 days' }))
    await waitFor(() => expect(selector).toHaveTextContent('Last 7 days'))
    expect(
      await screen.findByRole('button', { name: 'period-fixture' })
    ).toBeVisible()

    vi.setSystemTime(new Date('2027-01-01T00:00:30Z'))
    await user.click(selector)
    await user.click(screen.getByRole('option', { name: 'Today' }))
    await waitFor(() =>
      expect(
        request.mock.calls.filter(([url, config]) => {
          const params = config?.params
          return (
            url === '/api/rankings' &&
            typeof params === 'object' &&
            params !== null &&
            'period' in params &&
            params.period === 'calendar_today'
          )
        })
      ).toHaveLength(2)
    )
    expect(selector).toHaveTextContent('Today')
  })

  it('opens a model with the selected calendar period and revalidates when reopened across midnight', async () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-31T23:59:50Z'))
    let drawerReads = 0
    const request = vi
      .spyOn(api, 'get')
      .mockImplementation(async (url, config) => {
        if (url === '/api/rankings') return { data: snapshot }
        if (url === '/api/notice') return { data: { success: true, data: '' } }
        if (url !== '/api/rankings/model-usage') {
          throw new Error(`Unexpected rankings request: ${url}`)
        }
        const params = config?.params
        if (
          typeof params !== 'object' ||
          params === null ||
          !('period' in params) ||
          typeof params.period !== 'string'
        ) {
          throw new Error('Model usage reads must include a ranking period')
        }
        drawerReads++
        return {
          data: {
            success: true,
            data: {
              model_name: 'period-fixture',
              period: params.period,
              start_time: 0,
              end_time: 10,
              totals: { requests: 1, tokens: 8000, quota: 0 },
              users: [
                {
                  rank: 1,
                  masked: true,
                  display_name:
                    drawerReads === 1 ? 'period-reader' : 'new-period-reader',
                  requests: 1,
                  tokens: 8000,
                  quota: 0,
                },
              ],
            },
          },
        }
      })
    const user = userEvent.setup()
    await renderPage('/rankings?period=calendar_today')
    await user.click(
      await screen.findByRole('button', { name: 'period-fixture' })
    )
    expect(await screen.findByText('period-reader')).toBeVisible()
    expect(request).toHaveBeenCalledWith(
      '/api/rankings/model-usage',
      expect.objectContaining({
        params: { model: 'period-fixture', period: 'calendar_today' },
        signal: expect.any(AbortSignal),
      })
    )
    await user.click(
      within(screen.getByRole('dialog', { name: 'period-fixture' })).getByRole(
        'button',
        { name: 'Close' }
      )
    )
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    vi.setSystemTime(new Date('2027-01-01T00:00:10Z'))
    await user.click(screen.getByRole('button', { name: 'period-fixture' }))
    expect(await screen.findByText('new-period-reader')).toBeVisible()
    expect(screen.queryByText('period-reader')).not.toBeInTheDocument()
  })

  it('keeps all-time totals without inventing a previous-period comparison', async () => {
    mockRankings()
    await renderPage('/rankings?period=all')
    expect(
      await screen.findByRole('button', { name: 'period-fixture' })
    ).toBeVisible()
    expect(screen.queryByText('Trending up')).not.toBeInTheDocument()
    expect(screen.queryByText('Trending down')).not.toBeInTheDocument()
    expect(screen.queryByText('↑25.0%')).not.toBeInTheDocument()
    expect(screen.getByText('Token usage by model · All time')).toBeVisible()
  })

  it('cancels the old window and ignores its late response after switching', async () => {
    const requests: {
      period: string
      signal: AbortSignal
      resolve: (response: { data: RankingsResponse }) => void
    }[] = []
    vi.spyOn(api, 'get').mockImplementation((url, config) => {
      if (url === '/api/notice') {
        return Promise.resolve({ data: { success: true, data: '' } })
      }
      if (url !== '/api/rankings') {
        throw new Error(`Unexpected rankings request: ${url}`)
      }
      const params = config?.params
      if (
        typeof params !== 'object' ||
        params === null ||
        !('period' in params) ||
        typeof params.period !== 'string'
      ) {
        throw new Error('Ranking reads must include a period')
      }
      const period = params.period
      return new Promise((resolve) => {
        if (!(config?.signal instanceof AbortSignal)) {
          throw new Error('Ranking reads must be cancellable')
        }
        requests.push({ period, signal: config.signal, resolve })
      })
    })
    const user = userEvent.setup()
    await renderPage()
    await waitFor(() => expect(requests).toHaveLength(1))
    await user.click(screen.getByRole('combobox', { name: 'Period' }))
    await user.click(screen.getByRole('option', { name: 'Today' }))
    await waitFor(() => expect(requests).toHaveLength(2))
    expect(requests[0].period).toBe('rolling_7d')
    expect(requests[0].signal.aborted).toBe(true)
    expect(requests[1].period).toBe('calendar_today')
    await act(async () => requests[1].resolve({ data: snapshot }))
    expect(
      await screen.findByRole('button', { name: 'period-fixture' })
    ).toBeVisible()
    await act(async () =>
      requests[0].resolve({
        data: {
          ...snapshot,
          data: {
            ...snapshot.data,
            models: [
              { ...snapshot.data.models[0], model_name: 'obsolete-week' },
            ],
          },
        },
      })
    )
    expect(
      screen.queryByRole('button', { name: 'obsolete-week' })
    ).not.toBeInTheDocument()
    expect(screen.getByText('Token usage by model · Today')).toBeVisible()
  })

  it('recovers a failed rolling read by selecting a calendar window', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (url, config) => {
      if (url === '/api/notice') return { data: { success: true, data: '' } }
      if (url !== '/api/rankings') {
        throw new Error(`Unexpected rankings request: ${url}`)
      }
      const params = config?.params
      if (
        typeof params === 'object' &&
        params !== null &&
        'period' in params &&
        params.period === 'rolling_7d'
      ) {
        throw new Error('Ranking service unavailable')
      }
      return { data: snapshot }
    })
    const user = userEvent.setup()
    await renderPage()
    expect(await screen.findByText('Unable to load rankings')).toBeVisible()
    await user.click(screen.getByRole('combobox', { name: 'Period' }))
    await user.click(screen.getByRole('option', { name: 'Today' }))
    expect(
      await screen.findByRole('button', { name: 'period-fixture' })
    ).toBeVisible()
    expect(
      screen.queryByText('Unable to load rankings')
    ).not.toBeInTheDocument()
  })

  it('translates rolling and calendar selections in all seven languages without changing the period', async () => {
    mockRankings()
    const user = userEvent.setup()
    const { i18n, router, history } = await renderPage()
    const selector = await screen.findByRole('combobox', { name: 'Period' })
    for (const [language, rolling, month] of [
      ['en', 'Last 7 days', 'This month'],
      ['zhCN', '7 天内', '本月'],
      ['zhTW', '7 天內', '本月'],
      ['fr', '7 derniers jours', 'Ce mois-ci'],
      ['ja', '過去7日間', '今月'],
      ['ru', 'Последние 7 дней', 'В этом месяце'],
      ['vi', '7 ngày qua', 'Tháng này'],
    ]) {
      await act(async () => i18n.changeLanguage(language))
      expect(selector).toHaveTextContent(rolling)
      await user.click(selector)
      await user.click(screen.getByRole('option', { name: month }))
      await waitFor(() =>
        expect(router.state.location.search.period).toBe('calendar_month')
      )
      expect(selector).toHaveTextContent(month)
      await act(async () => history.push('/rankings?period=rolling_7d'))
      await waitFor(() => expect(selector).toHaveTextContent(rolling))
    }
  })
})
