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
  useQuery,
} from '@tanstack/react-query'
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'

import { usePollingVisibility } from '../use-polling-visibility'

let client: QueryClient

function PollingFixture(props: { read: () => Promise<string> }) {
  const visibility = usePollingVisibility<HTMLDivElement>()
  const query = useQuery({
    queryKey: ['visible-sample'],
    queryFn: props.read,
    enabled: visibility.visible,
    refetchInterval: 15_000,
    refetchIntervalInBackground: false,
  })
  return (
    <div ref={visibility.ref} data-testid='section'>
      {query.data}
    </div>
  )
}

afterEach(() => {
  cleanup()
  client?.clear()
  focusManager.setFocused(undefined)
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('polls only a visible section in a visible tab and resumes without remounting', async () => {
  vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
  const observers = new Map<Element, IntersectionObserverCallback>()
  vi.stubGlobal(
    'IntersectionObserver',
    class {
      private callback: IntersectionObserverCallback

      constructor(callback: IntersectionObserverCallback) {
        this.callback = callback
      }

      observe(element: Element) {
        observers.set(element, this.callback)
      }

      disconnect() {
        observers.clear()
      }
    }
  )
  const read = vi.fn(async () => 'sample')
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  const view = render(
    <QueryClientProvider client={client}>
      <PollingFixture read={read} />
    </QueryClientProvider>
  )
  const section = screen.getByTestId('section')
  const intersect = (isIntersecting: boolean) => {
    observers.get(section)?.(
      [
        {
          target: section,
          isIntersecting,
        } as unknown as IntersectionObserverEntry,
      ],
      {} as IntersectionObserver
    )
  }
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(read).not.toHaveBeenCalled()
  act(() => intersect(true))
  await waitFor(() => expect(read).toHaveBeenCalledOnce())
  await waitFor(() => expect(client.isFetching()).toBe(0))
  await act(async () => {
    await vi.advanceTimersByTimeAsync(15_000)
  })
  await waitFor(() => expect(read).toHaveBeenCalledTimes(2))
  act(() => intersect(false))
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(read).toHaveBeenCalledTimes(2)
  act(() => {
    focusManager.setFocused(false)
    intersect(true)
  })
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30_000)
  })
  expect(read).toHaveBeenCalledTimes(2)
  act(() => focusManager.setFocused(true))
  await waitFor(() => expect(read).toHaveBeenCalledTimes(3))
  await waitFor(() => expect(section).toHaveTextContent('sample'))
  view.unmount()
  expect(observers.size).toBe(0)
})

test('a hidden tab does not fetch even when IntersectionObserver is unavailable', async () => {
  focusManager.setFocused(false)
  const read = vi.fn(async () => 'sample')
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  render(
    <QueryClientProvider client={client}>
      <PollingFixture read={read} />
    </QueryClientProvider>
  )
  await act(async () => {
    await client.invalidateQueries({ queryKey: ['visible-sample'] })
  })
  expect(read).not.toHaveBeenCalled()
  act(() => focusManager.setFocused(true))
  await screen.findByText('sample')
  expect(read).toHaveBeenCalledOnce()
})
