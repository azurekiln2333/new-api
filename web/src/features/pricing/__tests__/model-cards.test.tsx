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
import { useState } from 'react'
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
import { ModelDetailsDrawer } from '../components/model-details'
import { PricingToolbar } from '../components/pricing-toolbar'
import { useFilters } from '../hooks/use-filters'
import type { PricingModel } from '../types'

// Chart canvas rendering is outside jsdom; exercise the real details drawer.
vi.mock('@visactor/react-vchart', () => ({ VChart: () => null }))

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

function ModelDetailsFixture() {
  const [open, setOpen] = useState(false)
  const model = pricingModel({
    vendor_name: 'Example provider',
    supported_endpoint_types: ['openai'],
    context_length: 128000,
  })
  return (
    <QueryClientProvider client={queryClient}>
      <ModelCard model={model} onClick={() => setOpen(true)} />
      <ModelDetailsDrawer
        open={open}
        onOpenChange={setOpen}
        model={model}
        groupRatio={{ default: 1 }}
        usableGroup={{ default: { desc: '', ratio: 1 } }}
        endpointMap={{
          openai: { path: '/v1/chat/completions', method: 'POST' },
        }}
        autoGroups={[]}
        priceRate={1}
        usdExchangeRate={1}
        tokenUnit='M'
      />
    </QueryClientProvider>
  )
}

