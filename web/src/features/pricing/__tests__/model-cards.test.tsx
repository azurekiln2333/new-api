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
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createJSONStorage } from 'zustand/middleware'

import { api, type ApiRequestConfig } from '@/lib/api'
import {
  DEFAULT_CURRENCY_CONFIG,
  useSystemConfigStore,
} from '@/stores/system-config-store'

import { CachedPriceCell } from '../components/cached-price-cell'
import { ModelCard } from '../components/model-card'
import { ModelCardGrid } from '../components/model-card-grid'
import { useFilters } from '../hooks/use-filters'
import type { PricingModel } from '../types'

function pricingModel(overrides: Partial<PricingModel> = {}): PricingModel {
  return {
    id: 1,
    model_name: 'example-model',
    quota_type: 0,
    model_ratio: 1,
    completion_ratio: 3,
    enable_groups: ['default', 'premium'],
    group_ratio: { default: 1, premium: 3 },
    ...overrides,
  }
}

function FilteredModelCards({ models }: { models: PricingModel[] }) {
  const { filteredModels } = useFilters(models)
  return <ModelCardGrid models={filteredModels} onModelClick={() => {}} />
}

let queryClient: QueryClient
const originalStorage = useSystemConfigStore.persist.getOptions().storage
beforeEach(() => {
  const storage = new Map<string, string>()
  vi.stubGlobal('localStorage', {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
    clear: () => storage.clear(),
    key: (index: number) => [...storage.keys()][index] ?? null,
    get length() {
      return storage.size
    },
  })
  useSystemConfigStore.persist.setOptions({
    storage: createJSONStorage(() => localStorage),
  })
  useSystemConfigStore.getState().setConfig({
    currency: { ...DEFAULT_CURRENCY_CONFIG, quotaDisplayType: 'USD' },
  })
  queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false, gcTime: 0 } },
  })
})
afterEach(() => {
  queryClient.clear()
  useSystemConfigStore
    .getState()
    .setConfig({ currency: { ...DEFAULT_CURRENCY_CONFIG } })
  vi.useRealTimers()
  vi.unstubAllGlobals()
  useSystemConfigStore.persist.setOptions({ storage: originalStorage })
})

