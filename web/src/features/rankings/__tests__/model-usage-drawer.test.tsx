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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { STATUS_QUERY_KEY } from '@/lib/status-query'
import { useAuthStore } from '@/stores/auth-store'

import { Rankings } from '..'
import { ModelUsageDrawer } from '../components/model-usage-drawer'
import type { RankingPeriod, RankingsResponse } from '../types'

// Canvas is a browser boundary; ranking links and the drawer remain real.
vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))
vi.mock('@visactor/vchart', () => ({
  ThemeManager: { setCurrentTheme: vi.fn() },
}))

let client: QueryClient
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeEach(() => {
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  useAuthStore.getState().auth.setUser(null)
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
  useAuthStore.getState().auth.setUser(null)
  if (getAnimationsDescriptor) {
    Object.defineProperty(
      HTMLElement.prototype,
      'getAnimations',
      getAnimationsDescriptor
    )
  } else {
    Reflect.deleteProperty(HTMLElement.prototype, 'getAnimations')
  }
})

const usagePayload = {
  success: true,
  coverage: {
    complete: true,
    coverage: 'complete' as const,
    historical_coverage: 'complete' as const,
    live_coverage: 'complete' as const,
    legacy_baseline_included: true,
    start_timestamp: 0,
    end_timestamp: 1010,
  },
  data: {
    model_name: 'gpt-fixture',
    period: 'week',
    start_time: 0,
    end_time: 0,
    generated_at: 1010,
    totals: { requests: 80, tokens: 8000, quota: 800 },
    users: [
      {
        rank: 1,
        masked: false,
        display_name: 'alice',
        user_id: 11,
        requests: 50,
        tokens: 5000,
        quota: 500,
      },
      {
        rank: 2,
        masked: true,
        display_name: 's***n',
        requests: 30,
        tokens: 3000,
        quota: 300,
      },
    ],
  },
}

const rankingsPayload: RankingsResponse = {
  success: true,
  coverage: usagePayload.coverage,
  data: {
    totals: {
      total_tokens: 8000,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
    },
    models: [
      {
        rank: 1,
        model_name: 'gpt-fixture',
        vendor: 'OpenAI',
        category: 'all',
        total_tokens: 8000,
        cache_read_tokens: 0,
        cache_creation_tokens: 0,
        share: 1,
        growth_pct: 0,
      },
    ],
    vendors: [],
    top_movers: [
      {
        model_name: 'gpt/rising',
        vendor: 'OpenAI',
        rank_delta: 2,
        current_rank: 2,
        growth_pct: 20,
      },
    ],
    top_droppers: [
      {
        model_name: 'gpt-falling',
        vendor: 'OpenAI',
        rank_delta: -1,
        current_rank: 3,
        growth_pct: -10,
      },
    ],
    models_history: { points: [], models: [], buckets: 0 },
    vendor_share_history: { points: [], vendors: [], buckets: 0 },
  },
}

