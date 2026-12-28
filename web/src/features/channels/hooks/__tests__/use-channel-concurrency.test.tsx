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
import {
  focusManager,
  QueryClient,
  QueryClientProvider,
} from '@tanstack/react-query'
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import type { ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'

import { api } from '@/lib/api'

import {
  ChannelConcurrencyContext,
  ChannelConcurrencyCell,
} from '../../components/channel-concurrency-context'
import { ChannelConcurrencySummary } from '../../components/drawers/channel-concurrency-summary'
import { ChannelKeyConcurrencyList } from '../../components/drawers/channel-key-concurrency-list'
import type { ChannelConcurrencyEntry } from '../../types'
import {
  CHANNEL_CONCURRENCY_BATCH_SIZE,
  CHANNEL_CONCURRENCY_REFRESH_MS,
  CHANNEL_CONCURRENCY_STALE_AFTER_MS,
  useChannelConcurrency,
} from '../use-channel-concurrency'

const i18n = createInstance()
await i18n.init({
  lng: 'en',
  resources: { en: { translation: {} } },
  initAsync: false,
})

let client: QueryClient

function entry(
  overrides: Partial<ChannelConcurrencyEntry>
): ChannelConcurrencyEntry {
  return {
    id: 1,
    current: 0,
    limit: null,
    scope: 'instance',
    sample_time: 1_700_000_000_000,
    ...overrides,
  }
}

function QueryWrapper(props: { children: ReactNode }) {
  return (
    <QueryClientProvider client={client}>{props.children}</QueryClientProvider>
  )
}

beforeEach(() => {
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
})

afterEach(() => {
  cleanup()
  client.clear()
  vi.restoreAllMocks()
})

test('samples the whole visible set with one batched request', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: {
      success: true,
      data: {
        items: [
          entry({ id: 3, current: 2, limit: 5 }),
          entry({ id: 5, current: 0, limit: 1 }),
        ],
      },
    },
  })

  const { result } = renderHook(() => useChannelConcurrency([5, 3, 5]), {
    wrapper: QueryWrapper,
  })

  await waitFor(() => expect(result.current.entriesById[3]).toBeDefined())
  expect(result.current.entriesById[3].current).toBe(2)
  expect(result.current.entriesById[5].limit).toBe(1)
  expect(get).toHaveBeenCalledOnce()
  expect(get).toHaveBeenCalledWith(
    '/api/channel/concurrency',
    expect.objectContaining({ params: { ids: '3,5' } })
  )
})

test('splits a set larger than the endpoint cap instead of truncating it', async () => {
  const ids = Array.from(
    { length: CHANNEL_CONCURRENCY_BATCH_SIZE + 2 },
    (_, index) => index + 1
  )
  const requestedIds = (config: { params?: unknown } | undefined) =>
    String((config?.params as { ids?: string } | undefined)?.ids ?? '').split(
      ','
    )
  const get = vi.spyOn(api, 'get').mockImplementation(async (_url, config) => {
    return {
      data: {
        success: true,
        data: {
          items: requestedIds(config).map((id) => entry({ id: Number(id) })),
        },
      },
    }
  })

  const { result } = renderHook(() => useChannelConcurrency(ids), {
    wrapper: QueryWrapper,
  })

  await waitFor(() =>
    expect(Object.keys(result.current.entriesById)).toHaveLength(ids.length)
  )
  expect(get).toHaveBeenCalledTimes(2)
  expect(
    get.mock.calls.map(([, config]) => requestedIds(config).length)
  ).toEqual([CHANNEL_CONCURRENCY_BATCH_SIZE, 2])
})

test('does not sample anything when no channel is visible', () => {
  const get = vi.spyOn(api, 'get')

  const { result } = renderHook(() => useChannelConcurrency([]), {
    wrapper: QueryWrapper,
  })

  expect(get).not.toHaveBeenCalled()
  expect(result.current.entriesById).toEqual({})
})

