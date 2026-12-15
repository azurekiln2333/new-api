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
  type ChannelConcurrencyLastKnown,
} from '../../components/channel-concurrency-context'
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

test('keeps each channel’s last real reading and sample time across an unavailable refresh', async () => {
  const get = vi
    .spyOn(api, 'get')
    .mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          items: [
            entry({ id: 3, current: 4, limit: 8, sample_time: 1_000 }),
            entry({ id: 7, current: 1, limit: 2, sample_time: 1_000 }),
          ],
        },
      },
    })
    .mockResolvedValue({
      data: {
        success: true,
        data: {
          items: [
            entry({ id: 3, current: null, limit: 8, sample_time: 2_000 }),
            entry({ id: 7, current: 5, limit: 2, sample_time: 2_000 }),
          ],
        },
      },
    })

  const { result } = renderHook(() => useChannelConcurrency([3, 7]), {
    wrapper: QueryWrapper,
  })
  await waitFor(() => expect(result.current.entriesById[3]).toBeDefined())

  await client.refetchQueries({ queryKey: ['channels', 'concurrency'] })
  await waitFor(() => expect(result.current.entriesById[7]?.current).toBe(5))

  // The unavailable channel keeps its own last real value and the time it was
  // observed; the healthy channel uses the new sample. Neither borrows the
  // other channel's number or receipt time.
  expect(result.current.entriesById[3].current).toBeNull()
  expect(result.current.lastKnownById[3]).toEqual({
    current: 4,
    limit: 8,
    scope: 'instance',
    sampleTime: 1_000,
  })
  expect(result.current.lastKnownById[7]).toEqual({
    current: 5,
    limit: 2,
    scope: 'instance',
    sampleTime: 2_000,
  })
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
    lastKnownById?: Record<number, ChannelConcurrencyLastKnown>
    isPending: boolean
    stale: boolean
    refreshFailed: boolean
  },
  props: {
    channelId: number | null
    aggregate?: boolean
    /** Card presentation is the R60 default in this file. */
    numericOnly?: boolean
  }
) {
  render(
    <I18nextProvider i18n={i18n}>
      <ChannelConcurrencyContext.Provider value={value}>
        <ChannelConcurrencyCell
          {...props}
          numericOnly={props.numericOnly ?? true}
        />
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

test('shows a dash, never zero, when a channel was never read', () => {
  renderCell(
    {
      ...settled,
      entriesById: { 1: entry({ current: null, limit: 10 }) },
    },
    { channelId: 1 }
  )

  expect(screen.getByText('-')).toBeVisible()
  expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
  expect(screen.queryByText('0/10')).not.toBeInTheDocument()
})

test('keeps the last real count in blue-purple with the reason only in the tooltip', async () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: null, limit: 10 }) },
      lastKnownById: {
        1: { current: 4, limit: 10, scope: 'instance', sampleTime: 1_000 },
      },
      isPending: false,
      stale: true,
      refreshFailed: true,
    },
    { channelId: 1 }
  )

  const reading = screen.getByText('4/10')
  expect(reading).toHaveClass('text-concurrency-muted')
  expect(reading).not.toHaveClass('text-warning')
  expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
  expect(screen.queryByText('Stale')).not.toBeInTheDocument()
  expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
  expect(
    screen.getByLabelText('4/10: Last known sample; the latest refresh failed')
  ).toBe(reading)
  await userEvent.setup().hover(reading)
  await waitFor(() => {
    const tooltip = document.querySelector('[data-slot="tooltip-content"]')
    expect(tooltip).toBeVisible()
    expect(tooltip).toHaveTextContent(
      'Last known sample; the latest refresh failed'
    )
    expect(tooltip).toHaveTextContent('Current requests: 4')
  })
})

test('keeps each channel’s own last count when one sample goes missing', () => {
  renderCell(
    {
      entriesById: { 7: entry({ id: 7, current: 9, limit: 12 }) },
      lastKnownById: {
        1: { current: 4, limit: 10, scope: 'instance', sampleTime: 1_000 },
        7: { current: 2, limit: 12, scope: 'instance', sampleTime: 1_000 },
      },
      isPending: false,
      stale: false,
      refreshFailed: false,
    },
    { channelId: 1 }
  )

  // Channel 1 left the sample but keeps its own 4, not channel 7's fresh 9.
  const reading = screen.getByText('4/10')
  expect(reading).toHaveClass('text-concurrency-muted')
  expect(screen.queryByText('9/12')).not.toBeInTheDocument()
})

