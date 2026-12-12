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
import { act, cleanup, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { LOG_AUTO_REFRESH_OPTIONS } from '../../lib/auto-refresh'
import {
  LOG_AUTO_REFRESH_FAILURE_TTL_MS,
  LOG_NEW_ROW_HIGHLIGHT_MS,
  useLogAutoRefresh,
  type LogAutoRefreshInput,
} from '../use-log-auto-refresh'

const ONE_MINUTE = 60_000

function input(
  overrides: Partial<LogAutoRefreshInput> = {}
): LogAutoRefreshInput {
  return {
    enabled: true,
    visible: true,
    firstPage: true,
    dialogOpen: false,
    refetch: vi.fn(async () => [3, 2, 1]),
    rowIds: [3, 2, 1],
    viewKey: 'common:all:1:100',
    option: LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE,
    ...overrides,
  }
}

async function tick(ms = ONE_MINUTE) {
  await act(async () => {
    await vi.advanceTimersByTimeAsync(ms)
  })
}

beforeEach(() => {
  vi.useFakeTimers()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

describe('useLogAutoRefresh', () => {
  it('stays manual by default and waits the full chosen one or five minute interval', async () => {
    const props = input({ option: LOG_AUTO_REFRESH_OPTIONS.OFF })
    const { rerender } = renderHook(useLogAutoRefresh, { initialProps: props })
    await tick(5 * ONE_MINUTE)
    expect(props.refetch).not.toHaveBeenCalled()
    rerender({ ...props, option: LOG_AUTO_REFRESH_OPTIONS.FIVE_MINUTES })
    await tick(5 * ONE_MINUTE - 1)
    expect(props.refetch).not.toHaveBeenCalled()
    await tick(1)
    expect(props.refetch).toHaveBeenCalledTimes(1)
    rerender({ ...props, option: LOG_AUTO_REFRESH_OPTIONS.ONE_MINUTE })
    await tick()
    expect(props.refetch).toHaveBeenCalledTimes(2)
  })

  it.each([
    { name: 'a hidden tab', guard: { enabled: false } },
    { name: 'an offscreen list', guard: { visible: false } },
    { name: 'page two', guard: { firstPage: false } },
    { name: 'an open details dialog', guard: { dialogOpen: true } },
    { name: 'a running query fetch', guard: { fetching: true } },
    { name: 'initial or placeholder data', guard: { rowIds: null } },
  ])(
    'pauses for $name and resumes when the guard clears',
    async ({ guard }) => {
      const props = input()
      const { rerender } = renderHook(useLogAutoRefresh, {
        initialProps: { ...props, ...guard },
      })
      await tick(3 * ONE_MINUTE)
      expect(props.refetch).not.toHaveBeenCalled()
      rerender(props)
      await tick()
      expect(props.refetch).toHaveBeenCalledTimes(1)
    }
  )

  it('does not overlap a slow poll with later timer ticks', async () => {
    let release: ((ids: number[]) => void) | undefined
    const refetch = vi.fn(
      () =>
        new Promise<number[]>((resolve) => {
          release = resolve
        })
    )
    const { result } = renderHook(useLogAutoRefresh, {
      initialProps: input({ refetch }),
    })
    await tick()
    expect(result.current.refreshing).toBe(true)
    await tick(3 * ONE_MINUTE)
    expect(refetch).toHaveBeenCalledTimes(1)
    await act(async () => {
      release?.([3, 2, 1])
    })
    expect(result.current.refreshing).toBe(false)
    await tick()
    expect(refetch).toHaveBeenCalledTimes(2)
  })

  it('reports failure briefly, preserves the baseline, and retries successfully', async () => {
    const refetch = vi
      .fn<LogAutoRefreshInput['refetch']>()
      .mockRejectedValueOnce(new Error('network down'))
      .mockResolvedValue([9, 3, 2, 1])
    const { result } = renderHook(useLogAutoRefresh, {
      initialProps: input({ refetch }),
    })
    await tick()
    expect(result.current.failed).toBe(true)
    expect(result.current.refreshing).toBe(false)
    expect(result.current.lastRefreshAt).toBe(0)
    expect(result.current.newRowIds.size).toBe(0)
    await tick(LOG_AUTO_REFRESH_FAILURE_TTL_MS)
    expect(result.current.failed).toBe(false)
    await tick(ONE_MINUTE - LOG_AUTO_REFRESH_FAILURE_TTL_MS)
    expect(result.current.lastRefreshAt).toBeGreaterThan(0)
    expect([...result.current.newRowIds]).toEqual([9])
  })

  it('marks only response additions and clears the marker after its lifetime', async () => {
    const props = input({ refetch: vi.fn(async () => [9, 8, 3, 2, 1]) })
    const { result } = renderHook(useLogAutoRefresh, { initialProps: props })
    await tick()
    expect([...result.current.newRowIds]).toEqual([9, 8])
    await tick(LOG_NEW_ROW_HIGHLIGHT_MS)
    expect(result.current.newRowIds.size).toBe(0)
  })

  it('does not replay the same new-row marker on a later identical response', async () => {
    const props = input({ refetch: vi.fn(async () => [9, 3, 2, 1]) })
    const { result } = renderHook(useLogAutoRefresh, { initialProps: props })
    await tick()
    expect([...result.current.newRowIds]).toEqual([9])
    await tick()
    expect(result.current.newRowIds.size).toBe(0)
  })

  it('clears the marker immediately when navigating to a different query', async () => {
    const props = input({ refetch: vi.fn(async () => [9, 3, 2, 1]) })
    const { result, rerender } = renderHook(useLogAutoRefresh, {
      initialProps: props,
    })
    await tick()
    expect([...result.current.newRowIds]).toEqual([9])
    rerender({ ...props, viewKey: 'filtered:20', rowIds: [20] })
    expect(result.current.newRowIds.size).toBe(0)
  })

  it('adopts initial and manually refreshed rows without animating them later', async () => {
    const props = input({
      rowIds: null,
      refetch: vi.fn(async () => [9, 3, 2, 1]),
    })
    const { result, rerender } = renderHook(useLogAutoRefresh, {
      initialProps: props,
    })
    rerender({ ...props, rowIds: [3, 2, 1] })
    rerender({ ...props, rowIds: [9, 3, 2, 1] })
    await tick()
    expect(result.current.newRowIds.size).toBe(0)
  })

  it('does not infer response additions from an unrelated render', async () => {
    let release: (() => void) | undefined
    const props = input({
      refetch: vi.fn(
        () =>
          new Promise<undefined>((resolve) => {
            release = () => resolve(undefined)
          })
      ),
    })
    const { result, rerender } = renderHook(useLogAutoRefresh, {
      initialProps: props,
    })
    await tick()
    rerender({ ...props, rowIds: [9, 3, 2, 1] })
    await act(async () => {
      release?.()
    })
    expect(result.current.newRowIds.size).toBe(0)
  })

  it.each(['new-filter', 'page-size:20', 'viewer:self'])(
    'drops markers and rejects the old response after changing identity to %s',
    async (viewKey) => {
      let release: ((ids: number[]) => void) | undefined
      const props = input({
        refetch: vi.fn(
          () =>
            new Promise<number[]>((resolve) => {
              release = resolve
            })
        ),
      })
      const { result, rerender } = renderHook(useLogAutoRefresh, {
        initialProps: props,
      })
      await tick()
      rerender({ ...props, viewKey, rowIds: [20] })
      await act(async () => {
        release?.([9, 3, 2, 1])
      })
      expect(result.current.newRowIds.size).toBe(0)
      expect(result.current.lastRefreshAt).toBe(0)
      expect(result.current.failed).toBe(false)
    }
  )

  it('fences a response even if navigation returns to the original query key', async () => {
    let release: ((ids: number[]) => void) | undefined
    const props = input({
      refetch: vi.fn(
        () =>
          new Promise<number[]>((resolve) => {
            release = resolve
          })
      ),
    })
    const { result, rerender } = renderHook(useLogAutoRefresh, {
      initialProps: props,
    })
    await tick()
    rerender({ ...props, viewKey: 'other-filter', rowIds: [20] })
    rerender(props)
    await act(async () => {
      release?.([9, 3, 2, 1])
    })
    expect(result.current.newRowIds.size).toBe(0)
    expect(result.current.lastRefreshAt).toBe(0)
  })

  it('does not report an old-query failure or an off-interval result', async () => {
    let reject: ((error: Error) => void) | undefined
    const props = input({
      refetch: vi.fn(
        () =>
          new Promise<number[]>((_resolve, fail) => {
            reject = fail
          })
      ),
    })
    const { result, rerender } = renderHook(useLogAutoRefresh, {
      initialProps: props,
    })
    await tick()
    rerender({ ...props, option: LOG_AUTO_REFRESH_OPTIONS.OFF })
    expect(result.current.refreshing).toBe(false)
    await act(async () => {
      reject?.(new Error('old failure'))
    })
    expect(result.current.failed).toBe(false)
    expect(result.current.lastRefreshAt).toBe(0)
  })

  it('refreshes data without animation when reduced motion is enabled', async () => {
    const props = input({
      reducedMotion: true,
      refetch: vi.fn(async () => [9, 3, 2, 1]),
    })
    const { result } = renderHook(useLogAutoRefresh, { initialProps: props })
    await tick()
    expect(props.refetch).toHaveBeenCalledTimes(1)
    expect(result.current.lastRefreshAt).toBeGreaterThan(0)
    expect(result.current.newRowIds.size).toBe(0)
  })

  it('cleans up on unmount, including a response which settles afterwards', async () => {
    let release: ((ids: number[]) => void) | undefined
    const props = input({
      refetch: vi.fn(
        () =>
          new Promise<number[]>((resolve) => {
            release = resolve
          })
      ),
    })
    const { unmount } = renderHook(useLogAutoRefresh, { initialProps: props })
    await tick()
    unmount()
    await act(async () => {
      release?.([9, 3, 2, 1])
    })
    await tick(5 * ONE_MINUTE)
    expect(props.refetch).toHaveBeenCalledTimes(1)
    expect(vi.getTimerCount()).toBe(0)
  })
})