test('resamples when the visible set changes to another page', async () => {
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [entry({ id: 3, current: 1 })] } },
  })

  const { result, rerender } = renderHook(
    (props: { ids: number[] }) => useChannelConcurrency(props.ids),
    { wrapper: QueryWrapper, initialProps: { ids: [3] } }
  )
  await waitFor(() => expect(get).toHaveBeenCalledTimes(1))
  rerender({ ids: [7] })
  expect(result.current.entriesById).toEqual({})
  expect(result.current.stale).toBe(true)

  await waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  expect(get).toHaveBeenLastCalledWith(
    '/api/channel/concurrency',
    expect.objectContaining({ params: { ids: '7' } })
  )
})

test('keeps the last sample and marks it stale when a refresh fails', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { items: [entry({ id: 3, current: 4, limit: 8 })] },
      },
    })
    .mockRejectedValue(new Error('coordinator down'))

  const { result } = renderHook(() => useChannelConcurrency([3]), {
    wrapper: QueryWrapper,
  })

  await waitFor(() => expect(result.current.entriesById[3]?.current).toBe(4))
  expect(result.current.stale).toBe(false)

  await client.refetchQueries({ queryKey: ['channels', 'concurrency'] })

  await waitFor(() => expect(result.current.stale).toBe(true))
  expect(result.current.entriesById[3].current).toBe(4)
  expect(result.current.refreshFailed).toBe(true)
  expect(get).toHaveBeenCalledTimes(2)
})

test('marks an aged pending refresh stale and clears it with the next sample', async () => {
  vi.useFakeTimers()
  let releaseRefresh!: () => void
  const refreshGate = new Promise<void>((resolve) => {
    releaseRefresh = resolve
  })
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: { items: [entry({ id: 3, current: 25, limit: 25 })] },
      },
    })
    .mockImplementationOnce(async () => {
      await refreshGate
      return {
        data: {
          success: true,
          data: { items: [entry({ id: 3, current: 10, limit: 25 })] },
        },
      }
    })
    .mockResolvedValue({
      data: {
        success: true,
        data: { items: [entry({ id: 3, current: 10, limit: 25 })] },
      },
    })

  try {
    const { result } = renderHook(() => useChannelConcurrency([3]), {
      wrapper: QueryWrapper,
    })
    await vi.waitFor(() => expect(result.current.entriesById[3]).toBeDefined())

    // vi.waitFor also advances fake timers. Target the sample's receipt age
    // using the current clock after each wait rather than summing our advances.
    const receiptTime = result.current.dataUpdatedAt
    const staleAfterMs = CHANNEL_CONCURRENCY_STALE_AFTER_MS
    const advanceToAge = async (ageMs: number) => {
      const remainingMs = receiptTime + ageMs - Date.now()
      expect(remainingMs).toBeGreaterThanOrEqual(0)
      await act(async () => {
        await vi.advanceTimersByTimeAsync(remainingMs)
      })
    }
    const ageNow = () => Math.max(0, Date.now() - receiptTime)

    await advanceToAge(CHANNEL_CONCURRENCY_REFRESH_MS)
    await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(2))
    expect(result.current.refreshFailed).toBe(false)

    // One millisecond short of the boundary: still inside the freshness window,
    // so the retained sample must not be presented as stale.
    await advanceToAge(staleAfterMs - 1)
    expect(ageNow()).toBe(staleAfterMs - 1)
    expect(result.current.stale).toBe(false)
    expect(result.current.refreshFailed).toBe(false)
    expect(result.current.entriesById[3].current).toBe(25)

    // Crossing that last millisecond makes the overdue in-flight refresh stale.
    // The last sample is retained and the failure flag stays clear: age is not
    // a failure. The pending refresh is already in flight, so no extra request
    // is issued while crossing the boundary.
    await advanceToAge(staleAfterMs)
    expect(ageNow()).toBe(staleAfterMs)
    expect(result.current.stale).toBe(true)
    expect(result.current.refreshFailed).toBe(false)
    expect(result.current.entriesById[3].current).toBe(25)
    expect(get).toHaveBeenCalledTimes(2)

    await act(async () => {
      releaseRefresh()
      await refreshGate
    })
    await vi.waitFor(() =>
      expect(result.current.entriesById[3].current).toBe(10)
    )
    expect(result.current.stale).toBe(false)
    expect(result.current.refreshFailed).toBe(false)
  } finally {
    vi.useRealTimers()
  }
})