function PricingToolbarFixture() {
  const [recharge, setRecharge] = useState(false)
  const [unit, setUnit] = useState<'M' | 'K'>('M')
  return (
    <PricingToolbar
      filteredCount={1}
      sortBy='name'
      tokenUnit={unit}
      onTokenUnitChange={setUnit}
      showRechargePrice={recharge}
      onRechargePriceChange={setRecharge}
      onSortChange={() => {}}
      viewMode='card'
      onViewModeChange={() => {}}
      quotaTypeFilter='all'
      endpointTypeFilter='all'
      vendorFilter='all'
      groupFilter='all'
      tagFilter='all'
      onQuotaTypeChange={() => {}}
      onEndpointTypeChange={() => {}}
      onVendorChange={() => {}}
      onGroupChange={() => {}}
      onTagChange={() => {}}
      vendors={[]}
      groups={[]}
      tags={[]}
      models={[]}
      hasActiveFilters={false}
      activeFilterCount={0}
      onClearFilters={() => {}}
    />
  )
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
    const copied = await screen.findByRole('button', { name: 'Copied' })
    copied.focus()
    await user.keyboard('{Enter}')
    expect(onClick).not.toHaveBeenCalled()
    expect(
      screen.queryByRole('button', { name: 'Details' })
    ).not.toBeInTheDocument()
    await user.click(screen.getByRole('heading', { name }))
    expect(onClick).toHaveBeenCalledOnce()
    expect(onClick).toHaveBeenCalledWith(name)
  })

  it('ignores modified clicks and repeated or composing keys on the card', () => {
    const onClick = vi.fn()
    render(<ModelCard model={pricingModel()} onClick={onClick} />)
    const card = screen.getByRole('button', {
      name: 'Model details: example-model',
    })
    fireEvent.click(card, { ctrlKey: true })
    fireEvent.click(card, { shiftKey: true })
    fireEvent.keyDown(card, { key: 'Enter', repeat: true })
    fireEvent.keyDown(card, { key: 'Enter', isComposing: true })
    fireEvent.keyDown(card, { key: 'Enter', altKey: true })
    expect(onClick).not.toHaveBeenCalled()
    fireEvent.keyDown(card, { key: 'Enter' })
    expect(onClick).toHaveBeenCalledWith('example-model')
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
      expect(slot).toHaveClass(
        'h-3',
        'w-1',
        'shrink-0',
        'rounded-full',
        'bg-muted-foreground',
        'opacity-20'
      )
    }
    expect(screen.getByText('No description available.')).toBeVisible()
    expect(
      screen.queryByRole('button', { name: 'Details' })
    ).not.toBeInTheDocument()
  })

  it.each(['pointer', 'keyboard'])(
    'opens the existing details drawer from the card by %s',
    async (input) => {
      const user = userEvent.setup()
      vi.spyOn(api, 'get').mockResolvedValue({
        data: {
          success: true,
          data: { model_name: 'example-model', summary: null, groups: [] },
        },
      })
      render(<ModelDetailsFixture />)
      const card = screen.getByRole('button', {
        name: 'Model details: example-model',
      })
      expect(card).toHaveAttribute('aria-haspopup', 'dialog')
      expect(
        screen.queryByRole('button', { name: 'Details' })
      ).not.toBeInTheDocument()
      if (input === 'keyboard') {
        card.focus()
        await user.keyboard('{Enter}')
      } else {
        await user.click(screen.getByText('No description available.'))
      }
      const details = await screen.findByRole('dialog', {
        name: 'example-model',
      })
      expect(within(details).getAllByText('Example provider')[0]).toBeVisible()
      expect(within(details).getAllByText('Token-based')[0]).toBeVisible()
      expect(within(details).getByText('openai')).toBeVisible()
      expect(within(details).getByText('Context')).toBeVisible()
      await user.click(within(details).getByRole('button', { name: 'Close' }))
      await waitFor(() =>
        expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
      )
    }
  )

  it('makes the selected pricing segments filled and contrasting while preserving single selection', async () => {
    const user = userEvent.setup()
    render(<PricingToolbarFixture />)
    for (const [label, selected] of [
      ['Standard', true],
      ['Recharge', false],
      ['/1M', true],
      ['/1K', false],
    ] as const) {
      const segment = screen.getByRole('button', { name: label })
      expect(segment).toHaveAttribute('aria-pressed', String(selected))
      expect(segment).toHaveClass(
        'text-muted-foreground',
        'aria-pressed:bg-primary',
        'aria-pressed:text-primary-foreground'
      )
    }
    await user.click(screen.getByRole('button', { name: 'Recharge' }))
    await user.click(screen.getByRole('button', { name: '/1K' }))
    expect(screen.getByRole('button', { name: 'Recharge' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(screen.getByRole('button', { name: 'Standard' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    expect(screen.getByRole('button', { name: '/1K' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
    expect(screen.getByRole('button', { name: '/1M' })).toHaveAttribute(
      'aria-pressed',
      'false'
    )
    await user.click(screen.getByRole('button', { name: '/1K' }))
    expect(screen.getByRole('button', { name: '/1K' })).toHaveAttribute(
      'aria-pressed',
      'true'
    )
  })

  it('keeps compact metrics beside the description, right-aligned without a divider or extra row at every width', () => {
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
    expect(
      screen.queryByRole('group', { name: 'Model metadata' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Example provider')).not.toBeInTheDocument()
    expect(screen.queryByText('Token-based')).not.toBeInTheDocument()
    expect(screen.queryByText('openai-response')).not.toBeInTheDocument()
    const description = screen.getByText('A supplied model description')
    expect(description).toHaveClass(
      'line-clamp-2',
      'h-8',
      'min-w-0',
      'flex-1',
      'leading-4'
    )
    expect(description).not.toHaveClass('sm:min-h-[2.5rem]')
    expect(
      screen.queryByRole('group', { name: 'Tags' })
    ).not.toBeInTheDocument()
    const heading = screen.getByRole('heading', { name: 'example-model' })
    const copy = screen.getByRole('button', { name: 'Copy model name' })
    const header = heading.closest('[data-slot="card-header"]')
    const card = heading.closest('[data-slot="card"]')
    expect(header).toContainElement(copy)
    expect(header).toHaveClass(
      'grid',
      'grid-cols-[auto_minmax(0,1fr)_auto]',
      'items-start',
      'gap-y-0.5'
    )
    expect(copy.textContent).toBe('')
    expect(heading).toHaveClass('truncate')
    expect(pricing.parentElement).toBe(header)
    expect(pricing).toHaveClass(
      'col-span-full',
      'flex',
      'flex-wrap',
      'items-baseline',
      'h-10',
      'content-start',
      'overflow-hidden',
      '@min-[360px]/model-card:col-span-2',
      '@min-[360px]/model-card:col-start-2'
    )
    expect(card).toHaveClass(
      '@container/model-card',
      'flex',
      'flex-col',
      'h-36',
      'sm:h-40',
      'overflow-hidden',
      'px-3',
      'py-2.5',
      'sm:px-4',
      'sm:py-3',
      'gap-0',
      'border',
      'ring-0',
      'transform-none!'
    )
    expect(card?.className).not.toMatch(/\bmin-h-|\bh-auto\b|\bh-full\b/)
    const performance = screen.getByRole('group', { name: 'Performance' })
    const body = description.closest('[data-slot="card-content"]')
    expect(body).toHaveClass(
      'mt-1.5',
      'flex',
      'h-8',
      'shrink-0',
      'items-start',
      'gap-x-2'
    )
    expect(body).not.toHaveClass('flex-col')
    expect(performance.parentElement).toBe(body)
    expect(description.parentElement).toBe(body)
    expect(performance).toHaveClass('ml-auto', 'shrink-0')
    const metricList = within(performance).getByText('Latency').closest('dl')
    expect(metricList).toHaveClass('flex', 'text-right', 'gap-x-2')
    for (const element of [body, performance, metricList]) {
      expect(element).not.toHaveClass('border-t')
      expect(element).not.toHaveClass('pt-2')
    }
    expect(body?.querySelector('hr, [role="separator"]')).toBeNull()
    expect(performance).not.toHaveClass('w-full')
    expect(performance).not.toHaveClass('mt-2')
    for (const label of ['Latency', 'Throughput', 'Status']) {
      expect(within(performance).getByText(label)).toHaveClass(
        'max-w-16',
        'truncate',
        'text-xs'
      )
    }
    expect(within(performance).getByText('1.20s')).toHaveClass(
      'text-muted-foreground'
    )
  })

  it('clamps a long description to two reserved lines', () => {
    const longDescription = 'A very long catalog description '.repeat(12)
    render(
      <ModelCard
        model={pricingModel({ description: longDescription })}
        onClick={vi.fn()}
      />
    )
    const description = screen.getByText(longDescription.trim())
    expect(description).toHaveClass('line-clamp-2', 'h-8', 'overflow-hidden')
    expect(description.className).not.toMatch(/line-clamp-1|\bmin-h-/)
  })

  it('reserves the same two description lines when the description is missing', () => {
    render(
      <ModelCard model={pricingModel({ description: '' })} onClick={vi.fn()} />
    )
    const placeholder = screen.getByText('No description available.')
    expect(placeholder).toHaveClass('line-clamp-2', 'h-8')
    expect(placeholder.closest('[data-slot="card"]')).toHaveClass(
      'h-36',
      'sm:h-40'
    )
  })

  it('shows no tag or capability labels on the card face', () => {
    render(
      <ModelCard
        model={pricingModel({
          description: 'A supplied model description',
          tags: 'video-generation,high-resolution,fast,batch,hd,pro',
          capabilities: ['reasoning', 'tools', 'vision'],
          context_length: 1114112,
        })}
        onClick={vi.fn()}
      />
    )
    expect(screen.getByText('A supplied model description')).toBeInTheDocument()
    expect(
      screen.queryByRole('group', { name: 'Tags' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('+4')).not.toBeInTheDocument()
    expect(
      screen.queryByText('video-generation, high-resolution')
    ).not.toBeInTheDocument()
    for (const label of ['Capabilities', 'Context', 'Supported modalities']) {
      expect(screen.queryByText(label)).not.toBeInTheDocument()
    }
    expect(screen.queryByText('1.1M')).not.toBeInTheDocument()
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
      screen.getByRole('button', { name: 'Copy model name' }),
    ]
    for (const control of controls) {
      expect(control).not.toHaveAttribute('style')
      expect(control?.className).not.toMatch(/rounded-\[/)
    }
  })

  it('opens details once per status-strip activation without bubbling to the card', async () => {
    const user = userEvent.setup()
    const onClick = vi.fn()
    render(
      <ModelCard
        model={pricingModel()}
        onClick={onClick}
        perf={{ avg_latency_ms: 1200, avg_tps: 42, success_rate: 99.8 }}
      />
    )
    const trigger = screen.getByRole('button', { name: 'Success rate: 99.80%' })
    await user.tab()
    expect(
      screen.getByRole('button', { name: 'Model details: example-model' })
    ).toHaveFocus()
    await user.tab()
    expect(
      screen.getByRole('button', { name: 'Copy model name' })
    ).toHaveFocus()
    await user.tab()
    expect(trigger).toHaveFocus()
    expect(onClick).not.toHaveBeenCalled()
    await user.keyboard('{Enter}')
    expect(onClick).toHaveBeenCalledOnce()
    expect(onClick).toHaveBeenLastCalledWith('example-model')
    await user.click(trigger)
    expect(onClick).toHaveBeenCalledTimes(2)
  })

  it.each(['pointer', 'keyboard'])(
    'keeps five non-shrinking fixed bars and exposes ordered window rates by %s',
    async (input) => {
      const user = userEvent.setup()
      const onClick = vi.fn()
      render(
        <ModelCard
          model={pricingModel()}
          onClick={onClick}
          perf={{
            avg_latency_ms: 1200,
            avg_tps: 42,
            success_rate: 50,
            success_rate_windows: { '24h': 100, '12h': 95, '6h': 80, '1h': 0 },
          }}
        />
      )
      const statusStrip = screen.getByRole('img', { name: 'Success rate' })
      const trigger = screen.getByRole('button', {
        name: 'Success rate: 50.00%',
      })
      expect(statusStrip).toHaveClass(
        'flex',
        'h-4',
        'shrink-0',
        'items-center',
        'gap-0.5',
        'justify-end'
      )
      expect(statusStrip.className).not.toMatch(/grid|min-w-0|flex-1/)
      expect(statusStrip.parentElement).toBe(trigger)
      expect(trigger).toHaveClass(
        'h-4',
        'w-auto',
        'shrink-0',
        'border-0',
        'p-0',
        'transform-none!',
        'translate-none!'
      )
      // Theme density must not turn 4px bars into fractional widths, and the
      // global button/card active scale must not resize their descendants.
      expect(trigger.parentElement).toHaveClass(
        'flex',
        'shrink-0',
        'justify-end',
        '[--spacing:4px]'
      )
      expect(trigger.closest('[data-slot="card"]')).toHaveClass(
        'transform-none!'
      )
      expect(statusStrip.children).toHaveLength(5)
      const colors = [
        'bg-emerald-500',
        'bg-emerald-400',
        'bg-amber-500',
        'bg-red-500',
        'bg-muted-foreground',
      ]
      for (const [index, bar] of [...statusStrip.children].entries()) {
        expect(bar).toHaveClass(
          'h-3',
          'w-1',
          'shrink-0',
          'rounded-full',
          colors[index]
        )
        expect(bar.className).not.toMatch(
          /min-w-0|flex-1|grid|border|transform|scale/
        )
        expect(bar).not.toHaveAttribute('style')
      }
      expect(statusStrip.children[4]).toHaveClass('opacity-20')
      if (input === 'keyboard') {
        await user.tab()
        await user.tab()
        await user.tab()
        expect(trigger).toHaveFocus()
      } else {
        await user.hover(trigger)
      }
      // Base UI tooltip popups carry no tooltip role; match the shared slot.
      const tooltip = await waitFor(() => {
        const content = document.querySelector<HTMLElement>(
          '[data-slot="tooltip-content"]'
        )
        expect(content).toHaveTextContent(/24h/)
        return content as HTMLElement
      })
      expect(tooltip).toHaveClass('bg-popover', 'text-popover-foreground')
      expect(
        within(tooltip)
          .getAllByRole('term')
          .map((term) => term.textContent)
      ).toEqual(['24h', '12h', '6h', '1h', '10min'])
      expect(
        within(tooltip)
          .getAllByRole('definition')
          .map((value) => value.textContent)
      ).toEqual(['100.00%', '95.00%', '80.00%', '0.00%', 'No data'])
      if (input === 'keyboard') {
        await user.keyboard('{Escape}')
        expect(trigger).toHaveFocus()
      } else {
        await user.unhover(trigger)
      }
      await waitFor(() =>
        expect(
          document.querySelector('[data-slot="tooltip-content"]')
        ).not.toBeInTheDocument()
      )
      expect(onClick).not.toHaveBeenCalled()
    }
  )

  it('does not turn idle historical samples into current time-window rates', async () => {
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
                  success_rate_windows: { '24h': 99.8, '12h': 100 },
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
    expect(
      within(active).getByRole('img', { name: 'Success rate' }).children[0]
    ).toHaveClass('bg-emerald-400')
    const samples = within(idle).getByRole('img', {
      name: 'No performance data available',
    }).children
    expect(samples).toHaveLength(5)
    for (const slot of samples) {
      expect(slot).toHaveClass('bg-muted-foreground', 'opacity-20')
    }
    expect(within(idle).getByText('—s')).toBeVisible()
    expect(within(idle).getByText('—t/s')).toBeVisible()
    expect(
      within(idle).getByRole('button', { name: 'Success rate: —' })
    ).toBeEnabled()
  })

  it('leaves tags, endpoints and groups to the details drawer while keeping the description', () => {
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
          description: 'Catalog description for the card face',
          enable_groups: groups,
          supported_endpoint_types: endpoints,
          tags: tags.join(','),
        })}
        onClick={vi.fn()}
      />
    )

    expect(
      screen.getByText('Catalog description for the card face')
    ).toBeVisible()
    expect(
      screen.queryByRole('group', { name: 'Tags' })
    ).not.toBeInTheDocument()
    expect(screen.queryByText('+4')).not.toBeInTheDocument()
    expect(screen.queryByText('Groups')).not.toBeInTheDocument()
    expect(screen.queryByText(groups[0])).not.toBeInTheDocument()
    expect(screen.queryByText('Endpoints')).not.toBeInTheDocument()
    expect(
      screen.queryByText('openai-response, openai')
    ).not.toBeInTheDocument()
    expect(screen.queryByText('Token-based')).not.toBeInTheDocument()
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
    expect(screen.queryByText('Per Request')).not.toBeInTheDocument()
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
      expect(slot).toHaveClass('bg-muted-foreground', 'opacity-20')
    }
    const user = userEvent.setup()
    await user.click(
      screen.getByRole('button', { name: 'Model details: example-model' })
    )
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
      const slots = screen.getByRole('img', {
        name: 'No performance data available',
      }).children
      for (const slot of slots) {
        expect(slot).toHaveClass('bg-muted-foreground', 'opacity-20')
      }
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
    'lays out %i model cards so an incomplete last row fills the row without placeholder cards',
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
        'items-stretch',
        '[&>*]:min-w-0',
        '[&>*]:grow',
        '[&>*]:basis-full',
        'md:[&>*]:basis-[calc((100%_-_1rem)/2)]',
        'xl:[&>*]:basis-[calc((100%_-_2rem)/3)]'
      )
      expect(grid?.className).not.toMatch(
        /\bgrid-cols-|md:grid-cols-|xl:grid-cols-/
      )
      for (const card of cards) {
        expect(card?.parentElement).toBe(grid)
        // Fixed height per breakpoint, never min-h, so no content can grow it.
        expect(card).toHaveClass('h-36', 'sm:h-40', 'overflow-hidden')
        expect(card?.className).not.toMatch(/\bmin-h-|\bh-auto\b/)
      }
    }
  )

  it('keeps invalid window values muted in their own slots and preserves zero', () => {
    const windows = {
      '10min': 0,
      '1h': 95,
      '6h': 101,
      '12h': -1,
      '24h': Number.NaN,
    }
    const original = { ...windows }
    render(
      <ModelCard
        model={pricingModel()}
        onClick={vi.fn()}
        perf={{
          avg_latency_ms: 1200,
          avg_tps: 42,
          success_rate: 50,
          success_rate_windows: windows,
        }}
      />
    )
    const bars = screen.getByRole('img', { name: 'Success rate' }).children
    for (const slot of [...bars].slice(0, 3)) {
      expect(slot).toHaveClass('bg-muted-foreground', 'opacity-20')
    }
    expect(bars[3]).toHaveClass('bg-emerald-400')
    expect(bars[4]).toHaveClass('bg-red-500')
    expect(windows).toEqual(original)
  })

  it('uses only the fixed summary for legacy servers and never relabels sparse history as rolling windows', () => {
    const series = [
      { ts: 18000, success_rate: 0 },
      { ts: 3600, success_rate: 80 },
    ]
    const original = [...series]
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
    const bars = screen.getByRole('img', { name: 'Success rate' }).children
    expect(bars[0]).toHaveClass('bg-emerald-500')
    for (const slot of [...bars].slice(1)) {
      expect(slot).toHaveClass('bg-muted-foreground', 'opacity-20')
    }
    expect(series).toEqual(original)
  })

  it.each([{}, { '24h': Number.NaN, '10min': Number.POSITIVE_INFINITY }])(
    'keeps all five windows unknown when no valid window rate is supplied: %j',
    (windows) => {
      render(
        <ModelCard
          model={pricingModel()}
          onClick={vi.fn()}
          perf={{
            avg_latency_ms: 1200,
            avg_tps: 42,
            success_rate: 100,
            success_rate_windows: windows,
          }}
        />
      )
      const bars = screen.getByRole('img', {
        name: 'No performance data available',
      }).children
      expect(bars).toHaveLength(5)
      for (const bar of bars) {
        expect(bar).toHaveClass(
          'h-3',
          'w-1',
          'shrink-0',
          'rounded-full',
          'bg-muted-foreground',
          'opacity-20'
        )
      }
    }
  )
})
