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
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import { CommonLogsFilterBar } from '../common-logs-filter-bar'
import { UsageLogsProvider } from '../usage-logs-provider'

function Fixture() {
  const table = useReactTable({
    data: [],
    columns: [],
    getCoreRowModel: getCoreRowModel(),
  })
  return (
    <UsageLogsProvider>
      <CommonLogsFilterBar table={table} />
    </UsageLogsProvider>
  )
}

async function renderFilterBar(initialEntry: string, isAdmin = false) {
  useAuthStore.getState().auth.setUser({
    id: 1,
    username: isAdmin ? 'root' : 'user',
    role: isAdmin ? 100 : 1,
  })
  const get = vi.spyOn(api, 'get').mockImplementation(async (url) => ({
    data: {
      success: true,
      data: url === '/api/user/self/groups' ? {} : { quota: 0, rpm: 0, tpm: 0 },
    },
  }))
  const root = createRootRoute()
  const auth = createRoute({ getParentRoute: () => root, id: '_authenticated' })
  const logs = createRoute({
    getParentRoute: () => auth,
    path: '/usage-logs/$section',
    component: Fixture,
    validateSearch: (search: Record<string, unknown>) => search,
  })
  const router = createRouter({
    routeTree: root.addChildren([auth.addChildren([logs])]),
    history: createMemoryHistory({ initialEntries: [initialEntry] }),
  })
  render(
    <QueryClientProvider
      client={
        new QueryClient({ defaultOptions: { queries: { retry: false } } })
      }
    >
      <RouterProvider router={router} />
    </QueryClientProvider>
  )
  await screen.findByRole('button', { name: 'Contains' })
  return { router, get }
}

it('defaults to contains matching and asks the statistics for fuzzy matching', async () => {
  const { get } = await renderFilterBar('/usage-logs/common')

  const contains = screen.getByRole('button', { name: 'Contains' })
  expect(contains).toHaveAttribute('aria-pressed', 'true')
  expect(contains).toHaveAttribute('data-pressed')
  expect(contains).toHaveClass(
    'aria-pressed:bg-primary',
    'aria-pressed:text-primary-foreground'
  )
  expect(screen.getByRole('button', { name: 'Exact' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
  await waitFor(() =>
    expect(
      get.mock.calls
        .map((call) => String(call[0]))
        .some((url) => url.includes('match_mode=fuzzy'))
    ).toBe(true)
  )
})

it('records exact matching in the URL and asks for exact matching after search', async () => {
  const { router, get } = await renderFilterBar('/usage-logs/common')
  const user = userEvent.setup()

  const exact = screen.getByRole('button', { name: 'Exact' })
  await user.click(exact)
  expect(exact).toHaveAttribute('aria-pressed', 'true')
  expect(exact).toHaveAttribute('data-pressed')
  expect(exact).toHaveClass(
    'aria-pressed:bg-primary',
    'aria-pressed:text-primary-foreground'
  )
  expect(screen.getByRole('button', { name: 'Contains' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
  await user.click(exact)
  expect(exact).toHaveAttribute('aria-pressed', 'true')
  await user.click(screen.getByRole('button', { name: 'Search' }))

  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({
      page: 1,
      match: 'exact',
    })
  )
  await waitFor(() =>
    expect(
      get.mock.calls
        .map((call) => String(call[0]))
        .some((url) => url.includes('match_mode=exact'))
    ).toBe(true)
  )
})

it('restores exact matching from the URL', async () => {
  await renderFilterBar('/usage-logs/common?match=exact')

  expect(screen.getByRole('button', { name: 'Exact' })).toHaveAttribute(
    'aria-pressed',
    'true'
  )
  expect(screen.getByRole('button', { name: 'Contains' })).toHaveAttribute(
    'aria-pressed',
    'false'
  )
})

it('applies the Model reviewed and Review flagged selections as administrator query filters', async () => {
  const { router, get } = await renderFilterBar('/usage-logs/common', true)
  const user = userEvent.setup()

  expect(screen.getByRole('combobox', { name: 'Review status' })).toBeVisible()
  await user.click(screen.getByRole('combobox', { name: 'Review status' }))
  await user.click(screen.getByRole('option', { name: 'Review flagged' }))
  await user.click(screen.getByRole('button', { name: 'Search' }))

  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ review: 'flagged', page: 1 })
  )
  await waitFor(() =>
    expect(get.mock.calls.some(([url]) => String(url).includes('review=flagged'))).toBe(true)
  )

  await user.click(screen.getByRole('combobox', { name: 'Review status' }))
  await user.click(screen.getByRole('option', { name: 'Model reviewed' }))
  await user.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() =>
    expect(router.state.location.search).toMatchObject({ review: 'reviewed', page: 1 })
  )
  await waitFor(() =>
    expect(get.mock.calls.some(([url]) => String(url).includes('review=reviewed'))).toBe(true)
  )
})

it('hides the review filter from ordinary users despite a forged URL value', async () => {
  await renderFilterBar('/usage-logs/common?review=flagged')
  expect(screen.queryByRole('combobox', { name: 'Review status' })).not.toBeInTheDocument()
  expect(api.get).toHaveBeenCalled()
  for (const [url] of vi.mocked(api.get).mock.calls) {
    expect(String(url)).not.toContain('review=')
  }
})

it('switches from exact to contains by keyboard without reversing the request mode', async () => {
  const { router, get } = await renderFilterBar(
    '/usage-logs/common?match=exact'
  )
  const user = userEvent.setup()
  const exact = screen.getByRole('button', { name: 'Exact' })
  const contains = screen.getByRole('button', { name: 'Contains' })

  exact.focus()
  await user.keyboard('{ArrowLeft} ')

  expect(contains).toHaveFocus()
  expect(contains).toHaveAttribute('aria-pressed', 'true')
  expect(contains).toHaveAttribute('data-pressed')
  expect(exact).toHaveAttribute('aria-pressed', 'false')
  expect(exact).not.toHaveAttribute('data-pressed')
  await user.click(screen.getByRole('button', { name: 'Search' }))

  await waitFor(() => {
    expect(router.state.location.search).toMatchObject({ page: 1 })
    expect(router.state.location.search).not.toHaveProperty('match')
  })
  await waitFor(() =>
    expect(
      get.mock.calls
        .map((call) => String(call[0]))
        .some((url) => url.includes('match_mode=fuzzy'))
    ).toBe(true)
  )
})