test('refreshes the shared sample every five seconds', async () => {
  vi.useFakeTimers()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [entry({ id: 3, current: 1 })] } },
  })

  try {
    renderHook(() => useChannelConcurrency([3]), { wrapper: QueryWrapper })
    await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(1))

    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS / 2)
    expect(get).toHaveBeenCalledTimes(1)

    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS / 2)
    await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  } finally {
    vi.useRealTimers()
  }
})

test('refreshes the shared sample when the window regains focus', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: { success: true, data: { items: [entry({ id: 3, current: 1 })] } },
    })
    .mockResolvedValue({
      data: { success: true, data: { items: [entry({ id: 3, current: 4 })] } },
    })

  const { result } = renderHook(() => useChannelConcurrency([3]), {
    wrapper: QueryWrapper,
  })
  await waitFor(() => expect(result.current.entriesById[3]?.current).toBe(1))

  window.dispatchEvent(new Event('focus'))

  await waitFor(() => expect(result.current.entriesById[3]?.current).toBe(4))
  expect(get).toHaveBeenCalledTimes(2)
})

test('stops the shared live query when its section is inactive, including window focus', async () => {
  vi.useFakeTimers()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [entry({ id: 3, current: 1 })] } },
  })
  const view = renderHook(
    (props: { active: boolean }) => useChannelConcurrency([3], props.active),
    { initialProps: { active: false }, wrapper: QueryWrapper }
  )
  try {
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000)
    })
    expect(get).not.toHaveBeenCalled()
    view.rerender({ active: true })
    await vi.waitFor(() =>
      expect(view.result.current.entriesById[3]).toBeDefined()
    )
    view.rerender({ active: false })
    act(() => {
      focusManager.setFocused(false)
      window.dispatchEvent(new Event('focus'))
      focusManager.setFocused(true)
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(15_000)
    })
    expect(get).toHaveBeenCalledOnce()
    expect(view.result.current.entriesById[3].current).toBe(1)
  } finally {
    view.unmount()
    focusManager.setFocused(undefined)
    vi.useRealTimers()
  }
})

test('pauses the refresh timer while the tab is hidden', async () => {
  vi.useFakeTimers()
  const get = vi.spyOn(api, 'get').mockResolvedValue({
    data: { success: true, data: { items: [entry({ id: 3, current: 1 })] } },
  })
  const originalVisibility = Object.getOwnPropertyDescriptor(
    document,
    'visibilityState'
  )

  try {
    const { result } = renderHook(() => useChannelConcurrency([3]), {
      wrapper: QueryWrapper,
    })
    await vi.waitFor(() => expect(result.current.entriesById[3]).toBeDefined())
    expect(get).toHaveBeenCalledTimes(1)

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => 'hidden',
    })
    document.dispatchEvent(new Event('visibilitychange'))

    await vi.advanceTimersByTimeAsync(CHANNEL_CONCURRENCY_REFRESH_MS * 3)
    expect(get).toHaveBeenCalledTimes(1)

    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => 'visible',
    })
    document.dispatchEvent(new Event('visibilitychange'))
    await vi.waitFor(() => expect(get).toHaveBeenCalledTimes(2))
  } finally {
    if (originalVisibility) {
      Object.defineProperty(document, 'visibilityState', originalVisibility)
    } else {
      Reflect.deleteProperty(document, 'visibilityState')
    }
    document.dispatchEvent(new Event('visibilitychange'))
    vi.useRealTimers()
  }
})

function renderCell(
  value: {
    entriesById: Record<number, ChannelConcurrencyEntry>
    isPending: boolean
    stale: boolean
    refreshFailed: boolean
  },
  props: { channelId: number | null; aggregate?: boolean }
) {
  render(
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider value={value}>
        <ChannelConcurrencyCell {...props} />
      </ChannelConcurrencyContext.Provider>
    </I18nextProvider>
  )
}

const settled = { isPending: false, stale: false, refreshFailed: false }

test('shows the live count against a configured limit', () => {
  renderCell(
    { ...settled, entriesById: { 1: entry({ current: 3, limit: 10 }) } },
    { channelId: 1 }
  )

  expect(screen.getByText('3/10')).toBeVisible()
})