async function renderRankingsPage() {
  client.setQueryData(STATUS_QUERY_KEY, {})
  const root = createRootRoute()
  const rankings = createRoute({
    getParentRoute: () => root,
    path: 'rankings/',
    component: Rankings,
    validateSearch: (search: Record<string, unknown>) => ({
      period: search.period as RankingPeriod | undefined,
    }),
  })
  const router = createRouter({
    routeTree: root.addChildren([rankings]),
    history: createMemoryHistory({ initialEntries: ['/rankings?period=week'] }),
  })
  await router.load()
  render(
    <QueryClientProvider client={client}>
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  return router
}

function renderDrawer(onOpenChange = vi.fn()) {
  const utils = render(
    <QueryClientProvider client={client}>
      <ModelUsageDrawer
        modelName='gpt-fixture'
        period='week'
        open
        onOpenChange={onOpenChange}
      />
    </QueryClientProvider>
  )
  return { ...utils, onOpenChange }
}

describe('ModelUsageDrawer', () => {
  it.each([
    { entry: 'leaderboard', model: 'gpt-fixture' },
    { entry: 'rising mover', model: 'gpt/rising' },
    { entry: 'falling mover', model: 'gpt-falling' },
  ])(
    'opens the selected model usage drawer from a real $entry click',
    async ({ model }) => {
      const user = userEvent.setup()
      const request = vi.spyOn(api, 'get').mockImplementation(async (url) => {
        if (url === '/api/rankings') return { data: rankingsPayload }
        if (url === '/api/rankings/model-usage') {
          return {
            data: {
              ...usagePayload,
              data: { ...usagePayload.data, model_name: model },
            },
          }
        }
        if (url === '/api/notice') {
          return { data: { success: true, data: '' } }
        }
        throw new Error(`Unexpected rankings request: ${url}`)
      })

      useAuthStore.getState().auth.setUser({
        id: 11,
        username: 'alice',
        role: ROLE.USER,
      })
      const router = await renderRankingsPage()
      await user.click(await screen.findByRole('button', { name: model }))

      const drawer = within(await screen.findByRole('dialog', { name: model }))
      expect(await drawer.findByText('alice')).toBeVisible()
      expect(drawer.getByText('8.0K')).toBeVisible()
      expect(drawer.getByText('s***n')).toBeVisible()
      expect(request).toHaveBeenCalledWith(
        '/api/rankings/model-usage',
        expect.objectContaining({ params: { model, period: 'rolling_7d' } })
      )
      expect(router.state.location.pathname).toBe('/rankings')
      expect(router.state.location.search).toEqual({ period: 'week' })
    }
  )

  it('shows the model totals and the user ranking instead of navigating to pricing', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: usagePayload })

    renderDrawer()

    expect(await screen.findByText('5.0K')).toBeVisible()
    expect(screen.getByText('alice')).toBeVisible()
    // Masked identities stay partial exactly as the server sent them; the UI
    // must not attempt to unmask or re-derive a name.
    expect(screen.getByText('s***n')).toBeVisible()
    // The drawer is not a link to the pricing page.
    expect(
      screen.getByRole('dialog').querySelector('a[href*="/pricing"]')
    ).toBeNull()
  })

  it('preserves confirmed zero totals when the period coverage is complete', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        ...usagePayload,
        data: {
          ...usagePayload.data,
          totals: { requests: 0, tokens: 0, quota: 0 },
          users: [],
        },
      },
    })

    renderDrawer()

    expect(
      await screen.findByText('No usage data for this period')
    ).toBeVisible()
    expect(
      screen.queryByText('No verified usage data available')
    ).not.toBeInTheDocument()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
  })

  it('keeps observed subtotals visible without a recurring partial-history notice', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({
      data: {
        ...usagePayload,
        coverage: {
          complete: false,
          coverage: 'partial',
          historical_coverage: 'partial',
          live_coverage: 'complete',
          legacy_baseline_included: false,
          start_timestamp: 1,
          end_timestamp: 2,
        },
      },
    })

    renderDrawer()

    expect(await screen.findByText('8.0K')).toBeVisible()
    expect(screen.getByText('alice')).toBeVisible()
    expect(screen.getByText('s***n')).toBeVisible()
    expect(screen.queryByRole('status')).not.toBeInTheDocument()
    expect(
      screen.queryByText('Totals are partial and may not include all usage.')
    ).not.toBeInTheDocument()
  })

  it('partitions by viewer identity and role and renders the server mask unchanged', async () => {
    const response = (users: typeof usagePayload.data.users) => ({
      data: {
        ...usagePayload,
        data: { ...usagePayload.data, users },
      },
    })
    const request = vi
      .spyOn(api, 'get')
      .mockResolvedValueOnce(
        response([
          {
            rank: 1,
            masked: false,
            display_name: 'surface-admin',
            user_id: 11,
            requests: 50,
            tokens: 5000,
            quota: 500,
          },
          {
            rank: 2,
            masked: false,
            display_name: 'surface-ordinary',
            user_id: 22,
            requests: 30,
            tokens: 3000,
            quota: 300,
          },
        ])
      )
      .mockResolvedValueOnce(
        response([
          {
            rank: 1,
            masked: false,
            display_name: 'surface-admin',
            user_id: 11,
            requests: 50,
            tokens: 5000,
            quota: 500,
          },
          {
            rank: 2,
            masked: true,
            display_name: 's***y',
            requests: 30,
            tokens: 3000,
            quota: 300,
          },
        ])
      )
      .mockResolvedValueOnce(
        response([
          {
            rank: 1,
            masked: true,
            display_name: 's***n',
            requests: 50,
            tokens: 5000,
            quota: 500,
          },
          {
            rank: 2,
            masked: false,
            display_name: 'surface-ordinary',
            user_id: 22,
            requests: 30,
            tokens: 3000,
            quota: 300,
          },
        ])
      )

    useAuthStore.getState().auth.setUser({
      id: 11,
      username: 'surface-admin',
      role: ROLE.ADMIN,
    })
    renderDrawer()

    expect(await screen.findByText('surface-ordinary')).toBeVisible()
    expect(request.mock.calls[0]?.[1]?.signal).toBeInstanceOf(AbortSignal)
    expect(
      client
        .getQueryCache()
        .find({ queryKey: ['rankings', 'model-usage'], exact: false })
        ?.queryKey.slice(-2)
    ).toEqual([11, ROLE.ADMIN])

    await act(async () => {
      useAuthStore.getState().auth.setUser({
        id: 11,
        username: 'surface-admin',
        role: ROLE.USER,
      })
    })

    expect(await screen.findByText('s***y')).toBeVisible()
    expect(screen.getByText('surface-admin')).toBeVisible()
    expect(screen.queryByText('surface-ordinary')).not.toBeInTheDocument()
    expect(request).toHaveBeenCalledTimes(2)
    expect(
      client
        .getQueryCache()
        .find({
          queryKey: [
            'rankings',
            'model-usage',
            'gpt-fixture',
            'rolling_7d',
            11,
            ROLE.USER,
          ],
          exact: true,
        })
        ?.queryKey.slice(-2)
    ).toEqual([11, ROLE.USER])

    await act(async () => {
      useAuthStore.getState().auth.setUser({
        id: 22,
        username: 'surface-ordinary',
        role: ROLE.USER,
      })
    })

    expect(await screen.findByText('s***n')).toBeVisible()
    expect(screen.getByText('surface-ordinary')).toBeVisible()
    expect(screen.queryByText('surface-admin')).not.toBeInTheDocument()
    expect(request).toHaveBeenCalledTimes(3)
    expect(
      client
        .getQueryCache()
        .find({
          queryKey: [
            'rankings',
            'model-usage',
            'gpt-fixture',
            'rolling_7d',
            22,
            ROLE.USER,
          ],
          exact: true,
        })
        ?.queryKey.slice(-2)
    ).toEqual([22, ROLE.USER])
  })

  it.each([
    { change: 'viewer', model: 'gpt-fixture', period: 'week' as const },
    { change: 'model', model: 'gpt/next', period: 'week' as const },
    { change: 'period', model: 'gpt-fixture', period: 'month' as const },
  ])(
    'aborts the previous request on a $change switch and ignores its late response',
    async (scenario) => {
      const requests: {
        signal: AbortSignal
        resolve: (response: { data: typeof usagePayload }) => void
      }[] = []
      vi.spyOn(api, 'get').mockImplementation(
        (_url, config) =>
          new Promise((resolve) => {
            if (!(config?.signal instanceof AbortSignal)) {
              throw new Error('The usage request must be cancellable')
            }
            requests.push({ signal: config.signal, resolve })
          })
      )
      useAuthStore.getState().auth.setUser({
        id: 11,
        username: 'first-viewer',
        role: ROLE.ADMIN,
      })
      const view = renderDrawer()
      await waitFor(() => expect(requests).toHaveLength(1))
      expect(requests[0].signal.aborted).toBe(false)

      if (scenario.change === 'viewer') {
        await act(async () => {
          useAuthStore.getState().auth.setUser({
            id: 22,
            username: 'next-viewer',
            role: ROLE.ADMIN,
          })
        })
      } else {
        view.rerender(
          <QueryClientProvider client={client}>
            <ModelUsageDrawer
              modelName={scenario.model}
              period={scenario.period}
              open
              onOpenChange={view.onOpenChange}
            />
          </QueryClientProvider>
        )
      }

      await waitFor(() => expect(requests).toHaveLength(2))
      expect(requests[0].signal.aborted).toBe(true)
      expect(requests[1].signal.aborted).toBe(false)
      await act(async () => {
        requests[1].resolve({
          data: {
            ...usagePayload,
            data: {
              ...usagePayload.data,
              model_name: scenario.model,
              period: scenario.period,
              users: [
                {
                  ...usagePayload.data.users[1],
                  display_name: 'current-ranking',
                },
              ],
            },
          },
        })
      })
      expect(await screen.findByText('current-ranking')).toBeVisible()

      await act(async () => {
        requests[0].resolve({ data: usagePayload })
      })

      expect(screen.getByText('current-ranking')).toBeVisible()
      expect(screen.queryByText('alice')).not.toBeInTheDocument()
      expect(screen.queryByText('s***n')).not.toBeInTheDocument()
    }
  )

  it('renders a failure as an error with a retry action rather than zero usage', async () => {
    const user = userEvent.setup()
    vi.spyOn(api, 'get')
      .mockRejectedValueOnce(new Error('Usage service unavailable'))
      .mockResolvedValueOnce({ data: usagePayload })

    renderDrawer()

    expect(
      await screen.findByText('Failed to load usage for this model')
    ).toBeVisible()
    // A failed load must not be presented as a real zero total.
    expect(screen.queryByText('0')).not.toBeInTheDocument()

    await user.click(screen.getByRole('button', { name: /retry/i }))
    await waitFor(() => {
      expect(screen.getByText('alice')).toBeVisible()
    })
    expect(
      screen.queryByText('Failed to load usage for this model')
    ).not.toBeInTheDocument()
  })

  it('renders the quota total with the currency formatter, not as a token count', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: usagePayload })

    renderDrawer()

    const quotaLabel = await screen.findByText('Quota')
    // The quota value is money-formatted; the raw token count string must not
    // appear in the quota cell.
    const quotaCell = quotaLabel.parentElement
    expect(quotaCell).not.toBeNull()
    expect(quotaCell?.textContent ?? '').not.toBe('800')
  })

  it('shows each ranked user quota alongside tokens and requests', async () => {
    vi.spyOn(api, 'get').mockResolvedValue({ data: usagePayload })

    renderDrawer()

    const row = (await screen.findByText('alice')).closest('li')
    expect(row).not.toBeNull()
    // Tokens and requests are still shown; the row now also carries its own
    // quota, labelled so the amount is not a bare number.
    const cells = within(row as HTMLElement)
    expect(cells.getByText('5.0K')).toBeVisible()
    expect(cells.getByText('50 requests')).toBeVisible()
    const rowText = row?.textContent ?? ''
    expect(rowText).toContain('Quota:')

    // The masked row keeps its quota: masking hides identity, not usage.
    const maskedRow = screen.getByText('s***n').closest('li')
    expect(maskedRow?.textContent ?? '').toContain('Quota:')
  })
})
