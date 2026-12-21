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
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { ApiInfoPanel } from '../api-info-panel'
import { PerformanceHealthPanel } from '../performance-health-panel'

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
})

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  client.clear()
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

const summaryData = {
  summary: { avg_latency_ms: 420, success_rate: 99.5, avg_tps: 12.5 },
  models: Array.from({ length: 10 }, (_, index) => ({
    model_name: `model-name-${index + 1}`,
    avg_latency_ms: 100 + index,
    success_rate: 95 + index,
    avg_tps: 10 + index,
  })),
}

function mockSummary(pending = false) {
  vi.spyOn(api, 'get').mockImplementation((url: string) => {
    if (url.includes('/api/data/perf-metrics/summary')) {
      if (pending) return new Promise(() => {})
      return Promise.resolve({ data: { success: true, data: summaryData } })
    }
    return Promise.resolve({
      data: {
        success: true,
        data: {
          api_info_enabled: true,
          api_info: [
            { id: 1, url: 'https://api.example.com', route: 'Line 1' },
          ],
        },
      },
    })
  })
}

function renderBoth() {
  return render(
    <QueryClientProvider client={client}>
      <PerformanceHealthPanel />
      <ApiInfoPanel />
    </QueryClientProvider>
  )
}

function performanceRegion() {
  return screen.getByRole('region', { name: 'Performance health' })
}

function apiInfoRegion() {
  return screen.getByRole('region', { name: 'API Info' })
}

/** The header element of the Performance health card. */
function performanceHeader() {
  return performanceRegion().children[0] as HTMLElement
}

/** The flex content column below the Performance health header. */
function performanceBody() {
  return performanceRegion().children[1] as HTMLElement
}

/** The PanelWrapper frame rendered inside the API Info region. */
function apiInfoFrame() {
  return apiInfoRegion().firstElementChild as HTMLElement
}

/** The header element of the API Info card (inside PanelWrapper). */
function apiInfoHeader() {
  return apiInfoFrame().children[0] as HTMLElement
}

/** The body column of the API Info card (inside PanelWrapper). */
function apiInfoBody() {
  return apiInfoFrame().children[1] as HTMLElement
}

/** A PanelWrapper header renders its title and description as two lines. */
function expectTwoLineHeader(header: HTMLElement, descriptionText: string) {
  expect(header).toHaveClass('border-b', 'px-4', 'py-3', 'sm:px-5')
  expect(header.firstElementChild).toHaveClass('flex', 'flex-col', 'gap-1')
  expect(header.firstElementChild?.children[0]).toHaveClass(
    'text-sm',
    'font-semibold'
  )
  const description = header.firstElementChild?.children[1]
  expect(description).toHaveClass('text-muted-foreground', 'text-xs')
  expect(description).toHaveTextContent(descriptionText)
}

describe('PerformanceHealthPanel card height', () => {
  it('renders the same two-line header as the API Info card', async () => {
    mockSummary()
    renderBoth()
    await screen.findByText('model-name-1')

    expectTwoLineHeader(performanceHeader(), 'last 24 hours')
    expectTwoLineHeader(apiInfoHeader(), 'Configured routes')
    // The old single-line header (title, then a right-aligned description)
    // was 20px shorter and misaligned both cards.
    expect(performanceHeader()).not.toHaveClass('items-center')
    expect(performanceHeader().querySelector('.ml-auto')).toBeNull()
  })

  it('keeps a fixed h-72 body that grows to fill a stretched card', async () => {
    mockSummary()
    renderBoth()
    await screen.findByText('model-name-1')

    expect(performanceRegion()).toHaveClass('flex', 'h-full', 'flex-col')
    // `h-72` fixes the natural height; `grow` (not `flex-1`) keeps that
    // height as the flex base and still absorbs extra row space.
    expect(performanceBody()).toHaveClass('flex', 'h-72', 'min-h-0', 'grow')
    expect(performanceBody()).not.toHaveClass('flex-1')
    expect(performanceBody()).not.toHaveClass('self-start')
  })

  it('matches the API Info content height and stretch chain', async () => {
    mockSummary()
    renderBoth()
    await screen.findByText('model-name-1')

    expect(apiInfoRegion()).toHaveClass('h-full', 'min-w-0')
    expect(apiInfoFrame()).toHaveClass('flex', 'h-full', 'flex-col')
    const apiBody = apiInfoBody()
    expect(apiBody).toHaveClass('p-0', 'sm:p-0')
    expect(apiBody).not.toHaveClass('flex-1')
    const apiScroll = apiBody.firstElementChild
    expect(apiScroll).toHaveClass('h-72', 'min-h-0', 'grow')

    const perfBody = performanceBody()
    expect(perfBody).toHaveClass('h-72', 'min-h-0', 'grow')
    expect(apiScroll).toHaveClass('h-72')
    // Both bodies must stay flexible without a fixed-basis collapse.
    expect(perfBody).not.toHaveClass('flex-1')
    expect(apiScroll).not.toHaveClass('flex-1')
  })

  it('lets the top model list scroll inside the fixed height without a leftover gap', async () => {
    mockSummary()
    renderBoth()
    await screen.findByText('model-name-1')

    const modelBox = screen.getByText('Top models by traffic').parentElement
    expect(modelBox).toHaveClass('min-h-0', 'flex-1')
    const viewport = modelBox?.querySelector('[data-slot=scroll-area-viewport]')
    expect(viewport).not.toBeNull()
    expect(viewport?.parentElement).toHaveClass('min-h-0', 'flex-1')
    expect(viewport?.parentElement).not.toHaveClass('max-h-48')
    expect(viewport?.parentElement?.parentElement).toBe(modelBox)
  })

  it('keeps the empty state inside the same fixed h-72 content height', async () => {
    mockSummary()
    client.setQueryData(['dashboard-perf-metrics-summary', 24], {
      success: true,
      data: { summary: null, models: [] },
    })
    renderBoth()
    await screen.findByText('No data available')

    expect(performanceBody()).toHaveClass('h-72', 'min-h-0', 'grow')
    expect(screen.getByText('No data available').closest('div')).toHaveClass(
      'flex',
      'flex-1'
    )
  })

  it('keeps the loading state inside the same fixed h-72 content height', async () => {
    mockSummary(true)
    renderBoth()
    await waitFor(() => {
      expect(performanceBody()).toBeTruthy()
    })

    expect(performanceBody()).toHaveClass('h-72', 'min-h-0', 'grow')
  })

  it('keeps the API Info empty state on the same PanelWrapper contract', async () => {
    vi.spyOn(api, 'get').mockImplementation((url: string) => {
      if (url.includes('/api/data/perf-metrics/summary')) {
        return Promise.resolve({ data: { success: true, data: summaryData } })
      }
      return Promise.resolve({
        data: { success: true, data: { api_info_enabled: true, api_info: [] } },
      })
    })
    renderBoth()
    await screen.findByText('No API routes configured')

    expect(apiInfoRegion()).toHaveClass('h-full', 'min-w-0')
    expect(apiInfoFrame()).toHaveClass('flex', 'h-full', 'flex-col')
    expectTwoLineHeader(apiInfoHeader(), 'Configured routes')
    // PanelWrapper renders the empty message in a fixed h-72 body; the frame
    // keeps its stretch chain so both cards align at any row height.
    const emptyBody = apiInfoBody()
    expect(emptyBody).toHaveClass('h-72')
    expect(apiInfoFrame()).not.toHaveClass('self-start')
  })
})