test('shows the live count of an unlimited channel without inventing a cap', () => {
  renderCell(
    { ...settled, entriesById: { 1: entry({ current: 7, limit: null }) } },
    { channelId: 1 }
  )

  expect(screen.getByText('7 / ∞')).toBeVisible()
})

test('shows the en-dash numerator, never zero, when the sample could not be read', () => {
  renderCell(
    {
      ...settled,
      entriesById: { 1: entry({ current: null, limit: 10 }) },
    },
    { channelId: 1 }
  )

  // R60: a never-sampled channel keeps its known cap and never shows a text
  // badge or an invented zero.
  expect(screen.getByText('–/10')).toBeVisible()
  expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
  expect(screen.queryByText('0/10')).not.toBeInTheDocument()
})

test.each([false, true])(
  'keeps a never-sampled stale count accessible without inline text, refreshFailed=%s',
  (refreshFailed) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: null, limit: 10 }) },
        isPending: false,
        stale: true,
        refreshFailed,
      },
      { channelId: 1 }
    )

    // R60: the digits stay the only inline content; the blue-violet colour and
    // the accessible name carry the never-sampled/stale state.
    expect(screen.getByText('–/10')).toBeVisible()
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
    expect(screen.queryByText('0/10')).not.toBeInTheDocument()
  }
)

test('renders an idle channel as a real zero sample', () => {
  renderCell(
    { ...settled, entriesById: { 1: entry({ current: 0, limit: 10 }) } },
    { channelId: 1 }
  )

  expect(screen.getByText('0/10')).toBeVisible()
})

test('a tag aggregate row has no channel of its own to sample', () => {
  renderCell(
    { ...settled, entriesById: { 1: entry({ current: 3, limit: 10 }) } },
    { channelId: 1, aggregate: true }
  )

  expect(screen.getByText('-')).toBeVisible()
  expect(screen.queryByText('3/10')).not.toBeInTheDocument()
})

test('shows a pending placeholder before the first sample arrives', () => {
  renderCell(
    { entriesById: {}, isPending: true, stale: false, refreshFailed: false },
    { channelId: 1 }
  )

  expect(screen.getByText('…')).toBeVisible()
})

test('keeps the last count without a separate text badge on a failed refresh', () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: 3, limit: 10 }) },
      isPending: false,
      stale: true,
      refreshFailed: true,
    },
    { channelId: 1 }
  )

  // R60: the last digits stay, turn blue-violet, and no "Refresh failed" text
  // appears next to them.
  expect(screen.getByText('3/10')).toBeVisible()
  expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
  expect(document.querySelector('[data-concurrency-stale]')).toBeInTheDocument()
})

test.each([
  { limit: 10, label: '3/10' },
  { limit: null, label: '3 / ∞' },
])(
  'an overdue $label reading stays digits-only with an accessible explanation',
  async ({ limit, label }) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: 3, limit }) },
        isPending: false,
        stale: true,
        refreshFailed: false,
      },
      { channelId: 1 }
    )

    expect(screen.getByText(label)).toBeVisible()
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(
      screen.queryByText('Last known sample; the latest refresh failed')
    ).not.toBeInTheDocument()
    // R60: the reason lives in the accessible name and tooltip, not inline.
    const reading = screen.getByLabelText(`Concurrency: ${label}: Stale`)
    expect(reading).toHaveAttribute('data-concurrency-stale')
    await userEvent.setup().hover(reading)
    await waitFor(() => {
      const tooltip = document.querySelector('[data-slot="tooltip-content"]')
      expect(tooltip).toBeVisible()
      expect(tooltip).toHaveTextContent('Stale')
      expect(tooltip).toHaveTextContent('Current requests: 3')
    })
  }
)