describe('model cards', () => {
  it('shows separate generic and image cache prices including a free image cache', () => {
    render(
      <CachedPriceCell
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 0 + c * 30)',
        })}
        options={{ tokenUnit: 'M' }}
      />
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      '$1.25'
    )
    expect(screen.getByText('Image Cache').parentElement).toHaveTextContent(
      '$0'
    )
  })
  it('shows fixed prices per request in both token display units', () => {
    const model = pricingModel({
      billing_mode: 'tiered_expr',
      billing_expr: 'tier("request", fixed(0.01))',
    })
    const { rerender } = render(
      <ModelCard model={model} onClick={vi.fn()} tokenUnit='K' />
    )
    expect(screen.getByText('$0.01')).toBeVisible()
    expect(screen.getByText('/ request')).toBeVisible()
    rerender(<ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('$0.01')).toBeVisible()
    expect(screen.queryByText('/ 1M')).not.toBeInTheDocument()
  })
  it('updates the current time tier at a minute boundary and after returning to the page', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T08:59:59+08:00'))
    const model = pricingModel({
      billing_mode: 'tiered_expr',
      billing_expr:
        'hour("Asia/Shanghai") >= 9 && hour("Asia/Shanghai") < 12 ? tier("peak", p * 3 + c * 9) : tier("off_peak", p * 1.5 + c * 4.5)',
    })
    render(<ModelCard model={model} onClick={vi.fn()} tokenUnit='M' />)
    expect(screen.getByText('Current period price')).toBeVisible()
    expect(screen.getByText('$1.5')).toBeVisible()
    act(() => vi.advanceTimersByTime(1000))
    expect(screen.getByText('$3')).toBeVisible()
    act(() => {
      vi.setSystemTime(new Date('2026-09-07T12:00:00+08:00'))
      fireEvent(document, new Event('visibilitychange'))
    })
    expect(screen.getByText('$1.5')).toBeVisible()
  })

  it('copies the complete long model name without opening details', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    const name = 'provider/model-with-a-long-name-and-a-version-suffix-20260906'
    render(
      <ModelCard model={pricingModel({ model_name: name })} onClick={onClick} />
    )
    expect(screen.getByRole('heading', { name })).toHaveAttribute('title', name)
    await user.click(screen.getByRole('button', { name: 'Copy model name' }))
    expect(await navigator.clipboard.readText()).toBe(name)
    expect(onClick).not.toHaveBeenCalled()
    await user.click(screen.getByRole('button', { name: 'Details' }))
    expect(onClick).toHaveBeenCalledOnce()
    expect(onClick).toHaveBeenCalledWith(name)
  })

  it('shows five gray status slots when metrics are unavailable', () => {
    render(<ModelCard model={pricingModel()} onClick={vi.fn()} />)
    const metrics = screen.getByLabelText('Performance')
    expect(within(metrics).getByText('—s')).toBeVisible()
    expect(within(metrics).getByText('—t/s')).toBeVisible()
    const statusStrip = within(metrics).getByRole('img', {
      name: 'No performance data available',
    })
    expect(statusStrip.children).toHaveLength(5)
    for (const slot of statusStrip.children) {
      expect(slot).toHaveClass('bg-muted-foreground/20')
    }
    expect(screen.getByText('No description available.')).toBeVisible()
    expect(screen.getByRole('button', { name: 'Details' })).toBeEnabled()
  })

  it('gives narrow cards full-width prices and metrics regardless of the viewport width', () => {
    render(
      <ModelCard
        model={pricingModel({
          description: 'A supplied model description',
          vendor_name: 'Example provider',
          supported_endpoint_types: ['openai-response'],
          tags: 'chat,reasoning',
          cache_ratio: 0,
        })}
        onClick={vi.fn()}
        perf={{ avg_latency_ms: 1200, avg_tps: 42, success_rate: 99.8 }}
      />
    )
    const pricing = screen.getByRole('group', { name: 'Pricing' })
    expect(within(pricing).getByText('Input')).toBeVisible()
    expect(within(pricing).getByText('Output')).toBeVisible()
    expect(within(pricing).getByText('Cached')).toBeVisible()
    const metadata = screen.getByRole('group', { name: 'Model metadata' })
    expect(within(metadata).getByText('Example provider')).toBeVisible()
    expect(within(metadata).getByText('Token-based')).toBeVisible()
    expect(within(metadata).getByText('openai-response')).toBeVisible()
    const description = screen.getByText('A supplied model description')
    expect(description).toHaveClass('line-clamp-1', 'sm:line-clamp-2')
    const heading = screen.getByRole('heading', { name: 'example-model' })
    const details = screen.getByRole('button', { name: 'Details' })
    const copy = screen.getByRole('button', { name: 'Copy model name' })
    const header = heading.closest('[data-slot="card-header"]')
    const card = heading.closest('[data-slot="card"]')
    expect(header).toContainElement(details)
    expect(header).toContainElement(copy)
    expect(header).toHaveClass(
      'grid',
      'grid-cols-[auto_minmax(0,1fr)_auto]',
      'items-start'
    )
    expect(details.parentElement).toHaveClass('shrink-0')
    expect(copy.textContent).toBe('')
    expect(heading).toHaveClass('truncate')
    expect(pricing.parentElement).toBe(header)
    expect(pricing).toHaveClass(
      'col-span-full',
      'flex',
      'flex-wrap',
      'items-baseline',
      '@min-[360px]/model-card:col-span-2',
      '@min-[360px]/model-card:col-start-2'
    )
    expect(card).toHaveClass(
      '@container/model-card',
      'p-3',
      'sm:p-5',
      'gap-0',
      'border',
      'ring-0'
    )
    const performance = screen.getByRole('group', { name: 'Performance' })
    expect(metadata.parentElement).toContainElement(performance)
    expect(metadata.parentElement).toHaveClass(
      'grid-cols-1',
      '@min-[360px]/model-card:grid-cols-[minmax(0,1fr)_auto]'
    )
    expect(metadata.parentElement).not.toHaveClass(
      'min-[460px]:grid-cols-[minmax(0,1fr)_auto]'
    )
    expect(performance).toHaveClass(
      'w-full',
      'border-t',
      '@min-[360px]/model-card:border-t-0',
      '@min-[360px]/model-card:w-40'
    )
    expect(performance).not.toHaveClass('min-[460px]:w-40')
    expect(within(performance).getByText('Latency')).toHaveClass(
      'text-muted-foreground'
    )
    expect(within(performance).getByText('1.20s')).toHaveClass(
      'text-muted-foreground'
    )
    const sections = [
      screen.getByRole('heading', { name: 'example-model' }),
      screen.getByRole('button', { name: 'Details' }),
      screen.getByRole('button', { name: 'Copy model name' }),
      pricing,
      description,
      screen.getByRole('group', { name: 'Tags' }),
      metadata,
      screen.getByRole('group', { name: 'Performance' }),
    ]
    for (let index = 1; index < sections.length; index += 1) {
      expect(
        sections[index - 1].compareDocumentPosition(sections[index]) &
          Node.DOCUMENT_POSITION_FOLLOWING
      ).toBeTruthy()
    }
  })

  it('uses configured theme radius tokens for the card, icon and actions', () => {
    render(<ModelCard model={pricingModel()} onClick={vi.fn()} />)
    const card = screen
      .getByRole('heading', { name: 'example-model' })
      .closest('[data-slot="card"]')
    const icon = screen.getByText('E').parentElement
    expect(card).toHaveClass('rounded-xl')
    expect(icon).toHaveClass('rounded-lg', 'sm:rounded-xl')
    const controls = [
      card,
      icon,
      screen.getByRole('button', { name: 'Details' }),
      screen.getByRole('button', { name: 'Copy model name' }),
    ]
    for (const control of controls) {
      expect(control).not.toHaveAttribute('style')
      expect(control?.className).not.toMatch(/rounded-\[/)
    }
  })

  it('formats supplied context in the current interface language', async () => {
    i18next.addResourceBundle('zhCN', 'translation', { Context: 'Context' })
    i18next.addResourceBundle('zhTW', 'translation', { Context: 'Context' })
    try {
      render(
        <ModelCard
          model={pricingModel({ context_length: 128000 })}
          onClick={vi.fn()}
        />
      )
      for (const [language, expected] of [
        ['en', '128K tokens'],
        ['zhCN', '12.8万 tokens'],
        ['zhTW', '12.8萬 tokens'],
      ]) {
        await act(() => i18next.changeLanguage(language))
        expect(
          within(
            screen.getByRole('group', { name: 'Model metadata' })
          ).getByText(expected)
        ).toBeVisible()
      }
    } finally {
      await act(() => i18next.changeLanguage('en'))
      i18next.removeResourceBundle('zhCN', 'translation')
      i18next.removeResourceBundle('zhTW', 'translation')
    }
  })

  it.each([undefined, 0, -1, Number.NaN, Number.POSITIVE_INFINITY])(
    'omits context metadata when context is absent or invalid: %s',
    (context_length) => {
      render(
        <ModelCard model={pricingModel({ context_length })} onClick={vi.fn()} />
      )
      expect(screen.queryByText('Context')).not.toBeInTheDocument()
    }
  )

  it('opens model details from the compact status strip by keyboard and pointer', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    render(
      <ModelCard
        model={pricingModel()}
        onClick={onClick}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 99.8,
          recent_success_series: [
            { ts: 3600, success_rate: 100 },
            { ts: 18000, success_rate: 0 },
          ],
        }}
      />
    )
    const trigger = screen.getByRole('button', { name: 'Success rate: 99.80%' })
    await user.tab()
    expect(screen.getByRole('button', { name: 'Details' })).toHaveFocus()
    await user.tab()
    expect(
      screen.getByRole('button', { name: 'Copy model name' })
    ).toHaveFocus()
    await user.tab()
    expect(trigger).toHaveFocus()
    expect(onClick).not.toHaveBeenCalled()
    expect(screen.queryByRole('tooltip')).not.toBeInTheDocument()
    await user.keyboard('{Enter}')
    expect(onClick).toHaveBeenLastCalledWith('example-model')
    await user.click(trigger)
    expect(onClick).toHaveBeenCalledTimes(2)
  })

  it('uses fixed spacing between available status samples', () => {
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 50,
          recent_success_series: [
            { ts: 3600, success_rate: 100 },
            { ts: 18000, success_rate: 0 },
          ],
        }}
      />
    )
    const statusStrip = screen.getByRole('img', {
      name: 'Success rate',
    })
    expect(statusStrip).toHaveClass('w-11', 'grid-cols-5', 'gap-0.5')
    expect(statusStrip.children).toHaveLength(5)
    expect(statusStrip).not.toHaveClass('justify-between')
  })

  it('shows server history for idle models while preserving the current window metrics', async () => {
    const request = vi
      .spyOn(api, 'get')
      .mockImplementation(async (_url, config?: ApiRequestConfig) => {
        if (config?.params?.recent_model) {
          return {
            data: {
              success: true,
              data: {
                models: ['active-model', 'idle-model'].map((model_name) => ({
                  model_name,
                  avg_latency_ms: 5000,
                  avg_tps: 2,
                  success_rate: 50,
                })),
                recent_success_series: {
                  'active-model': [{ ts: 3600, success_rate: 100 }],
                  'idle-model': [
                    { ts: 3600, success_rate: 0 },
                    { ts: 7200, success_rate: 100 },
                  ],
                },
              },
            },
          }
        }
        return {
          data: {
            success: true,
            data: {
              models: [
                {
                  model_name: 'active-model',
                  avg_latency_ms: 1200,
                  avg_tps: 42,
                  success_rate: 99.8,
                },
              ],
            },
          },
        }
      })
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid
          models={[
            pricingModel({ model_name: 'active-model' }),
            pricingModel({ id: 2, model_name: 'idle-model' }),
          ]}
          onModelClick={vi.fn()}
        />
      </QueryClientProvider>
    )
    await screen.findByTitle('Success rate: 99.80%')
    expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
      params: { hours: 24, recent_model: ['active-model', 'idle-model'] },
      paramsSerializer: { indexes: null },
      signal: expect.any(AbortSignal),
    })
    const [active, idle] = screen.getAllByLabelText('Performance')
    expect(within(active).getByText('1.20s')).toBeVisible()
    await within(idle).findByRole('img', { name: 'Success rate' })
    expect(
      within(active).getByRole('img', { name: 'Success rate' }).children[0]
    ).toHaveClass('bg-emerald-500')
    const samples = within(idle).getByRole('img', {
      name: 'Success rate',
    }).children
    expect(samples).toHaveLength(5)
    expect(samples[0]).toHaveClass('bg-red-500')
    expect(samples[1]).toHaveClass('bg-emerald-500')
    for (const slot of [...samples].slice(2)) {
      expect(slot).toHaveClass('bg-muted-foreground/20')
    }
    expect(within(idle).getByText('—s')).toBeVisible()
    expect(within(idle).getByText('—t/s')).toBeVisible()
    expect(
      within(idle).getByRole('button', { name: 'Success rate: —' })
    ).toBeEnabled()
  })

  it('keeps group, endpoint and tag overflow counts with their own metadata', () => {
    const groups = ['default-with-a-long-group-name', 'premium', 'internal']
    const endpoints = ['openai-response', 'openai', 'claude', 'gemini', 'jina']
    const tags = [
      'video-generation',
      'high-resolution',
      'fast',
      'batch',
      'hd',
      'pro',
    ]
    render(
      <ModelCard
        model={pricingModel({
          enable_groups: groups,
          supported_endpoint_types: endpoints,
          tags: tags.join(','),
        })}
        onClick={vi.fn()}
      />
    )

    const groupField = screen.getByText('Groups').parentElement
    const endpointField = screen.getByText('Endpoints').parentElement
    if (!groupField || !endpointField) {
      throw new Error('Expected labeled group and endpoint fields')
    }
    const tagField = screen.getByRole('group', { name: 'Tags' })
    expect(within(groupField).getByText(groups[0])).toBeVisible()
    expect(within(groupField).getByText('+2')).toHaveAttribute(
      'title',
      groups.slice(1).join(', ')
    )
    expect(
      within(endpointField).getByText('openai-response, openai')
    ).toHaveAttribute('title', endpoints.join(', '))
    expect(within(endpointField).getByText('+3')).toBeVisible()
    expect(
      within(tagField).getByText('video-generation, high-resolution')
    ).toHaveAttribute('title', tags.join(', '))
    expect(within(tagField).getByText('+4')).toBeVisible()
    expect(
      within(screen.getByRole('group', { name: 'Model metadata' })).getByText(
        'Token-based'
      )
    ).toBeVisible()
  })

  it('omits metadata fields when the model has no groups, endpoints or tags', () => {
    render(
      <ModelCard
        model={pricingModel({ enable_groups: [] })}
        onClick={vi.fn()}
      />
    )
    expect(screen.queryByText('Groups')).not.toBeInTheDocument()
    expect(screen.queryByText('Endpoints')).not.toBeInTheDocument()
    expect(screen.queryByText('Provider')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Tags' })
    ).not.toBeInTheDocument()
  })

  it.each([
    { success_rate: 0, expected: '0.00%' },
    { success_rate: 99.8, expected: '99.80%' },
    { success_rate: Number.NaN, expected: '—' },
    { success_rate: -1, expected: '—' },
    { success_rate: 101, expected: '—' },
    { success_rate: Number.POSITIVE_INFINITY, expected: '—' },
  ])(
    'shows $expected for the reported request success rate $success_rate',
    ({ success_rate, expected }) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{ avg_latency_ms: 1200, avg_tps: 42, success_rate }}
        />
      )
      const metrics = screen.getByLabelText('Performance')
      const trigger = within(metrics).getByRole('button', {
        name: `Success rate: ${expected}`,
      })
      expect(trigger).toHaveAttribute('title', `Success rate: ${expected}`)
      expect(within(metrics).getByText('Status')).toBeVisible()
      expect(within(metrics).getByText('1.20s')).toBeVisible()
      expect(within(metrics).getByText('42.0t/s')).toBeVisible()
    }
  )

  it.each([0, -1, Number.NaN, Number.POSITIVE_INFINITY])(
    'shows unknown latency and throughput for invalid reported metrics: %s',
    (value) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{ avg_latency_ms: value, avg_tps: value, success_rate: 100 }}
        />
      )
      const metrics = screen.getByRole('group', { name: 'Performance' })
      expect(within(metrics).getByText('—s')).toBeVisible()
      expect(within(metrics).getByText('—t/s')).toBeVisible()
      expect(within(metrics).getByTitle('Success rate: 100.00%')).toBeVisible()
    }
  )

  it('keeps group and recharge pricing correct when changing the token unit, including a free cache price', () => {
    const props = {
      model: pricingModel({ cache_ratio: 0 }),
      onClick: vi.fn(),
      selectedGroup: 'premium',
      showRechargePrice: true,
      priceRate: 3,
      usdExchangeRate: 6,
    }
    const { rerender } = render(<ModelCard {...props} tokenUnit='M' />)
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$3\s*\/\s*1M/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$9\s*\/\s*1M/
    )
    expect(screen.getByText('Cached').parentElement).toHaveTextContent(
      /\$0\s*\/\s*1M/
    )
    rerender(<ModelCard {...props} tokenUnit='K' />)
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.003\s*\/\s*1K/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.009\s*\/\s*1K/
    )
    expect(screen.getByText('Cached').parentElement).toHaveTextContent(
      /\$0\s*\/\s*1K/
    )
  })

  it('shows a per-request price with the selected group and recharge multiplier without a token unit', () => {
    render(
      <ModelCard
        model={pricingModel({ quota_type: 1, model_price: 0.4 })}
        onClick={vi.fn()}
        selectedGroup='premium'
        showRechargePrice
        priceRate={3}
        usdExchangeRate={6}
        tokenUnit='K'
      />
    )
    expect(screen.getByText(/\$0.6/)).toHaveTextContent(/\$0.6\s*\/\s*request/)
    expect(screen.queryByText(/1K|1M/)).not.toBeInTheDocument()
    expect(screen.getAllByText('Per Request')).toHaveLength(1)
    expect(screen.queryByText('Per-request')).not.toBeInTheDocument()
  })

  it('preserves expression prices and makes the selected token unit explicit', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 3 + c * 15)',
        })}
        onClick={vi.fn()}
        tokenUnit='K'
        selectedGroup='premium'
        showRechargePrice
        priceRate={3}
        usdExchangeRate={6}
      />
    )
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.0045\s*\/\s*1K/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.0225\s*\/\s*1K/
    )
  })

  it('shows the cache read price of an expression model after its input and output prices', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", p * 0.15 + c * 0.6 + cr * 0.003)',
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getByText('Input').parentElement).toHaveTextContent(
      /\$0.15\s*\/\s*1M/
    )
    expect(screen.getByText('Output').parentElement).toHaveTextContent(
      /\$0.6\s*\/\s*1M/
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      /\$0.003\s*\/\s*1M/
    )
  })

  it('shows the cache read price once when a plugin provider already lists it as a main price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_plugin_variants: [
            {
              plugin_key: 'alpha',
              plugin_name: 'Alpha',
              billing_mode: 'tiered_expr',
              billing_expr: 'tier("base", p * 1 + c * 2 + cr * 0.5)',
              billing_usage_schema: {},
            },
          ],
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getAllByText('Cache Read')).toHaveLength(1)
  })

  it('shows the cache read price of an expression model that prices nothing else', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", cr * 0.5)',
        })}
        onClick={vi.fn()}
        tokenUnit='M'
        selectedGroup='default'
      />
    )
    expect(screen.getByText('Cache Read').parentElement).toHaveTextContent(
      /\$0.5\s*\/\s*1M/
    )
  })

  it('keeps task price ranges in their actual usage unit instead of the selected token unit', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'u("mode") == "pro" ? tier("pro", u("seconds") * 0.8) : tier("std", u("seconds") * 0.4)',
          billing_usage_schema: {
            seconds: { type: 'number', unit: 'second' },
            mode: { enum: ['std', 'pro'] },
          },
        })}
        onClick={vi.fn()}
        tokenUnit='K'
      />
    )
    expect(screen.getByText(/0.4.*0.8/)).toHaveTextContent(/0.4 – \$0.8/)
    expect(screen.getByText(/^\/\s*s$/)).toBeVisible()
    expect(screen.queryByText(/1K|1M/)).not.toBeInTheDocument()
  })

  it('hides a task usage price left at zero while another usage price is set', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", u("count") * 0 + u("seconds") * 0.7)',
          billing_usage_schema: {
            count: {
              type: 'number',
              unit: 'count',
              description: { en: 'Per-task price' },
            },
            seconds: {
              type: 'number',
              unit: 'second',
              description: { en: 'Video generation unit price' },
            },
          },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText('Video generation unit price')).toBeVisible()
    expect(screen.queryByText('Per-task price')).not.toBeInTheDocument()
  })

  it('does not show the tier name of a single-tier task price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: 'tier("base", u("seconds") * 0.4)',
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText(/^\$0\.4$/)).toBeVisible()
    expect(screen.queryByText('(base)')).not.toBeInTheDocument()
  })

  it('shows the unconfigured usage message without inventing a token price', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(
      screen.getByText('Usage-based billing · price not configured')
    ).toBeVisible()
    expect(screen.queryByText('Input')).not.toBeInTheDocument()
  })

  it('shows a spaced task token range with its unit when an example price is present', () => {
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr:
            'u("mode") == "pro" ? tier("pro", u("tokens") * 70 / 1000000) : tier("std", u("tokens") * 42 / 1000000)',
          billing_usage_schema: {
            tokens: { type: 'number', unit: 'token' },
            mode: { enum: ['std', 'pro'] },
          },
          billing_usage_examples: [
            { label: '480p · 5s', facts: { tokens: 48000, mode: 'std' } },
          ],
        })}
        onClick={vi.fn()}
        tokenUnit='K'
      />
    )
    expect(screen.getByText('$42 – $70').parentElement).toHaveTextContent(
      '$42 – $70 / 1M token'
    )
    expect(screen.getByText(/480p · 5s ≈/)).toBeVisible()
  })

  it('keeps an unrecognized expression visible with the special billing message', () => {
    const expression =
      'u("seconds") > 30 ? tier("long", u("seconds") * 0.3) : tier("short", u("seconds") * 0.4)'
    render(
      <ModelCard
        model={pricingModel({
          billing_mode: 'tiered_expr',
          billing_expr: expression,
          billing_usage_schema: { seconds: { type: 'number', unit: 'second' } },
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText('Special billing expression')).toBeVisible()
    expect(screen.getByText(expression)).toBeVisible()
  })

  it('keeps browsing and missing metric values available after the metrics request fails', async () => {
    const request = vi
      .spyOn(api, 'get')
      .mockRejectedValue(new Error('metrics unavailable'))
    const onModelClick = vi.fn()
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid models={[pricingModel()]} onModelClick={onModelClick} />
      </QueryClientProvider>
    )
    await waitFor(() =>
      expect(
        queryClient.getQueryState([
          'perf-metrics-summary',
          24,
          ['example-model'],
        ])?.status
      ).toBe('error')
    )
    expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
      params: { hours: 24, recent_model: ['example-model'] },
      paramsSerializer: { indexes: null },
      signal: expect.any(AbortSignal),
    })
    const metrics = screen.getByLabelText('Performance')
    expect(within(metrics).getByText('—s')).toBeVisible()
    expect(within(metrics).getByText('—t/s')).toBeVisible()
    const slots = within(metrics).getByRole('img', {
      name: 'No performance data available',
    }).children
    expect(slots).toHaveLength(5)
    for (const slot of slots) {
      expect(slot).toHaveClass('bg-muted-foreground/20')
    }
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Details' }))
    expect(onModelClick).toHaveBeenCalledWith('example-model')
  })

  it('paginates the model cards and disables navigation at both boundaries', async () => {
    const request = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { models: [] } },
    })
    const models = Array.from({ length: 21 }, (_, index) =>
      pricingModel({ id: index + 1, model_name: `model-${index + 1}` })
    )
    const user = userEvent.setup()
    render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid models={models} onModelClick={vi.fn()} />
      </QueryClientProvider>
    )
    expect(screen.getByRole('button', { name: 'Previous page' })).toBeDisabled()
    expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(20)
    expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
      params: {
        hours: 24,
        recent_model: models.slice(0, 20).map((model) => model.model_name),
      },
      paramsSerializer: { indexes: null },
      signal: expect.any(AbortSignal),
    })
    await user.click(screen.getByRole('button', { name: 'Next page' }))
    expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(1)
    expect(screen.getByRole('heading', { name: 'model-21' })).toBeVisible()
    expect(request).toHaveBeenLastCalledWith('/api/perf-metrics/summary', {
      params: { hours: 24, recent_model: ['model-21'] },
      paramsSerializer: { indexes: null },
      signal: expect.any(AbortSignal),
    })
    expect(screen.getByRole('button', { name: 'Next page' })).toBeDisabled()
    await user.click(screen.getByRole('button', { name: 'Previous page' }))
    expect(screen.getByRole('heading', { name: 'model-1' })).toBeVisible()
  })

  it.each([
    ['success-rate-high', 'model-21', '20.00%'],
    ['success-rate-low', 'model-02', '1.00%'],
  ])(
    'sorts all filtered models by %s before paginating',
    async (sort, first, firstRate) => {
      const models = Array.from({ length: 22 }, (_, index) =>
        pricingModel({
          id: index + 1,
          model_name: `model-${String(index + 1).padStart(2, '0')}`,
          enable_groups: index === 21 ? ['private'] : ['default'],
        })
      )
      const request = vi
        .spyOn(api, 'get')
        .mockImplementation(async (_url, config?: ApiRequestConfig) => {
          const recent = Boolean(config?.params?.recent_model)
          return {
            data: {
              success: true,
              data: {
                models: (recent ? models : models.slice(1)).map(
                  (model, index) => ({
                    model_name: model.model_name,
                    avg_latency_ms: recent ? 5000 : 1000,
                    avg_tps: recent ? 2 : 10,
                    success_rate: recent ? 100 - index : index + 1,
                  })
                ),
                recent_success_series: recent
                  ? Object.fromEntries(
                      models.map((model) => [
                        model.model_name,
                        [{ ts: 3600, success_rate: 100 }],
                      ])
                    )
                  : undefined,
              },
            },
          }
        })
      const root = createRootRoute()
      const pricing = createRoute({
        getParentRoute: () => root,
        path: '/pricing/',
        validateSearch: (search) => search,
        component: () => <FilteredModelCards models={models} />,
      })
      const router = createRouter({
        routeTree: root.addChildren([pricing]),
        history: createMemoryHistory({
          initialEntries: [`/pricing/?sort=${sort}&group=default`],
        }),
      })
      render(
        <QueryClientProvider client={queryClient}>
          <RouterProvider router={router} />
        </QueryClientProvider>
      )
      await waitFor(() =>
        expect(
          screen.getAllByRole('heading', { level: 3 })[0]
        ).toHaveTextContent(first)
      )
      const firstMetrics = screen.getAllByRole('group', {
        name: 'Performance',
      })[0]
      expect(
        within(firstMetrics).getByRole('button', {
          name: `Success rate: ${firstRate}`,
        })
      ).toBeVisible()
      expect(within(firstMetrics).getByText('1.00s')).toBeVisible()
      expect(within(firstMetrics).getByText('10.0t/s')).toBeVisible()
      expect(request).toHaveBeenCalledWith('/api/perf-metrics/summary', {
        params: { hours: 24, recent_model: undefined },
        paramsSerializer: { indexes: null },
        signal: expect.any(AbortSignal),
      })
      expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(20)
      expect(
        screen.queryByRole('heading', { name: 'model-22' })
      ).not.toBeInTheDocument()
      expect(
        screen.queryByRole('heading', { name: 'model-01' })
      ).not.toBeInTheDocument()
      await userEvent
        .setup()
        .click(screen.getByRole('button', { name: 'Next page' }))
      expect(screen.getAllByRole('heading', { level: 3 })).toHaveLength(1)
      expect(screen.getByRole('heading', { name: 'model-01' })).toBeVisible()
      expect(
        screen.getByRole('button', { name: 'Success rate: —' })
      ).toBeVisible()
      expect(screen.getByText('—s')).toBeVisible()
      await waitFor(() =>
        expect(
          screen.getByRole('img', { name: 'Success rate' }).children[0]
        ).toHaveClass('bg-emerald-500')
      )
      expect(
        screen.getByRole('button', { name: 'Success rate: —' })
      ).toBeVisible()
    }
  )

  it('cancels an unfinished performance request when leaving the card view', async () => {
    const request = vi
      .spyOn(api, 'get')
      .mockImplementation(() => new Promise(() => {}))
    const { unmount } = render(
      <QueryClientProvider client={queryClient}>
        <ModelCardGrid models={[pricingModel()]} onModelClick={vi.fn()} />
      </QueryClientProvider>
    )
    await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
    const signals = request.mock.calls.map((call) => call[1]?.signal)
    for (const signal of signals) {
      expect(signal).toBeInstanceOf(AbortSignal)
      expect(signal?.aborted).toBe(false)
    }
    unmount()
    for (const signal of signals) expect(signal?.aborted).toBe(true)
  })

  it.each([1, 2, 3, 4, 5, 6])(
    'lets the final row grow across the available width with %i model cards',
    (count) => {
      const models = Array.from({ length: count }, (_, index) =>
        pricingModel({ id: index + 1, model_name: `model-${index + 1}` })
      )
      queryClient.setQueryData(
        ['perf-metrics-summary', 24, models.map((model) => model.model_name)],
        { success: true, data: { models: [] } }
      )
      queryClient.setQueryData(['perf-metrics-summary', 24], {
        success: true,
        data: { models: [] },
      })
      render(
        <QueryClientProvider client={queryClient}>
          <ModelCardGrid models={models} onModelClick={vi.fn()} />
        </QueryClientProvider>
      )
      const cards = screen
        .getAllByRole('heading', { level: 3 })
        .map((heading) => heading.closest('[data-slot="card"]'))
      const grid = cards[0]?.parentElement
      expect(grid?.children).toHaveLength(count)
      expect(grid).toHaveClass(
        'flex',
        'flex-wrap',
        '[&>*]:grow',
        '[&>*]:basis-full',
        'md:[&>*]:basis-[calc((100%_-_1rem)/2)]',
        'xl:[&>*]:basis-[calc((100%_-_2rem)/3)]'
      )
      for (const card of cards) {
        expect(card?.parentElement).toBe(grid)
      }
    }
  )

  it('fills the first slots chronologically and leaves the remaining slots gray', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T12:00:00.000Z'))
    const currentHourStart = Math.floor(Date.now() / 1000 / 3600) * 3600

    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 100,
          window_start: currentHourStart - 23 * 3600,
          recent_success_series: [
            { ts: currentHourStart, success_rate: 100 },
            { ts: currentHourStart - 5 * 3600, success_rate: 80 },
            { ts: currentHourStart - 3 * 3600, success_rate: 0 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(5)
    expect(spans[0]).toHaveClass('bg-amber-500')
    expect(spans[1]).toHaveClass('bg-red-500')
    expect(spans[2]).toHaveClass('bg-emerald-500')
    expect(spans[3]).toHaveClass('bg-muted-foreground/20')
    expect(spans[4]).toHaveClass('bg-muted-foreground/20')
    vi.useRealTimers()
  })

  it('skips invalid samples without inserting gaps or dropping a zero success rate', () => {
    const windowStart = Date.parse('2026-09-07T00:00:00.000Z') / 1000
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 50,
          window_start: windowStart,
          recent_success_series: [
            { ts: windowStart, success_rate: 100 },
            { ts: windowStart + 3600, success_rate: Number.NaN },
            { ts: windowStart + 2 * 3600, success_rate: -1 },
            { ts: windowStart + 3 * 3600, success_rate: 101 },
            {
              ts: windowStart + 4 * 3600,
              success_rate: Number.POSITIVE_INFINITY,
            },
            { ts: windowStart + 5 * 3600, success_rate: 0 },
            { ts: Number.NaN, success_rate: 100 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    expect(spans).toHaveLength(5)
    expect(spans[0]).toHaveClass('bg-emerald-500')
    expect(spans[1]).toHaveClass('bg-red-500')
    for (const slot of spans.slice(2)) {
      expect(slot).toHaveClass('bg-muted-foreground/20')
    }
  })

  it.each([5, 24])(
    'shows the latest five of %i valid samples without mutating the series',
    (count) => {
      const rates = [80, 0, 100, 95, 70]
      const recentSeries = [
        ...Array.from({ length: count }, (_, index) => ({
          ts: (index + 1) * 7200,
          success_rate: index < count - 5 ? 0 : rates[index - (count - 5)],
        })),
        { ts: (count + 1) * 7200, success_rate: Number.NaN },
      ].reverse()
      const originalSeries = [...recentSeries]
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{
            avg_latency_ms: 1200,
            avg_tps: 42,
            success_rate: 100,
            recent_success_series: recentSeries,
          }}
        />
      )

      const spans = [
        ...screen.getByRole('img', {
          name: 'Success rate',
        }).children,
      ]
      expect(spans).toHaveLength(5)
      expect(spans[0]).toHaveClass('bg-amber-500')
      expect(spans[1]).toHaveClass('bg-red-500')
      expect(spans[2]).toHaveClass('bg-emerald-500')
      expect(spans[3]).toHaveClass('bg-emerald-400')
      expect(spans[4]).toHaveClass('bg-amber-500')
      expect(recentSeries).toEqual(originalSeries)
    }
  )

  it.each([undefined, [], [{ ts: 3600, success_rate: Number.NaN }]])(
    'shows five gray slots when the series has no valid samples: %j',
    (series) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{
            avg_latency_ms: 1200,
            avg_tps: 42,
            success_rate: 100,
            recent_success_series: series,
          }}
        />
      )

      const statusStrip = screen.getByRole('img', {
        name: 'No performance data available',
      })
      expect(statusStrip.children).toHaveLength(5)
      for (const slot of statusStrip.children) {
        expect(slot).toHaveClass('bg-muted-foreground/20')
      }
    }
  )

  it('keeps an older server sample and four gray slots without claiming a 24-hour window', () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-09-07T12:37:00.000Z'))
    const currentHourStart = Math.floor(Date.now() / 1000 / 3600) * 3600

    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 80,
          window_start: currentHourStart - 47 * 3600,
          recent_success_series: [
            { ts: currentHourStart - 29 * 3600, success_rate: 80 },
          ],
        }}
      />
    )

    const spans = [
      ...screen.getByRole('img', {
        name: 'Success rate',
      }).children,
    ]
    const metrics = screen.getByRole('group', { name: 'Performance' })
    expect(within(metrics).getByText('1.20s')).toBeVisible()
    expect(within(metrics).getByText('42.0t/s')).toBeVisible()
    expect(within(metrics).getByTitle('Success rate: 80.00%')).toBeVisible()
    expect(
      screen.queryByRole('group', {
        name: 'Performance metrics for the last 24 hours',
      })
    ).not.toBeInTheDocument()
    expect(spans).toHaveLength(5)
    expect(spans[0]).toHaveClass('bg-amber-500')
    for (const slot of spans.slice(1)) {
      expect(slot).toHaveClass('bg-muted-foreground/20')
    }
    vi.useRealTimers()
  })
})
