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
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  act,
  within,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { ApiInfoPanel } from '../api-info-panel'

let client: QueryClient
const getAnimationsDescriptor = Object.getOwnPropertyDescriptor(
  HTMLElement.prototype,
  'getAnimations'
)

beforeEach(() => {
  localStorage.clear()
  Object.defineProperty(HTMLElement.prototype, 'getAnimations', {
    configurable: true,
    value: () => [],
  })
  client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
})

afterEach(() => {
  cleanup()
  focusManager.setFocused(undefined)
  vi.unstubAllGlobals()
  localStorage.clear()
  client.clear()
  vi.useRealTimers()
  vi.restoreAllMocks()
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

// Both the public status payload and the viewer-safe instance summary are
// fetched through the same client, so the mocks are routed by URL.
const apiInfoEntries = [
  {
    id: 1,
    url: 'https://api.example.com',
    route: 'CN2 GIA',
    description: 'Primary route',
    color: 'blue',
  },
  {
    id: 2,
    url: 'https://api2.example.com',
    route: 'Backup',
    description: 'Standby route',
    color: 'green',
  },
]

function mockStatusAndInstances(
  instances: unknown,
  pending = false,
  entries = apiInfoEntries
) {
  vi.spyOn(api, 'get').mockImplementation((url: string) => {
    if (url.includes('/api/status/instances')) {
      if (pending) return new Promise(() => {})
      return Promise.resolve({ data: { success: true, data: instances } })
    }
    return Promise.resolve({
      data: {
        success: true,
        data: { api_info_enabled: true, api_info: entries },
      },
    })
  })
}

function renderPanel() {
  return render(
    <QueryClientProvider client={client}>
      <ApiInfoPanel />
    </QueryClientProvider>
  )
}

async function renderExpandedPanel(pendingSummary = false) {
  const view = renderPanel()
  await screen.findAllByRole('article')
  if (!pendingSummary) {
    await waitFor(() => expect(client.isFetching()).toBe(0))
  }
  for (const toggle of screen.getAllByRole('button', { name: /^Routes:/ })) {
    if (toggle.getAttribute('aria-expanded') !== 'true') fireEvent.click(toggle)
  }
  return view
}

describe('ApiInfoPanel', () => {
  it('groups instance lines and collects unbound entries in one compact Other card', async () => {
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue({} as Response)
    mockStatusAndInstances(
      {
        instances: [
          {
            key: 'api-1',
            name: 'CN2 GIA',
            entry_ids: [1, 2],
            domains: apiInfoEntries.map((entry) => entry.url),
            status: 'healthy',
            resources: {
              cpu_percent: 12,
              memory_percent: 34,
              storage_percent: 56,
            },
            observed_at: 1000,
            stale: false,
            disabled: false,
          },
        ],
        generated_at: 1010,
        monitoring: 'enabled',
      },
      false,
      [
        apiInfoEntries[0],
        { ...apiInfoEntries[0], id: 3, route: 'Independent' },
        apiInfoEntries[1],
        { ...apiInfoEntries[1], id: 4, route: 'Another unbound' },
      ]
    )
    await renderExpandedPanel()

    expect(await screen.findByText('12%')).toBeVisible()
    const cards = screen.getAllByRole('article')
    expect(cards.map((card) => card.getAttribute('aria-label'))).toEqual([
      'CN2 GIA',
      'Other',
    ])
    expect(cards[0].parentElement).toHaveClass(
      'grid-cols-1',
      'items-start',
      '@xl/api-info:grid-cols-2',
      '@4xl/api-info:grid-cols-3'
    )
    const grouped = within(cards[0])
    expect(grouped.queryByText(apiInfoEntries[0].url)).not.toBeInTheDocument()
    expect(grouped.queryByText(apiInfoEntries[1].url)).not.toBeInTheDocument()
    expect(grouped.queryByText('Primary route')).not.toBeInTheDocument()
    expect(grouped.queryByText('Standby route')).not.toBeInTheDocument()
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(grouped.getAllByRole('group', { name: label })).toHaveLength(1)
    }
    expect(
      grouped.getByRole('group', { name: 'CPU' }).parentElement
    ).toHaveClass('grid-cols-3')
    const line = grouped.getByRole('group', { name: 'Backup' })
    expect(line).toHaveClass('flex', 'items-center', 'min-w-0')
    expect(line).not.toHaveClass('flex-wrap')
    expect(
      within(line).getByRole('button', { name: 'Backup' })
    ).toHaveAttribute('title', 'View details')
    expect(grouped.getAllByRole('button', { name: 'Copy URL' })).toHaveLength(2)
    const other = within(cards[1])
    expect(other.getByRole('group', { name: 'Independent' })).toBeVisible()
    expect(other.getByRole('group', { name: 'Another unbound' })).toBeVisible()
    expect(other.queryByRole('group', { name: 'CPU' })).not.toBeInTheDocument()
    await user.click(grouped.getAllByRole('button', { name: 'Copy URL' })[1])
    await waitFor(() =>
      expect(copy).toHaveBeenCalledWith(apiInfoEntries[1].url)
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(
      grouped.getAllByRole('button', { name: 'Test Latency' })[1]
    )
    await waitFor(() =>
      expect(fetch).toHaveBeenCalledWith(
        apiInfoEntries[1].url,
        expect.any(Object)
      )
    )
    await waitFor(() =>
      expect(
        grouped.getAllByRole('button', { name: 'Test Latency' })[1]
      ).toBeEnabled()
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(grouped.getByRole('button', { name: 'Backup' }))
    const detail = within(await screen.findByRole('dialog', { name: 'Backup' }))
    expect(detail.getByText(apiInfoEntries[1].url)).toBeVisible()
    expect(detail.getByText('Standby route')).toBeVisible()
    expect(detail.getByText('12%')).toBeVisible()
  })

  it('starts every instance and Other route list collapsed with a count and toggles each card independently', async () => {
    const user = userEvent.setup()
    const entries = Array.from({ length: 8 }, (_, index) => ({
      ...apiInfoEntries[0],
      id: index + 1,
      route: `Line ${index + 1}`,
      url: `https://api${index + 1}.example.com`,
    }))
    entries[0].route = 'Four-line instance'
    entries[4].route = 'Three-line instance'
    mockStatusAndInstances(
      {
        instances: [
          {
            key: 'api-1',
            name: 'Four-line instance',
            entry_ids: [1, 2, 3, 4],
            resources: {
              cpu_percent: 12,
              memory_percent: 34,
              storage_percent: 56,
            },
            observed_at: 1000,
            stale: false,
            status: 'healthy',
          },
          {
            key: 'api-5',
            name: 'Three-line instance',
            entry_ids: [5, 6, 7],
            resources: {
              cpu_percent: null,
              memory_percent: null,
              storage_percent: null,
            },
            observed_at: null,
            status: 'unknown',
          },
        ],
      },
      false,
      entries
    )
    renderPanel()

    const large = within(
      await screen.findByRole('article', { name: 'Four-line instance' })
    )
    const small = within(
      screen.getByRole('article', { name: 'Three-line instance' })
    )
    const other = within(screen.getByRole('article', { name: 'Other' }))
    const otherToggle = other.getByRole('button', { name: /^Routes:/ })
    expect(otherToggle).toHaveAttribute('aria-expanded', 'false')
    expect(otherToggle).toHaveTextContent('Routes (1)')
    expect(
      other.queryByRole('button', { name: entries[7].route })
    ).not.toBeInTheDocument()
    const toggle = large.getByRole('button', { name: /^Routes:/ })
    expect(toggle).toHaveAttribute('aria-expanded', 'false')
    expect(toggle).toHaveAttribute('aria-label', 'Routes: Expand')
    expect(
      large.queryByRole('button', { name: entries[0].route })
    ).not.toBeInTheDocument()
    expect(large.getByRole('group', { name: 'CPU' })).toHaveTextContent('12%')
    expect(small.getByRole('button', { name: /^Routes:/ })).toHaveAttribute(
      'aria-expanded',
      'false'
    )
    expect(toggle).toHaveTextContent('Routes (4)')
    const smallToggle = small.getByRole('button', { name: /^Routes:/ })
    expect(smallToggle).toHaveTextContent('Routes (3)')
    for (const entry of entries.slice(4, 7)) {
      expect(
        small.queryByRole('button', { name: entry.route })
      ).not.toBeInTheDocument()
    }
    await user.click(smallToggle)
    for (const entry of entries.slice(4, 7)) {
      expect(small.getByRole('button', { name: entry.route })).toBeVisible()
    }

    toggle.focus()
    await user.keyboard('{Enter}')
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    expect(toggle).toHaveAttribute('aria-label', 'Routes: Collapse')
    for (const entry of entries.slice(0, 4)) {
      expect(large.getByRole('button', { name: entry.route })).toBeVisible()
    }
    await user.keyboard(' ')
    await waitFor(() =>
      expect(toggle).toHaveAttribute('aria-expanded', 'false')
    )
    await waitFor(() =>
      expect(
        large.queryByRole('button', { name: entries[0].route })
      ).not.toBeInTheDocument()
    )
    expect(large.getByText('12%')).toBeVisible()
    expect(small.getByRole('button', { name: entries[4].route })).toBeVisible()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('keeps long line names on one compact row and shows the full address and description only in details', async () => {
    const user = userEvent.setup()
    const route = 'Long public route '.repeat(5).trim()
    mockStatusAndInstances({ instances: [] }, false, [
      { ...apiInfoEntries[0], route },
    ])
    await renderExpandedPanel()

    const card = await screen.findByRole('article', { name: 'Other' })
    const line = within(card).getByRole('group', { name: route })
    const trigger = within(line).getByRole('button', { name: route })
    expect(within(trigger).getByText(route)).toHaveClass('truncate')
    expect(line).not.toHaveClass('flex-wrap')
    expect(
      within(line).getByRole('button', { name: 'Test Latency' })
    ).toBeEnabled()
    expect(
      within(line).getByRole('button', { name: 'External Speed Test' })
    ).toBeEnabled()
    expect(within(line).getByRole('button', { name: 'Copy URL' })).toBeEnabled()
    expect(
      within(card).queryByText(apiInfoEntries[0].url)
    ).not.toBeInTheDocument()
    expect(
      within(card).queryByText(apiInfoEntries[0].description)
    ).not.toBeInTheDocument()
    await user.click(trigger)
    const dialog = within(await screen.findByRole('dialog', { name: route }))
    expect(dialog.getByText(apiInfoEntries[0].url)).toBeVisible()
    expect(dialog.getByText(apiInfoEntries[0].description)).toBeVisible()
  })

  it('keeps instance identity, resources and detail privacy in the responsive card layout', async () => {
    const user = userEvent.setup()
    const entries = Array.from({ length: 3 }, (_, index) => ({
      ...apiInfoEntries[0],
      id: index + 1,
      route: `Line ${index + 1}`,
      url: `https://api${index + 1}.example.com`,
    }))
    entries[0].route = 'Edge instance'
    mockStatusAndInstances(
      {
        instances: [
          {
            key: 'api-1',
            name: 'Edge instance',
            entry_ids: [1, 2, 3],
            domains: entries.map((entry) => entry.url),
            status: 'healthy',
            resources: {
              cpu_percent: 12,
              memory_percent: 34,
              storage_percent: 56,
            },
            observed_at: 1000,
            stale: false,
            disabled: false,
          },
        ],
      },
      false,
      entries
    )
    await renderExpandedPanel()

    const card = await screen.findByRole('article', { name: 'Edge instance' })
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(within(card).getByRole('group', { name: label })).toBeVisible()
    }
    const toggle = within(card).getByRole('button', { name: /^Routes:/ })
    expect(toggle).toHaveAttribute('aria-expanded', 'true')
    await user.click(within(card).getByRole('button', { name: 'Line 2' }))
    const dialog = within(await screen.findByRole('dialog', { name: 'Line 2' }))
    expect(dialog.getByText(entries[1].url)).toBeVisible()
    expect(dialog.getByText(entries[1].description)).toBeVisible()
    expect(dialog.getByText('12%')).toBeVisible()
    expect(dialog.getByText('34%')).toBeVisible()
    expect(dialog.getByText('56%')).toBeVisible()
    expect(dialog.getByText('Domains').nextElementSibling).toHaveTextContent(
      entries.map((entry) => entry.url).join(' ')
    )
  })

  it('drops hidden domains from a cached resource summary', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          entry_ids: [1, 2],
          domains: apiInfoEntries.map((entry) => entry.url),
          status: 'healthy',
          resources: {
            cpu_percent: 12,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
    })
    await renderExpandedPanel()
    expect(await screen.findByText('12%')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'CN2 GIA' }))
    const dialog = await screen.findByRole('dialog', { name: 'CN2 GIA' })
    const domains = within(dialog).getByText('Domains').nextElementSibling
    expect(domains).toHaveTextContent(apiInfoEntries[1].url)

    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, {
        api_info_enabled: true,
        api_info: [apiInfoEntries[0]],
      })
    })
    await waitFor(() =>
      expect(domains).not.toHaveTextContent(apiInfoEntries[1].url)
    )
    expect(domains).toHaveTextContent(apiInfoEntries[0].url)
    expect(within(dialog).getByText('12%')).toBeVisible()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const card = screen.getByRole('article', { name: 'CN2 GIA' })
    expect(within(card).queryByText('Backup')).not.toBeInTheDocument()
    expect(within(card).getByRole('button', { name: 'Copy URL' })).toBeEnabled()

    // The summary still names the first route after it becomes hidden. Neither
    // that cached label nor its domain may reappear in the remaining card.
    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, {
        api_info_enabled: true,
        api_info: [apiInfoEntries[1]],
      })
    })
    const remaining = await screen.findByRole('article', { name: 'Backup' })
    expect(within(remaining).queryByText('CN2 GIA')).not.toBeInTheDocument()
    expect(within(remaining).getByText('12%')).toBeVisible()
    await user.click(within(remaining).getByRole('button', { name: 'Backup' }))
    const remainingDetail = within(
      await screen.findByRole('dialog', { name: 'Backup' })
    )
    expect(
      remainingDetail.getByText('Domains').nextElementSibling
    ).toHaveTextContent(apiInfoEntries[1].url)
    expect(
      remainingDetail.queryByText(apiInfoEntries[0].url)
    ).not.toBeInTheDocument()
  })

  it('closes removed details when public addresses change', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({ instances: [] })
    await renderExpandedPanel()
    await user.click(await screen.findByRole('button', { name: 'CN2 GIA' }))
    expect(await screen.findByRole('dialog', { name: 'CN2 GIA' })).toBeVisible()

    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, {
        api_info_enabled: true,
        api_info: [apiInfoEntries[1]],
      })
    })
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    expect(screen.queryByText(apiInfoEntries[0].url)).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'CN2 GIA' })).toBeNull()
    expect(screen.getByRole('article', { name: 'Other' })).toBeVisible()
    expect(screen.getByRole('button', { name: 'Backup' })).toBeVisible()

    act(() => {
      client.setQueryData(STATUS_QUERY_KEY, {
        api_info_enabled: true,
        api_info: [],
      })
    })
    expect(await screen.findByText('No API routes configured')).toBeVisible()
    expect(screen.queryByRole('article')).not.toBeInTheDocument()
  })

  it('keeps configured line order and controls while the instance summary is still loading', async () => {
    // Resource loading must never block the API cards: the routes are the
    // primary content and their controls stay usable.
    mockStatusAndInstances([], true)

    await renderExpandedPanel(true)

    expect(await screen.findByText('CN2 GIA')).toBeVisible()
    expect(screen.getByText('Backup')).toBeVisible()
    expect(
      screen.queryByText('https://api.example.com')
    ).not.toBeInTheDocument()
    const cards = screen.getAllByRole('article')
    expect(cards).toHaveLength(1)
    expect(cards[0]).toHaveAccessibleName('Other')
    const lines = within(cards[0]).getAllByRole('button', {
      name: /CN2 GIA|Backup/,
    })
    expect(lines.map((line) => line.textContent)).toEqual(['CN2 GIA', 'Backup'])
    expect(
      within(cards[0]).getAllByRole('button', { name: 'Copy URL' })
    ).toHaveLength(2)
    expect(within(cards[0]).queryByRole('link')).not.toBeInTheDocument()
    // No instance summary yet: keep the status without inventing metric rows.
    expect(within(cards[0]).getAllByText('Unknown')).toHaveLength(1)
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(
        within(cards[0]).queryByRole('group', { name: label })
      ).not.toBeInTheDocument()
    }
    expect(within(cards[0]).queryByText('0%')).not.toBeInTheDocument()
  })

  it('hides resource rows on unbound API cards and their details', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [],
      generated_at: 1010,
      monitoring: 'unknown',
    })

    await renderExpandedPanel()

    const card = await screen.findByRole('article', { name: 'Other' })
    expect(
      within(card).queryByText('https://api.example.com')
    ).not.toBeInTheDocument()
    expect(
      within(card).getAllByRole('button', { name: 'Copy URL' })
    ).toHaveLength(2)
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(within(card).queryByText(label)).not.toBeInTheDocument()
    }

    await user.click(within(card).getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    expect(detail.getByText('https://api.example.com')).toBeVisible()
    expect(detail.getByText('Status')).toBeVisible()
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(detail.queryByText(label)).not.toBeInTheDocument()
    }
  })

  it.each([
    { kind: 'unbound', id: 2 },
    { kind: 'legacy', id: 0 },
  ])(
    'hides resources on a $kind entry sharing a bound entry URL',
    async ({ id }) => {
      const user = userEvent.setup()
      mockStatusAndInstances(
        {
          instances: [
            {
              key: 'api-1',
              name: 'CN2 GIA',
              status: 'healthy',
              domains: ['https://api.example.com'],
              entry_ids: [1],
              resources: {
                cpu_percent: 12,
                memory_percent: 34,
                storage_percent: 56,
              },
              observed_at: 1000,
              stale: false,
              disabled: false,
            },
          ],
          generated_at: 1010,
          monitoring: 'enabled',
        },
        false,
        [
          apiInfoEntries[0],
          { ...apiInfoEntries[1], id, url: apiInfoEntries[0].url },
        ]
      )

      await renderExpandedPanel()

      expect(await screen.findByText('12%')).toBeVisible()
      const card = within(screen.getByRole('article', { name: 'Other' }))
      for (const label of ['CPU', 'Memory', 'Storage']) {
        expect(
          card.queryByRole('group', { name: label })
        ).not.toBeInTheDocument()
      }
      expect(card.queryByText('12%')).not.toBeInTheDocument()
      expect(card.getByRole('button', { name: 'Copy URL' })).toBeEnabled()
      expect(card.getByRole('button', { name: 'Test Latency' })).toBeEnabled()

      await user.click(card.getByRole('button', { name: 'Backup' }))
      const detail = within(
        await screen.findByRole('dialog', { name: 'Backup' })
      )
      expect(detail.getByText('https://api.example.com')).toBeVisible()
      for (const label of ['CPU', 'Memory', 'Storage']) {
        expect(detail.queryByText(label)).not.toBeInTheDocument()
      }
      expect(detail.queryByText('12%')).not.toBeInTheDocument()
    }
  )

  it('keeps different bound instances separate when their API entries share a URL', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances(
      {
        instances: [
          {
            key: 'api-1',
            name: 'CN2 GIA',
            status: 'healthy',
            domains: ['https://api.example.com'],
            entry_ids: [1],
            resources: {
              cpu_percent: 12,
              memory_percent: 34,
              storage_percent: 56,
            },
            observed_at: 1000,
            stale: false,
            disabled: false,
          },
          {
            key: 'api-2',
            name: 'Backup',
            status: 'healthy',
            domains: ['https://api.example.com'],
            entry_ids: [2],
            resources: {
              cpu_percent: 78,
              memory_percent: 89,
              storage_percent: 90,
            },
            observed_at: 1000,
            stale: false,
            disabled: false,
          },
        ],
        generated_at: 1010,
        monitoring: 'enabled',
      },
      false,
      [apiInfoEntries[0], { ...apiInfoEntries[1], url: apiInfoEntries[0].url }]
    )

    await renderExpandedPanel()

    expect(await screen.findByText('12%')).toBeVisible()
    const first = within(screen.getByRole('article', { name: 'CN2 GIA' }))
    const second = within(screen.getByRole('article', { name: 'Backup' }))
    expect(first.getByRole('group', { name: 'CPU' })).toHaveTextContent('12%')
    expect(second.getByRole('group', { name: 'CPU' })).toHaveTextContent('78%')
    expect(first.queryByText('78%')).not.toBeInTheDocument()
    expect(second.queryByText('12%')).not.toBeInTheDocument()

    await user.click(first.getByRole('button', { name: 'CN2 GIA' }))
    const firstDetail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    expect(firstDetail.getByText('12%')).toBeVisible()
    expect(firstDetail.queryByText('78%')).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )

    await user.click(second.getByRole('button', { name: 'Backup' }))
    const secondDetail = within(
      await screen.findByRole('dialog', { name: 'Backup' })
    )
    expect(secondDetail.getByText('78%')).toBeVisible()
    expect(secondDetail.queryByText('12%')).not.toBeInTheDocument()
  })

  it('does not infer a resource binding from a legacy summary URL', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'healthy',
          domains: ['https://api.example.com'],
          resources: {
            cpu_percent: 12,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'enabled',
    })

    await renderExpandedPanel()

    const card = within(await screen.findByRole('article', { name: 'Other' }))
    await user.click(card.getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    for (const label of ['CPU', 'Memory', 'Storage']) {
      expect(card.queryByRole('group', { name: label })).not.toBeInTheDocument()
      expect(detail.queryByText(label)).not.toBeInTheDocument()
    }
    expect(detail.queryByText('12%')).not.toBeInTheDocument()
  })

  it('keeps unknown resource readings for a bound instance without a sample', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'unknown',
          domains: ['https://api.example.com'],
          entry_ids: [1],
          resources: {
            cpu_percent: null,
            memory_percent: null,
            storage_percent: null,
          },
          observed_at: null,
          stale: false,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'unknown',
    })

    await renderExpandedPanel()

    const card = await screen.findByRole('article', { name: 'CN2 GIA' })
    for (const label of ['CPU', 'Memory', 'Storage']) {
      const metric = await within(card).findByRole('group', { name: label })
      expect(within(metric).getByText('Unknown')).toHaveClass('text-[11px]')
    }
    expect(within(card).getByText('Monitoring unknown')).toBeVisible()
    expect(within(card).getAllByText('Unknown')).toHaveLength(4)
    expect(card).not.toHaveClass('border-destructive/40')
    expect(within(card).queryByText('Online')).not.toBeInTheDocument()
    expect(within(card).queryByText('Offline')).not.toBeInTheDocument()
    expect(within(card).queryByText('0%')).not.toBeInTheDocument()

    await user.click(within(card).getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    expect(detail.getByText('Monitoring unknown')).toBeVisible()
    expect(detail.getAllByText('Unknown')).toHaveLength(4)
    expect(detail.queryByText('Online')).not.toBeInTheDocument()
    expect(detail.queryByText('Offline')).not.toBeInTheDocument()
    for (const label of ['CPU', 'Memory', 'Storage']) {
      const metric = detail.getByText(label).closest('div')
      expect(metric).toHaveTextContent('Unknown')
    }
    expect(detail.queryByText('0%')).not.toBeInTheDocument()
  })

  it('keeps fractional resources readable when hovering a compact line and in its dialog', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'healthy',
          domains: ['https://api.example.com'],
          entry_ids: [1],
          resources: {
            cpu_percent: 12.34,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'enabled',
    })

    await renderExpandedPanel()

    expect(await screen.findByText('12.3%')).toBeVisible()
    expect(screen.getByText('34%')).toBeVisible()
    expect(screen.getByText('56%')).toBeVisible()
    const card = screen.getByRole('article', { name: 'CN2 GIA' })
    const trigger = within(card).getByRole('button', { name: 'CN2 GIA' })
    await user.hover(trigger)
    expect(
      within(card).queryByText('https://api.example.com')
    ).not.toBeInTheDocument()
    expect(within(card).getByText('12.3%')).toBeVisible()
    expect(within(card).getByText('34%')).toBeVisible()
    expect(within(card).getByText('56%')).toBeVisible()
    expect(within(card).getByText('Online')).toBeVisible()
    for (const label of ['CPU', 'Memory', 'Storage']) {
      const metric = within(card).getByRole('group', { name: label })
      expect(metric.querySelector('svg circle')).not.toBeNull()
    }
    const knownValue = within(card).getByText('12.3%')
    expect(knownValue).toHaveClass('text-[11px]')
    const backup = within(screen.getByRole('article', { name: 'Other' }))
    expect(backup.getByText('Unknown')).toBeVisible()
    expect(backup.queryByRole('group', { name: 'CPU' })).not.toBeInTheDocument()

    await user.click(trigger)
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    const percentage = detail.getByText('12.3%')
    expect(percentage).toBeVisible()
    expect(percentage).toHaveClass('text-[11px]')
    expect(percentage.previousElementSibling).toHaveAttribute(
      'aria-hidden',
      'true'
    )
    expect(detail.queryByText('12.34%')).not.toBeInTheDocument()
  })

  it('renders a legitimate zero percent reading as 0% rather than unknown', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'healthy',
          domains: ['https://api.example.com'],
          entry_ids: [1],
          resources: {
            cpu_percent: 0,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'enabled',
    })

    await renderExpandedPanel()

    expect(await screen.findByText('0%')).toBeVisible()
    await user.click(screen.getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    expect(detail.getByText('0%')).toBeVisible()
  })

  it('opens View details from a line with Enter and Space and returns focus on close', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'healthy',
          domains: ['https://api.example.com'],
          entry_ids: [1],
          resources: {
            cpu_percent: 12,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'enabled',
    })

    await renderExpandedPanel()

    // The resource summary can finish after the initial status list. Wait for
    // that replacement render before capturing a button to focus.
    await screen.findByText('12%')
    const trigger = await screen.findByRole('button', { name: 'CN2 GIA' })
    expect(trigger).toHaveAttribute('aria-haspopup', 'dialog')
    expect(trigger).toHaveAttribute('title', 'View details')
    expect(trigger).toHaveClass('min-w-0', 'flex-1')
    expect(within(trigger).getByText('CN2 GIA')).toHaveClass('truncate')
    trigger.focus()
    expect(trigger).toHaveFocus()
    await user.keyboard('{Enter}')

    // The detail surface states only the approved fields for this entry.
    const dialog = await screen.findByRole('dialog', { name: 'CN2 GIA' })
    expect(dialog).toHaveAttribute('data-slot', 'dialog-content')
    expect(dialog).toHaveClass('left-1/2')
    expect(dialog).not.toHaveAttribute('data-slot', 'sheet-content')
    const detail = within(dialog)
    await waitFor(() => {
      expect(detail.getByText('Domains')).toBeVisible()
    })
    expect(detail.getByText('Primary route')).toBeVisible()
    expect(detail.getByText('12%')).toBeVisible()
    expect(detail.queryByText('Standby route')).not.toBeInTheDocument()
    await user.keyboard('{Escape}')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() => expect(trigger).toHaveFocus())
    await user.keyboard(' ')
    expect(await screen.findByRole('dialog', { name: 'CN2 GIA' })).toBeVisible()
  })

  it('keeps copy, latency and external-test controls independent of View details', async () => {
    mockStatusAndInstances([], true)
    const user = userEvent.setup()
    const copy = vi.spyOn(navigator.clipboard, 'writeText').mockResolvedValue()
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockResolvedValue({} as Response)
    const external = vi.spyOn(window, 'open').mockReturnValue(null)
    await renderExpandedPanel(true)

    const card = await screen.findByRole('article', { name: 'Other' })
    const line = within(card).getByRole('group', { name: 'CN2 GIA' })
    const copyButton = within(line).getByRole('button', { name: 'Copy URL' })
    copyButton.focus()
    await user.keyboard('{Enter}')
    await waitFor(() =>
      expect(copy).toHaveBeenCalledWith('https://api.example.com')
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()

    await user.click(within(line).getByRole('button', { name: 'Test Latency' }))
    await waitFor(() => expect(fetch).toHaveBeenCalled())
    await waitFor(() =>
      expect(
        within(line).getByRole('button', { name: 'Test Latency' })
      ).toBeEnabled()
    )
    expect(within(line).getByText(/^\d+ms$/)).toBeVisible()
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    await user.click(
      within(line).getByRole('button', { name: 'External Speed Test' })
    )
    expect(external).toHaveBeenCalledWith(
      'https://www.tcptest.cn/http/https%3A%2F%2Fapi.example.com',
      '_blank',
      'noopener,noreferrer'
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('keeps a failed latency result compact and allows retry without losing copy or external-test controls', async () => {
    const user = userEvent.setup()
    const fetch = vi
      .spyOn(globalThis, 'fetch')
      .mockRejectedValueOnce(new Error('Network unavailable'))
      .mockResolvedValue({} as Response)
    mockStatusAndInstances({ instances: [] }, false, [apiInfoEntries[0]])
    await renderExpandedPanel()
    const line = within(await screen.findByRole('group', { name: 'CN2 GIA' }))
    const testButton = line.getByRole('button', { name: 'Test Latency' })

    await user.click(testButton)
    const failure = await line.findByText('Unable to measure')
    expect(failure.closest('[data-slot=status-badge]')).toHaveAttribute(
      'title',
      'Unable to measure'
    )
    expect(testButton).toBeEnabled()
    expect(line.getByRole('button', { name: 'Copy URL' })).toBeEnabled()
    expect(
      line.getByRole('button', { name: 'External Speed Test' })
    ).toBeEnabled()
    await user.click(testButton)
    expect(await line.findByText(/^\d+ms$/)).toBeVisible()
    expect(line.queryByText('Unable to measure')).not.toBeInTheDocument()
    expect(fetch).toHaveBeenCalledWith(
      apiInfoEntries[0].url,
      expect.any(Object)
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('keeps a legacy route selected when entries sharing its URL are reordered', async () => {
    const user = userEvent.setup()
    const legacyEntries = [
      { ...apiInfoEntries[0], id: 0 },
      { ...apiInfoEntries[1], id: 0, url: apiInfoEntries[0].url },
    ]
    vi.spyOn(api, 'get').mockImplementation((url: string) => {
      if (url.includes('/api/status/instances')) {
        return Promise.resolve({
          data: { success: true, data: { instances: [] } },
        })
      }
      return Promise.resolve({
        data: {
          success: true,
          data: { api_info_enabled: true, api_info: legacyEntries },
        },
      })
    })

    await renderExpandedPanel()
    await user.click(await screen.findByRole('button', { name: 'Backup' }))
    const detail = within(screen.getByRole('dialog'))
    expect(detail.getByText('Standby route')).toBeVisible()

    await act(async () => {
      client.setQueryData(STATUS_QUERY_KEY, {
        api_info_enabled: true,
        api_info: [legacyEntries[1], legacyEntries[0]],
      })
    })

    await waitFor(() => {
      expect(detail.getByText('Standby route')).toBeVisible()
      expect(detail.queryByText('Primary route')).not.toBeInTheDocument()
    })
  })

  it.each([
    {
      status: 'disabled',
      monitoring: 'disabled',
      monitoringLabel: 'Monitoring disabled',
      storage: 40,
    },
    {
      status: 'unknown',
      monitoring: 'unknown',
      monitoringLabel: 'Monitoring unknown',
      storage: null,
    },
  ])(
    'shows a fresh heartbeat as online independently of $status monitoring in the card and detail',
    async ({ status, monitoring, monitoringLabel, storage }) => {
      const user = userEvent.setup()
      mockStatusAndInstances({
        instances: [
          {
            key: 'api-1',
            name: 'CN2 GIA',
            status,
            domains: ['https://api.example.com'],
            entry_ids: [1],
            resources: {
              cpu_percent: null,
              memory_percent: null,
              storage_percent: storage,
            },
            observed_at: 1000,
            stale: false,
            disabled: status === 'disabled',
          },
        ],
        generated_at: 1010,
        monitoring,
      })

      await renderExpandedPanel()

      const card = await screen.findByRole('article', { name: 'CN2 GIA' })
      expect(await within(card).findByText('Online')).toBeVisible()
      const online = within(card)
        .getByText('Online')
        .closest('[data-slot="status-badge"]')
      expect(online).toHaveClass('text-success')
      expect(online?.querySelector('[aria-hidden="true"]')).toHaveClass(
        'bg-success'
      )
      expect(card).not.toHaveClass('border-destructive/40')
      expect(within(card).getByText(monitoringLabel)).toBeVisible()
      expect(within(card).queryByText('Offline')).not.toBeInTheDocument()
      for (const label of ['CPU', 'Memory']) {
        expect(
          within(card).getByRole('group', { name: label })
        ).toHaveTextContent('Unknown')
      }
      expect(within(card).queryByText('0%')).not.toBeInTheDocument()
      if (storage !== null) {
        expect(within(card).getByText('40%')).toBeVisible()
      } else {
        expect(
          within(card).getByRole('group', { name: 'Storage' })
        ).toHaveTextContent('Unknown')
      }

      await user.click(within(card).getByRole('button', { name: 'CN2 GIA' }))
      const detail = within(
        await screen.findByRole('dialog', { name: 'CN2 GIA' })
      )
      expect(detail.getByText('Online')).toBeVisible()
      expect(detail.getByText(monitoringLabel)).toBeVisible()
      expect(detail.queryByText('Offline')).not.toBeInTheDocument()
      expect(detail.queryByText('0%')).not.toBeInTheDocument()
      for (const label of ['CPU', 'Memory']) {
        expect(detail.getByText(label).closest('div')).toHaveTextContent(
          'Unknown'
        )
      }
      if (storage !== null) {
        expect(detail.getByText('40%')).toBeVisible()
      } else {
        expect(detail.getByText('Storage').closest('div')).toHaveTextContent(
          'Unknown'
        )
      }
    }
  )

  it('shows a stale heartbeat as offline without replacing its last sample with zero', async () => {
    const user = userEvent.setup()
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: 'stale',
          domains: ['https://api.example.com', 'https://api2.example.com'],
          entry_ids: [1, 2],
          resources: {
            cpu_percent: 12,
            memory_percent: null,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: true,
          disabled: false,
        },
      ],
      generated_at: 2000,
      monitoring: 'enabled',
    })
    await renderExpandedPanel()

    const card = await screen.findByRole('article', { name: 'CN2 GIA' })
    expect(await within(card).findByText('Offline')).toBeVisible()
    const offline = within(card)
      .getByText('Offline')
      .closest('[data-slot="status-badge"]')
    expect(offline).toHaveClass('text-destructive')
    expect(offline?.querySelector('[aria-hidden="true"]')).toHaveClass(
      'bg-destructive'
    )
    expect(card).toHaveClass('border-destructive/40')
    expect(screen.getAllByRole('article')).toHaveLength(1)
    expect(within(card).getByText('Backup')).toBeVisible()
    expect(within(card).getByText('12%')).toBeVisible()
    expect(within(card).getByText('56%')).toBeVisible()
    expect(
      within(within(card).getByRole('group', { name: 'Memory' })).getByText(
        'Unknown'
      )
    ).toHaveClass('text-[11px]')
    expect(within(card).queryByText('0%')).not.toBeInTheDocument()
    expect(within(card).queryByText('Disabled')).not.toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(
      await screen.findByRole('dialog', { name: 'CN2 GIA' })
    )
    expect(detail.getByText('Offline')).toBeVisible()
    expect(detail.queryByText('Online')).not.toBeInTheDocument()
    expect(detail.getByText('12%')).toBeVisible()
    expect(detail.getByText('56%')).toBeVisible()
    expect(detail.getByText('Memory').closest('div')).toHaveTextContent(
      'Unknown'
    )
    expect(detail.queryByText('0%')).not.toBeInTheDocument()
  })

  it('pauses resource polling off-screen and in a hidden tab while retaining the last readings', async () => {
    vi.useFakeTimers({ toFake: ['Date', 'setInterval', 'clearInterval'] })
    let notify: IntersectionObserverCallback = () => {}
    vi.stubGlobal(
      'IntersectionObserver',
      class {
        constructor(callback: IntersectionObserverCallback) {
          notify = callback
        }
        observe() {}
        disconnect() {}
      }
    )
    mockStatusAndInstances({
      instances: [
        {
          key: 'api-1',
          entry_ids: [1],
          status: 'healthy',
          resources: {
            cpu_percent: 12,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale: false,
          disabled: false,
        },
      ],
    })
    renderPanel()
    const resourceReads = () =>
      vi
        .mocked(api.get)
        .mock.calls.filter(([url]) => url === '/api/status/instances').length
    await screen.findByRole('article', { name: 'Other' })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(resourceReads()).toBe(0)
    act(() =>
      notify(
        [{ isIntersecting: true } as IntersectionObserverEntry],
        {} as IntersectionObserver
      )
    )
    await waitFor(() => expect(resourceReads()).toBe(1))
    expect(await screen.findByText('12%')).toBeVisible()
    await waitFor(() => expect(client.isFetching()).toBe(0))
    act(() =>
      notify(
        [{ isIntersecting: false } as IntersectionObserverEntry],
        {} as IntersectionObserver
      )
    )
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(resourceReads()).toBe(1)
    expect(screen.getByText('12%')).toBeVisible()
    act(() => {
      focusManager.setFocused(false)
      notify(
        [{ isIntersecting: true } as IntersectionObserverEntry],
        {} as IntersectionObserver
      )
    })
    await act(async () => {
      await vi.advanceTimersByTimeAsync(60_000)
    })
    expect(resourceReads()).toBe(1)
    act(() => focusManager.setFocused(true))
    await waitFor(() => expect(resourceReads()).toBe(2))
    expect(screen.getByRole('article', { name: 'CN2 GIA' })).toBeVisible()
  })

  it('polls after 30 seconds and updates the card and open node detail with the newest sample', async () => {
    vi.useFakeTimers({ toFake: ['setInterval', 'clearInterval'] })
    const user = userEvent.setup()
    const instance = (cpu: number, stale = false) => ({
      instances: [
        {
          key: 'api-1',
          name: 'CN2 GIA',
          status: stale ? 'stale' : 'healthy',
          domains: ['https://api.example.com'],
          entry_ids: [1],
          resources: {
            cpu_percent: cpu,
            memory_percent: 34,
            storage_percent: 56,
          },
          observed_at: 1000,
          stale,
          disabled: false,
        },
      ],
      generated_at: 1010,
      monitoring: 'enabled',
    })

    let call = 0
    vi.spyOn(api, 'get').mockImplementation((url: string) => {
      if (url.includes('/api/status/instances')) {
        call += 1
        return Promise.resolve({
          data: {
            success: true,
            data: instance(call === 1 ? 12 : 77, call > 1),
          },
        })
      }
      return Promise.resolve({
        data: {
          success: true,
          data: { api_info_enabled: true, api_info: apiInfoEntries },
        },
      })
    })

    await renderExpandedPanel()

    const card = within(await screen.findByRole('article', { name: 'CN2 GIA' }))
    await user.click(card.getByRole('button', { name: 'CN2 GIA' }))
    const detail = within(screen.getByRole('dialog'))
    await waitFor(() => {
      expect(detail.getByText('12%')).toBeVisible()
      expect(detail.getByText('Online')).toBeVisible()
    })

    await act(async () => {
      await vi.advanceTimersByTimeAsync(29_999)
    })
    expect(call).toBe(1)
    expect(detail.getByText('12%')).toBeVisible()

    await act(async () => {
      await vi.advanceTimersByTimeAsync(1)
    })
    expect(call).toBe(2)

    await waitFor(() => {
      expect(detail.getByText('77%')).toBeVisible()
      expect(detail.getByText('Offline')).toBeVisible()
    })
    expect(detail.queryByText('12%')).not.toBeInTheDocument()
    expect(detail.queryByText('Online')).not.toBeInTheDocument()
    expect(card.getByText('77%')).toBeVisible()
    expect(card.getByText('Offline')).toBeVisible()
    await user.click(detail.getByRole('button', { name: 'Close' }))
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    expect(
      within(screen.getByRole('article', { name: 'CN2 GIA' })).getByText(
        'Offline'
      )
    ).toBeVisible()
  })
})