test('returns to the normal foreground when the sample recovers', () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: 6, limit: 10 }) },
      lastKnownById: {
        1: { current: 4, limit: 10, scope: 'instance', sampleTime: 1_000 },
      },
      isPending: false,
      stale: false,
      refreshFailed: false,
    },
    { channelId: 1 }
  )

  const reading = screen.getByText('6/10')
  expect(reading).toHaveClass('text-foreground')
  expect(reading).not.toHaveClass('text-concurrency-muted')
  expect(reading).not.toHaveClass('text-warning')
  expect(reading.closest('[data-concurrency-stale]')).toBeNull()
})

test.each([false, true])(
  'keeps an unavailable stale count accessible without inline text, refreshFailed=%s',
  (refreshFailed) => {
    renderCell(
      {
        entriesById: { 1: entry({ current: null, limit: 10 }) },
        lastKnownById: {
          1: { current: 4, limit: 10, scope: 'instance', sampleTime: 1_000 },
        },
        isPending: false,
        stale: true,
        refreshFailed,
      },
      { channelId: 1 }
    )

    const reading = screen.getByText('4/10')
    expect(reading).toHaveClass('text-concurrency-muted')
    expect(
      screen.getByLabelText(
        refreshFailed
          ? '4/10: Last known sample; the latest refresh failed'
          : '4/10: Stale'
      )
    ).toBe(reading)
    expect(screen.queryByText('Stale')).not.toBeInTheDocument()
    expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
    expect(screen.queryByText('Unavailable')).not.toBeInTheDocument()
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

test('shows a quiet dash before the first sample arrives', () => {
  renderCell(
    { entriesById: {}, isPending: true, stale: false, refreshFailed: false },
    { channelId: 1 }
  )

  expect(screen.getByText('-')).toBeVisible()
  expect(screen.queryByText('…')).not.toBeInTheDocument()
})

test('keeps the last count on a failed refresh without visible status text', () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: 3, limit: 10 }) },
      isPending: false,
      stale: true,
      refreshFailed: true,
    },
    { channelId: 1 }
  )

  const reading = screen.getByText('3/10')
  expect(reading).toHaveClass('text-concurrency-muted')
  expect(screen.queryByText('Refresh failed')).not.toBeInTheDocument()
  expect(reading).toHaveAttribute('data-concurrency-stale')
})

test.each([
  { limit: 10, label: '3/10' },
  { limit: null, label: '3 / ∞' },
])(
  'an overdue $label reading uses the blue-purple tone and accessible Stale instead of inline text',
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
    const reading = screen.getByLabelText(`${label}: Stale`)
    expect(reading).toHaveClass('text-concurrency-muted')
    expect(reading).not.toHaveClass('text-warning')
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

test('omits the last-updated line when a retained reading has no sample time', async () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: null, limit: 10 }) },
      lastKnownById: {
        1: { current: 4, limit: 10, scope: 'instance', sampleTime: 0 },
      },
      isPending: false,
      stale: true,
      refreshFailed: false,
    },
    { channelId: 1 }
  )

  const reading = screen.getByLabelText('4/10: Stale')
  await userEvent.setup().hover(reading)
  await waitFor(() => {
    const tooltip = document.querySelector('[data-slot="tooltip-content"]')
    expect(tooltip).toBeVisible()
    expect(tooltip).toHaveTextContent('Current requests: 4')
  })
  // A zero sample time has no readable date, so the line is omitted instead of
  // rendering a bare dash as the reading's timestamp.
  expect(
    document.querySelector('[data-slot="tooltip-content"]')
  ).not.toHaveTextContent('Last updated:')
})

test('keeps the badge presentation for the surfaces that still use it', () => {
  renderCell(
    {
      entriesById: { 1: entry({ current: null, limit: 10 }) },
      isPending: false,
      stale: true,
      refreshFailed: true,
    },
    { channelId: 1, numericOnly: false }
  )

  // The drawer and the model-routing cards keep the status-badge rendering; it
  // stays reachable from the shared cell so those surfaces cannot silently lose
  // their explanatory text.
  expect(screen.getByText('Unavailable')).toBeVisible()
  expect(screen.getByText('Refresh failed')).toBeVisible()
})