test('details list each Key against the pool that admits it', () => {
  render(
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider
        value={{
          ...settled,
          entriesById: {
            1: entry({
              current: 3,
              limit: 10,
              shared: 1,
              keys: [
                { id: '11', current: 1, limit: 10, pool: 'shared' },
                { id: '12', current: 1, limit: null, pool: 'unlimited' },
                { id: '13', current: 1, limit: 4, pool: 'key' },
              ],
            }),
          },
        }}
      >
        <ChannelConcurrencySummary channelId={1} />
        <ChannelKeyConcurrencyList channelId={1} />
      </ChannelConcurrencyContext.Provider>
    </I18nextProvider>
  )

  const summary = screen.getByRole('region', { name: 'Concurrency' })
  expect(summary.querySelector('[data-concurrency-shared]')?.textContent).toBe(
    '1'
  )
  const rows = document.querySelectorAll('[data-key-concurrency-row]')
  expect(rows).toHaveLength(3)
  expect(rows[0].textContent).toContain('Shared pool')
  expect(
    rows[0].querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('1 / 10')
  expect(rows[1].textContent).not.toContain('Shared pool')
  expect(
    rows[1].querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('1 / ∞')
  expect(
    rows[2].querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('1 / 4')
})

test('details keep an unavailable Key sample unknown while its configured limit stays known', () => {
  render(
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider
        value={{
          ...settled,
          entriesById: {
            1: entry({
              current: null,
              limit: 10,
              shared: null,
              keys: [
                { id: '11', current: null, limit: 10, pool: 'shared' },
                { id: '12', current: null, limit: 4, pool: 'key' },
              ],
            }),
          },
        }}
      >
        <ChannelConcurrencySummary channelId={1} />
        <ChannelKeyConcurrencyList channelId={1} />
      </ChannelConcurrencyContext.Provider>
    </I18nextProvider>
  )

  const rows = document.querySelectorAll('[data-key-concurrency-row]')
  expect(
    rows[0].querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('– / 10')
  expect(
    rows[1].querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('– / 4')
  expect(
    document.querySelector('[data-concurrency-shared]')?.textContent
  ).not.toBe('0')
})

test('details show a real shared zero separately from an unknown sample', () => {
  render(
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider
        value={{
          ...settled,
          entriesById: {
            1: entry({
              current: 0,
              limit: 10,
              shared: 0,
              keys: [{ id: '11', current: 0, limit: 10, pool: 'shared' }],
            }),
          },
        }}
      >
        <ChannelConcurrencySummary channelId={1} />
        <ChannelKeyConcurrencyList channelId={1} />
      </ChannelConcurrencyContext.Provider>
    </I18nextProvider>
  )

  expect(document.querySelector('[data-concurrency-shared]')?.textContent).toBe(
    '0'
  )
  expect(
    document.querySelector('[data-key-concurrency-value]')?.textContent
  ).toBe('0 / 10')
})

test('details show an uncapped Key as unlimited in both a known and an unknown sample', () => {
  const cases = [
    {
      name: 'unavailable sample',
      current: null as number | null,
      shared: null as number | null,
      expectedSharedKey: '– / ∞',
      expectedUnlimitedKey: '– / ∞',
    },
    {
      name: 'available sample',
      current: 1,
      shared: 0,
      expectedSharedKey: '1 / ∞',
      expectedUnlimitedKey: '1 / ∞',
    },
  ]
  for (const scenario of cases) {
    cleanup()
    render(
      <I18nextProvider i18n={i18n}>
        <ChannelConcurrencyContext.Provider
          value={{
            ...settled,
            entriesById: {
              1: entry({
                current: scenario.current,
                limit: null,
                shared: scenario.shared,
                keys: [
                  {
                    id: '11',
                    current: scenario.current,
                    limit: null,
                    pool: 'shared',
                  },
                  {
                    id: '12',
                    current: scenario.current,
                    limit: null,
                    pool: 'unlimited',
                  },
                ],
              }),
            },
          }}
        >
          <ChannelKeyConcurrencyList channelId={1} />
        </ChannelConcurrencyContext.Provider>
      </I18nextProvider>
    )

    const rows = document.querySelectorAll('[data-key-concurrency-row]')
    expect(
      rows[0].querySelector('[data-key-concurrency-value]')?.textContent,
      `${scenario.name}: an inherited Key on an unlimited channel is uncapped`
    ).toBe(scenario.expectedSharedKey)
    expect(
      rows[1].querySelector('[data-key-concurrency-value]')?.textContent,
      `${scenario.name}: an explicit-zero Key is uncapped`
    ).toBe(scenario.expectedUnlimitedKey)
  }
})

// ============================================================================
// R60 number-only contract
//
// The card, table and Key rows show only `current/limit` digits. A fresh
// reading keeps the normal colour; a stale or failed refresh keeps the last
// digits but switches them to blue-violet, with the reason only in the
// tooltip/aria-label. A never-sampled channel shows an en-dash numerator
// against its known limit in the same blue-violet, never an "Unavailable"
// text badge, and no "Refresh failed"/"Stale" inline label ever appears.
// ============================================================================

const VIOLET_CLASS = 'text-chart-4'

// The coloured digits live on the StatusBadge trigger; Base UI re-stamps the
// wrapper as the tooltip trigger, so the badge is the tooltip-trigger span
// that wraps the truncated label text node.
function concurrencyBadge(label: string): HTMLElement {
  const digits = screen.getByText(label)
  const badge = digits.closest('[data-slot="tooltip-trigger"]')
  if (!(badge instanceof HTMLElement)) {
    throw new Error(`no status badge wraps the ${label} digits`)
  }
  return badge
}

test.each([
  { limit: 10, label: '3/10' },
  { limit: null, label: '3 / ∞' },
])(
  'R60: a stale $label keeps the digits in blue-violet with no inline text label, refreshFailed=%s',
  async ({ limit, label }) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: 3, limit }) },
        isPending: false,
        stale: true,
        refreshFailed: false,
      },
      { channelId: 1 }
    )

    const badge = concurrencyBadge(label)
    expect(badge).toBeVisible()
    expect(badge).toHaveClass(VIOLET_CLASS)
    // No inline status text next to the digits.
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
    expect(
      screen.queryByText('Last known sample; the latest refresh failed')
    ).not.toBeInTheDocument()
    // The reason survives in the tooltip and accessible name.
    expect(badge).toHaveAttribute('data-concurrency-stale')
    await userEvent.setup().hover(badge)
    await waitFor(() => {
      const tooltip = document.querySelector('[data-slot="tooltip-content"]')
      expect(tooltip).toBeVisible()
      expect(tooltip).toHaveTextContent('Last updated')
      expect(tooltip).toHaveTextContent('Current requests: 3')
    })
  }
)

test.each([
  { limit: 10, label: '3/10' },
  { limit: null, label: '3 / ∞' },
])(
  'R60: a failed refresh keeps the $label digits in blue-violet without a separate badge',
  ({ limit, label }) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: 3, limit }) },
        isPending: false,
        stale: true,
        refreshFailed: true,
      },
      { channelId: 1 }
    )

    const badge = concurrencyBadge(label)
    expect(badge).toBeVisible()
    expect(badge).toHaveClass(VIOLET_CLASS)
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
  }
)

test.each([
  { limit: 10, expected: '–/10' },
  { limit: null, expected: '– / ∞' },
])(
  'R60: a never-sampled channel shows $expected in blue-violet, never Unavailable',
  ({ limit, expected }) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: null, limit }) },
        isPending: false,
        stale: false,
        refreshFailed: false,
      },
      { channelId: 1 }
    )

    const badge = concurrencyBadge(expected)
    expect(badge).toBeVisible()
    expect(badge).toHaveClass(VIOLET_CLASS)
    expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
    expect(screen.queryByText('0/10')).not.toBeInTheDocument()
  }
)

test('R60: a fresh reading keeps the normal colour and no stale marker', () => {
  renderCell(
    { ...settled, entriesById: { 1: entry({ current: 3, limit: 10 }) } },
    { channelId: 1 }
  )

  const badge = concurrencyBadge('3/10')
  expect(badge).toBeVisible()
  expect(badge).not.toHaveClass(VIOLET_CLASS)
  expect(badge).not.toHaveAttribute('data-concurrency-stale')
})

test('R60: the pending placeholder stays the ellipsis', () => {
  renderCell(
    { entriesById: {}, isPending: true, stale: false, refreshFailed: false },
    { channelId: 1 }
  )

  expect(screen.getByText('…')).toBeVisible()
  expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
})
